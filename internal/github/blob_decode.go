package github

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	maximumJSONFieldNameBytes = 256
	maximumJSONDepth          = 128
	base64ChunkBytes          = 32 << 10
	// Reserve a conservative map-header and bucket-growth allowance per name.
	treeNameIndexEntryBytes = int64(256)
)

var lfsPointerVersionPrefixes = [...][]byte{
	[]byte("version https://git-lfs.github.com/spec"),
	[]byte("version https://hawser.github.com/spec"),
	[]byte("version http://git-media.io/"),
}

type decodedCommitObject struct {
	returnedSHA domain.Observation[domain.SHA]
	rootTreeSHA domain.Observation[domain.SHA]
}

type decodedTreeObject struct {
	observation ports.FileTreeTraversalObservation
	index       map[string]immutableTreeValue
}

type treeEntriesResult struct {
	count    domain.Observation[int64]
	entry    domain.Observation[ports.FileTreeEntry]
	matched  ports.FileTreeEntry
	found    bool
	conflict bool
	index    map[string]immutableTreeValue
}

func decodeCommitObject(ctx context.Context, data []byte, requested domain.SHA) (decodedCommitObject, ports.BlobFailureKind) {
	result := decodedCommitObject{
		returnedSHA: domain.MissingObservation[domain.SHA](),
		rootTreeSHA: domain.MissingObservation[domain.SHA](),
	}
	if failure := validateBlobJSONUnicode(ctx, data); failure != "" {
		return result, failure
	}
	var returnedText = domain.MissingObservation[string]()
	var rootText = domain.MissingObservation[string]()
	shaSeen, treeSeen := false, false
	decoder := blobJSONDecoder(data)
	failure := decodeBlobJSONObject(ctx, decoder, maximumJSONObjectFields, func(key string) ports.BlobFailureKind {
		switch key {
		case "sha":
			if shaSeen {
				returnedText = domain.ConflictedObservation[string]()
				return skipBlobJSONValue(ctx, decoder)
			}
			shaSeen = true
			var kind ports.BlobFailureKind
			returnedText, kind = readBlobJSONString(ctx, decoder)
			return kind
		case "tree":
			if treeSeen {
				rootText = domain.ConflictedObservation[string]()
				return skipBlobJSONValue(ctx, decoder)
			}
			treeSeen = true
			var kind ports.BlobFailureKind
			rootText, kind = decodeCommitTreeSHA(ctx, decoder)
			return kind
		default:
			return skipBlobJSONValue(ctx, decoder)
		}
	})
	if failure != "" {
		return result, failure
	}
	if failure = finishBlobJSON(ctx, decoder); failure != "" {
		return result, failure
	}

	result.returnedSHA = parseBlobSHAObservation(returnedText)
	result.rootTreeSHA = parseBlobSHAObservation(rootText)
	if result.returnedSHA.State == domain.ObservationConflicted || result.rootTreeSHA.State == domain.ObservationConflicted {
		return result, ports.BlobFailureConflictingObservation
	}
	if !result.returnedSHA.Known() {
		return result, ports.BlobFailureCommitIdentityInvalid
	}
	if result.returnedSHA.Value != requested {
		return result, ports.BlobFailureCommitIdentityConflict
	}
	if !result.rootTreeSHA.Known() {
		return result, ports.BlobFailureTreeIdentityInvalid
	}
	return result, ""
}

func decodeCommitTreeSHA(ctx context.Context, decoder *json.Decoder) (domain.Observation[string], ports.BlobFailureKind) {
	token, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return domain.InvalidObservation[string](), failure
	}
	if token == nil {
		return domain.NullObservation[string](), ""
	}
	if delimiter, ok := token.(json.Delim); !ok || delimiter != '{' {
		if failure := skipBlobJSONContainer(ctx, decoder, token); failure != "" {
			return domain.InvalidObservation[string](), failure
		}
		return domain.InvalidObservation[string](), ""
	}
	var shaText = domain.MissingObservation[string]()
	shaSeen := false
	failure = decodeBlobJSONObjectAfterOpen(ctx, decoder, maximumJSONObjectFields, func(key string) ports.BlobFailureKind {
		if key != "sha" {
			return skipBlobJSONValue(ctx, decoder)
		}
		if shaSeen {
			shaText = domain.ConflictedObservation[string]()
			return skipBlobJSONValue(ctx, decoder)
		}
		shaSeen = true
		var kind ports.BlobFailureKind
		shaText, kind = readBlobJSONString(ctx, decoder)
		return kind
	})
	return shaText, failure
}

func decodeTreeObject(
	ctx context.Context,
	data []byte,
	requestedTree domain.SHA,
	requestedSegment string,
) (decodedTreeObject, ports.BlobFailureKind) {
	return decodeTreeObjectWithLease(ctx, data, requestedTree, requestedSegment, nil)
}

func decodeTreeObjectWithLease(
	ctx context.Context,
	data []byte,
	requestedTree domain.SHA,
	requestedSegment string,
	lease *PayloadLease,
) (decodedTreeObject, ports.BlobFailureKind) {
	return decodeTreeObjectUsingLeases(ctx, data, requestedTree, requestedSegment, lease, nil)
}

func decodeTreeObjectForCache(
	ctx context.Context,
	data []byte,
	requestedTree domain.SHA,
	requestedSegment string,
	cacheLease *PayloadLease,
) (decodedTreeObject, ports.BlobFailureKind) {
	return decodeTreeObjectUsingLeases(ctx, data, requestedTree, requestedSegment, nil, cacheLease)
}

// countTreeEntriesForCache makes a bounded no-retention pass so the full tree
// index lease can be admitted before the validating decoder allocates names or
// map buckets. Any malformed shape falls back to the existing uncached path.
func countTreeEntriesForCache(ctx context.Context, data []byte) (int64, bool, ports.BlobFailureKind) {
	var total int64
	decoder := blobJSONDecoder(data)
	failure := decodeBlobJSONObject(ctx, decoder, maximumJSONObjectFields, func(key string) ports.BlobFailureKind {
		if key != "tree" {
			return skipBlobJSONValue(ctx, decoder)
		}
		count, valid, kind := countTreeArrayEntries(ctx, decoder)
		if kind != "" {
			return kind
		}
		if valid {
			if count > int64(maximumTreeEntries)-total {
				return ports.BlobFailureResourceLimit
			}
			total += count
		}
		return ""
	})
	if failure == "" {
		failure = finishBlobJSON(ctx, decoder)
	}
	if failure != "" {
		return 0, false, failure
	}
	return total, true, ""
}

func countTreeArrayEntries(ctx context.Context, decoder *json.Decoder) (int64, bool, ports.BlobFailureKind) {
	token, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return 0, false, failure
	}
	if delimiter, ok := token.(json.Delim); !ok || delimiter != '[' {
		if failure := skipBlobJSONContainer(ctx, decoder, token); failure != "" {
			return 0, false, failure
		}
		return 0, false, ""
	}
	var count int64
	for decoder.More() {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return 0, false, kind
		}
		if count >= maximumTreeEntries {
			return 0, false, ports.BlobFailureResourceLimit
		}
		if failure := skipBlobJSONValue(ctx, decoder); failure != "" {
			return 0, false, failure
		}
		count++
	}
	closing, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return 0, false, failure
	}
	if delimiter, ok := closing.(json.Delim); !ok || delimiter != ']' {
		return 0, false, ports.BlobFailureInvalidMetadata
	}
	return count, true, ""
}

func decodeTreeObjectUsingLeases(
	ctx context.Context,
	data []byte,
	requestedTree domain.SHA,
	requestedSegment string,
	temporaryLease *PayloadLease,
	cacheLease *PayloadLease,
) (decodedTreeObject, ports.BlobFailureKind) {
	result := decodedTreeObject{observation: ports.FileTreeTraversalObservation{
		RequestedTreeSHA: requestedTree,
		ReturnedTreeSHA:  domain.MissingObservation[domain.SHA](),
		Truncated:        domain.MissingObservation[bool](),
		PathSegment:      requestedSegment,
		EntryCount:       domain.MissingObservation[int64](),
		Entry:            domain.UnknownObservation[ports.FileTreeEntry](),
	}}
	if failure := validateBlobJSONUnicode(ctx, data); failure != "" {
		return result, failure
	}
	var shaText = domain.MissingObservation[string]()
	var truncated = domain.MissingObservation[bool]()
	shaSeen, truncatedSeen, treeSeen := false, false, false
	var entries treeEntriesResult
	decoder := blobJSONDecoder(data)
	failure := decodeBlobJSONObject(ctx, decoder, maximumJSONObjectFields, func(key string) ports.BlobFailureKind {
		switch key {
		case "sha":
			if shaSeen {
				shaText = domain.ConflictedObservation[string]()
				return skipBlobJSONValue(ctx, decoder)
			}
			shaSeen = true
			var kind ports.BlobFailureKind
			shaText, kind = readBlobJSONString(ctx, decoder)
			return kind
		case "truncated":
			if truncatedSeen {
				truncated = domain.ConflictedObservation[bool]()
				return skipBlobJSONValue(ctx, decoder)
			}
			truncatedSeen = true
			var kind ports.BlobFailureKind
			truncated, kind = readBlobJSONBool(ctx, decoder)
			return kind
		case "tree":
			if treeSeen {
				entries.entry = domain.ConflictedObservation[ports.FileTreeEntry]()
				entries.conflict = true
				return skipBlobJSONValue(ctx, decoder)
			}
			treeSeen = true
			var kind ports.BlobFailureKind
			entries, kind = decodeTreeEntries(ctx, decoder, requestedSegment, temporaryLease, cacheLease)
			return kind
		default:
			return skipBlobJSONValue(ctx, decoder)
		}
	})
	if failure == "" {
		failure = finishBlobJSON(ctx, decoder)
	}
	result.observation.ReturnedTreeSHA = parseBlobSHAObservation(shaText)
	result.observation.Truncated = truncated
	result.observation.EntryCount = entries.count
	if failure != "" {
		result.index = nil
		if entries.conflict {
			result.observation.Entry = domain.ConflictedObservation[ports.FileTreeEntry]()
		}
		return result, failure
	}
	if result.observation.ReturnedTreeSHA.State == domain.ObservationConflicted ||
		result.observation.Truncated.State == domain.ObservationConflicted || entries.conflict {
		result.index = nil
		if entries.conflict {
			result.observation.Entry = domain.ConflictedObservation[ports.FileTreeEntry]()
		}
		return result, ports.BlobFailureConflictingObservation
	}
	if !result.observation.ReturnedTreeSHA.Known() {
		result.index = nil
		return result, ports.BlobFailureTreeIdentityInvalid
	}
	if result.observation.ReturnedTreeSHA.Value != requestedTree {
		result.index = nil
		return result, ports.BlobFailureTreeIdentityConflict
	}
	if !result.observation.Truncated.Known() {
		result.index = nil
		return result, ports.BlobFailureInvalidMetadata
	}
	if result.observation.Truncated.Value {
		result.index = nil
		return result, ports.BlobFailureTreeTruncated
	}
	if !treeSeen || !entries.count.Known() {
		result.index = nil
		if entries.entry.State == domain.ObservationInvalid || entries.entry.State == domain.ObservationNull {
			result.observation.Entry = entries.entry
		}
		return result, ports.BlobFailureInvalidMetadata
	}
	if entries.entry.State == domain.ObservationInvalid || entries.entry.State == domain.ObservationNull {
		result.index = nil
		result.observation.Entry = entries.entry
		return result, ports.BlobFailureInvalidMetadata
	}
	if entries.found {
		if cacheLease != nil {
			entries.matched.PathSegment = requestedSegment
		}
		result.observation.Entry = domain.KnownObservation(entries.matched)
	} else {
		result.observation.Entry = domain.MissingObservation[ports.FileTreeEntry]()
	}
	if cacheLease != nil {
		result.index = entries.index
	}
	return result, ""
}

func decodeTreeEntries(
	ctx context.Context,
	decoder *json.Decoder,
	requestedSegment string,
	temporaryLease *PayloadLease,
	cacheLease *PayloadLease,
) (result treeEntriesResult, failure ports.BlobFailureKind) {
	result = treeEntriesResult{
		count: domain.UnknownObservation[int64](),
		entry: domain.UnknownObservation[ports.FileTreeEntry](),
	}
	var reservedIndexBytes int64
	defer func() {
		if temporaryLease != nil && reservedIndexBytes > 0 && temporaryLease.shrink(reservedIndexBytes) != nil {
			failure = ports.BlobFailureResourceLimit
		}
	}()
	token, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return result, failure
	}
	if token == nil {
		result.count = domain.NullObservation[int64]()
		result.entry = domain.NullObservation[ports.FileTreeEntry]()
		return result, ""
	}
	delimiter, ok := token.(json.Delim)
	if !ok || delimiter != '[' {
		if failure := skipBlobJSONContainer(ctx, decoder, token); failure != "" {
			return result, failure
		}
		result.count = domain.InvalidObservation[int64]()
		result.entry = domain.InvalidObservation[ports.FileTreeEntry]()
		return result, ""
	}

	var count int64
	var names map[string]struct{}
	for decoder.More() {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return result, kind
		}
		if count >= maximumTreeEntries {
			return result, ports.BlobFailureResourceLimit
		}
		if temporaryLease != nil {
			if err := temporaryLease.Grow(treeNameIndexEntryBytes); err != nil {
				return result, ports.BlobFailureResourceLimit
			}
			reservedIndexBytes += treeNameIndexEntryBytes
		}
		entry, kind := decodeTreeEntry(ctx, decoder)
		if kind != "" {
			return result, kind
		}
		count++
		_, found := names[entry.PathSegment]
		if cacheLease != nil {
			_, found = result.index[entry.PathSegment]
		}
		if found {
			result.entry = domain.ConflictedObservation[ports.FileTreeEntry]()
			result.conflict = true
			return result, ports.BlobFailureConflictingObservation
		}
		if cacheLease != nil {
			if result.index == nil {
				result.index = make(map[string]immutableTreeValue)
			}
			result.index[entry.PathSegment] = immutableTreeValue{mode: entry.Mode, object: entry.Type, objectSHA: entry.ObjectSHA}
		} else {
			if names == nil {
				names = make(map[string]struct{})
			}
			names[entry.PathSegment] = struct{}{}
		}
		if entry.PathSegment == requestedSegment {
			result.found = true
			result.matched = entry
		}
	}
	closing, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return result, failure
	}
	if delimiter, ok := closing.(json.Delim); !ok || delimiter != ']' {
		return result, ports.BlobFailureInvalidMetadata
	}
	result.count = domain.KnownObservation(count)
	return result, ""
}

func decodeTreeEntry(ctx context.Context, decoder *json.Decoder) (ports.FileTreeEntry, ports.BlobFailureKind) {
	var result ports.FileTreeEntry
	pathText := domain.MissingObservation[string]()
	modeText := domain.MissingObservation[string]()
	typeText := domain.MissingObservation[string]()
	shaText := domain.MissingObservation[string]()
	seen := map[string]bool{"path": false, "mode": false, "type": false, "sha": false}
	conflicted := false
	token, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return result, failure
	}
	if delimiter, ok := token.(json.Delim); !ok || delimiter != '{' {
		if failure := skipBlobJSONContainer(ctx, decoder, token); failure != "" {
			return result, failure
		}
		return result, ports.BlobFailureInvalidMetadata
	}
	failure = decodeBlobJSONObjectAfterOpen(ctx, decoder, maximumTreeEntryFields, func(key string) ports.BlobFailureKind {
		var target *domain.Observation[string]
		switch key {
		case "path":
			target = &pathText
		case "mode":
			target = &modeText
		case "type":
			target = &typeText
		case "sha":
			target = &shaText
		default:
			return skipBlobJSONValue(ctx, decoder)
		}
		if seen[key] {
			*target = domain.ConflictedObservation[string]()
			conflicted = true
			return skipBlobJSONValue(ctx, decoder)
		}
		seen[key] = true
		var kind ports.BlobFailureKind
		*target, kind = readBlobJSONString(ctx, decoder)
		return kind
	})
	if failure != "" {
		return result, failure
	}
	if conflicted {
		return result, ports.BlobFailureConflictingObservation
	}
	if !pathText.Known() || !modeText.Known() || !typeText.Known() || !shaText.Known() {
		return result, ports.BlobFailureInvalidMetadata
	}
	if len(pathText.Value) > maxRouteURLBytes || !validGitTreeSegment(pathText.Value) {
		return result, ports.BlobFailureInvalidMetadata
	}
	mode, validMode := parseGitFileMode(modeText.Value)
	objectType, validType := parseGitObjectType(typeText.Value)
	if !validMode || !validType {
		return result, ports.BlobFailureInvalidMetadata
	}
	objectSHA, err := domain.ParseSHA(shaText.Value)
	if err != nil {
		return result, ports.BlobFailureInvalidMetadata
	}
	if contradictoryGitEntry(mode, objectType) {
		return result, ports.BlobFailureConflictingObservation
	}
	return ports.FileTreeEntry{PathSegment: pathText.Value, Mode: mode, Type: objectType, ObjectSHA: objectSHA}, ""
}

func parseGitFileMode(value string) (ports.GitFileMode, bool) {
	switch value {
	case "100644":
		return ports.GitFileModeRegular, true
	case "100755":
		return ports.GitFileModeExecutable, true
	case "120000":
		return ports.GitFileModeSymlink, true
	case "040000":
		return ports.GitFileModeTree, true
	case "160000":
		return ports.GitFileModeSubmodule, true
	}
	if len(value) == 0 || len(value) > 16 {
		return ports.GitFileModeUnknown, false
	}
	for index := range value {
		if value[index] < '0' || value[index] > '7' {
			return ports.GitFileModeUnknown, false
		}
	}
	return ports.GitFileModeUnsupported, true
}

func parseGitObjectType(value string) (ports.GitObjectType, bool) {
	switch value {
	case "blob":
		return ports.GitObjectTypeBlob, true
	case "tree":
		return ports.GitObjectTypeTree, true
	case "commit":
		return ports.GitObjectTypeCommit, true
	default:
		if value == "" || len(value) > 64 || !utf8.ValidString(value) {
			return ports.GitObjectTypeUnknown, false
		}
		for _, character := range value {
			if !unicode.IsLetter(character) && character != '_' && character != '-' {
				return ports.GitObjectTypeUnknown, false
			}
		}
		return ports.GitObjectTypeUnsupported, true
	}
}

func contradictoryGitEntry(mode ports.GitFileMode, objectType ports.GitObjectType) bool {
	if mode == ports.GitFileModeUnsupported || objectType == ports.GitObjectTypeUnsupported {
		return false
	}
	switch mode {
	case ports.GitFileModeRegular, ports.GitFileModeExecutable, ports.GitFileModeSymlink:
		return objectType != ports.GitObjectTypeBlob
	case ports.GitFileModeTree:
		return objectType != ports.GitObjectTypeTree
	case ports.GitFileModeSubmodule:
		return objectType != ports.GitObjectTypeCommit
	default:
		return true
	}
}

func validGitTreeSegment(value string) bool {
	if value == "" || value == "." || value == ".." || strings.Contains(value, "/") || !utf8.ValidString(value) {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func decodeAndVerifyContents(ctx context.Context, data []byte, view *githubFileVersion) ports.BlobFailureKind {
	fields, failure := decodeContentsObject(ctx, data)
	view.returnedBlobSHA = parseBlobSHAObservation(fields.sha)
	view.reportedSize = fields.size
	if failure != "" {
		return failure
	}
	for _, observation := range []domain.Observation[string]{fields.fileType, fields.path, fields.encoding, fields.content} {
		if observation.State == domain.ObservationConflicted {
			return ports.BlobFailureConflictingObservation
		}
	}
	if fields.sha.State == domain.ObservationConflicted || fields.size.State == domain.ObservationConflicted {
		return ports.BlobFailureConflictingObservation
	}
	if !fields.fileType.Known() || !fields.path.Known() || !fields.sha.Known() || !fields.size.Known() || !fields.encoding.Known() {
		if fields.content.State == domain.ObservationMissing || fields.content.State == domain.ObservationNull {
			return ports.BlobFailureMissingContent
		}
		return ports.BlobFailureInvalidMetadata
	}
	if fields.fileType.Value != "file" {
		return ports.BlobFailureUnsupportedObjectType
	}
	if fields.path.Value != view.path.String() {
		return ports.BlobFailureConflictingObservation
	}
	returnedSHA, err := domain.ParseSHA(fields.sha.Value)
	if err != nil {
		view.returnedBlobSHA = domain.InvalidObservation[domain.SHA]()
		return ports.BlobFailureInvalidMetadata
	}
	view.returnedBlobSHA = domain.KnownObservation(returnedSHA)
	if !view.expectedBlobSHA.Known() {
		return ports.BlobFailureInvalidMetadata
	}
	if returnedSHA != view.expectedBlobSHA.Value {
		return ports.BlobFailureConflictingObservation
	}
	if fields.size.Value < 0 {
		view.reportedSize = domain.InvalidObservation[int64]()
		return ports.BlobFailureInvalidMetadata
	}
	if fields.size.Value > maximumDecodedFileBytes {
		return ports.BlobFailureResourceLimit
	}
	if fields.encoding.Value != "base64" {
		return ports.BlobFailureUnsupportedContentEncoding
	}
	if !fields.content.Known() {
		if fields.content.State == domain.ObservationMissing || fields.content.State == domain.ObservationNull {
			return ports.BlobFailureMissingContent
		}
		return ports.BlobFailureInvalidMetadata
	}

	decoded, actualSize, failure := decodeBase64File(ctx, fields.content.Value, fields.size.Value, view.lease)
	view.decodedSize = actualSize
	if failure != "" {
		return failure
	}
	computedSHA, failure := gitBlobSHA(ctx, decoded)
	if failure != "" {
		zeroBytes(decoded)
		_ = view.lease.shrink(int64(len(decoded)))
		return failure
	}
	if computedSHA != view.expectedBlobSHA.Value {
		zeroBytes(decoded)
		_ = view.lease.shrink(int64(len(decoded)))
		return ports.BlobFailureBlobHashMismatch
	}

	view.verifiedBlobSHA = domain.KnownObservation(view.expectedBlobSHA.Value)
	lineCount, trailingNewline, unsupported, failure := inspectSupportedText(ctx, decoded)
	if failure != "" {
		zeroBytes(decoded)
		if shrinkErr := view.lease.shrink(int64(len(decoded))); shrinkErr != nil {
			return ports.BlobFailureResourceLimit
		}
		return failure
	}
	view.content = decoded
	if unsupported != "" {
		view.contentState = ports.FileContentVerifiedUnsupportedText
		view.lineCount = domain.UnsupportedObservation[int64]()
		view.trailingNewline = domain.UnsupportedObservation[bool]()
		return unsupported
	}
	view.contentState = ports.FileContentVerifiedSupportedText
	view.lineCount = domain.KnownObservation(lineCount)
	view.trailingNewline = domain.KnownObservation(trailingNewline)
	return ""
}

type decodedContentsFields struct {
	fileType domain.Observation[string]
	path     domain.Observation[string]
	sha      domain.Observation[string]
	size     domain.Observation[int64]
	encoding domain.Observation[string]
	content  domain.Observation[string]
}

func decodeContentsObject(ctx context.Context, data []byte) (decodedContentsFields, ports.BlobFailureKind) {
	fields := decodedContentsFields{
		fileType: domain.MissingObservation[string](),
		path:     domain.MissingObservation[string](),
		sha:      domain.MissingObservation[string](),
		size:     domain.MissingObservation[int64](),
		encoding: domain.MissingObservation[string](),
		content:  domain.MissingObservation[string](),
	}
	if failure := validateBlobJSONUnicode(ctx, data); failure != "" {
		return fields, failure
	}
	seen := make(map[string]bool, 6)
	conflicted := false
	decoder := blobJSONDecoder(data)
	failure := decodeBlobJSONObject(ctx, decoder, maximumJSONObjectFields, func(key string) ports.BlobFailureKind {
		var stringField *domain.Observation[string]
		var intField *domain.Observation[int64]
		switch key {
		case "type":
			stringField = &fields.fileType
		case "path":
			stringField = &fields.path
		case "sha":
			stringField = &fields.sha
		case "size":
			intField = &fields.size
		case "encoding":
			stringField = &fields.encoding
		case "content":
			stringField = &fields.content
		default:
			return skipBlobJSONValue(ctx, decoder)
		}
		if seen[key] {
			conflicted = true
			if stringField != nil {
				*stringField = domain.ConflictedObservation[string]()
			} else {
				*intField = domain.ConflictedObservation[int64]()
			}
			return skipBlobJSONValue(ctx, decoder)
		}
		seen[key] = true
		if stringField != nil {
			var kind ports.BlobFailureKind
			*stringField, kind = readBlobJSONString(ctx, decoder)
			return kind
		}
		var kind ports.BlobFailureKind
		*intField, kind = readBlobJSONInt64(ctx, decoder)
		return kind
	})
	if failure == "" {
		failure = finishBlobJSON(ctx, decoder)
	}
	if failure != "" {
		return fields, failure
	}
	if conflicted {
		return fields, ports.BlobFailureConflictingObservation
	}
	return fields, ""
}

func decodeBase64File(
	ctx context.Context,
	encoded string,
	expectedSize int64,
	lease *PayloadLease,
) ([]byte, domain.Observation[int64], ports.BlobFailureKind) {
	if expectedSize < 0 || expectedSize > maximumDecodedFileBytes {
		return nil, domain.UnknownObservation[int64](), ports.BlobFailureResourceLimit
	}
	if !boundedBase64WireString(encoded) {
		return nil, domain.UnknownObservation[int64](), ports.BlobFailureResourceLimit
	}
	if err := lease.Grow(expectedSize); err != nil {
		return nil, domain.UnknownObservation[int64](), ports.BlobFailureResourceLimit
	}
	decoded := make([]byte, int(expectedSize))
	decoder := base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(encoded))
	offset := 0
	ended := false
	for offset < len(decoded) {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			zeroBytes(decoded)
			_ = lease.shrink(expectedSize)
			return nil, domain.UnknownObservation[int64](), kind
		}
		limit := offset + base64ChunkBytes
		if limit > len(decoded) {
			limit = len(decoded)
		}
		count, err := decoder.Read(decoded[offset:limit])
		offset += count
		if errors.Is(err, io.ErrShortBuffer) {
			zeroBytes(decoded)
			_ = lease.shrink(expectedSize)
			return nil, domain.LimitedObservation[int64](), ports.BlobFailureSizeMismatch
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				ended = true
				break
			}
			zeroBytes(decoded)
			_ = lease.shrink(expectedSize)
			return nil, domain.InvalidObservation[int64](), ports.BlobFailureInvalidBase64
		}
		if count == 0 {
			zeroBytes(decoded)
			_ = lease.shrink(expectedSize)
			return nil, domain.InvalidObservation[int64](), ports.BlobFailureInvalidBase64
		}
	}
	if offset < len(decoded) {
		zeroBytes(decoded)
		_ = lease.shrink(expectedSize)
		return nil, domain.KnownObservation(int64(offset)), ports.BlobFailureSizeMismatch
	}
	if !ended {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			zeroBytes(decoded)
			_ = lease.shrink(expectedSize)
			return nil, domain.UnknownObservation[int64](), kind
		}
		var probe [1]byte
		count, err := decoder.Read(probe[:])
		if count > 0 {
			zeroBytes(decoded)
			_ = lease.shrink(expectedSize)
			return nil, domain.LimitedObservation[int64](), ports.BlobFailureSizeMismatch
		}
		if err != nil && !errors.Is(err, io.EOF) {
			zeroBytes(decoded)
			_ = lease.shrink(expectedSize)
			return nil, domain.InvalidObservation[int64](), ports.BlobFailureInvalidBase64
		}
		if count == 0 && err == nil {
			zeroBytes(decoded)
			_ = lease.shrink(expectedSize)
			return nil, domain.InvalidObservation[int64](), ports.BlobFailureInvalidBase64
		}
	}
	return decoded, domain.KnownObservation(int64(len(decoded))), ""
}

func boundedBase64WireString(value string) bool {
	maximumCharacters := base64.StdEncoding.EncodedLen(int(maximumDecodedFileBytes))
	maximumLineBreakBytes := 2 * ((maximumCharacters+3)/4 + 1)
	if len(value) > maximumCharacters+maximumLineBreakBytes {
		return false
	}
	lineBreakBytes := 0
	for index := 0; index < len(value); index++ {
		if value[index] == '\r' || value[index] == '\n' {
			lineBreakBytes++
			if lineBreakBytes > maximumLineBreakBytes {
				return false
			}
		}
	}
	return true
}

func gitBlobSHA(ctx context.Context, data []byte) (domain.SHA, ports.BlobFailureKind) {
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return domain.SHA{}, kind
	}
	hasher := sha1.New()
	if kind := writeGitBlobHash(hasher, []byte("blob ")); kind != "" {
		return domain.SHA{}, kind
	}
	var lengthBuffer [20]byte
	lengthText := strconv.AppendInt(lengthBuffer[:0], int64(len(data)), 10)
	if kind := writeGitBlobHash(hasher, lengthText); kind != "" {
		return domain.SHA{}, kind
	}
	if kind := writeGitBlobHash(hasher, []byte{0}); kind != "" {
		return domain.SHA{}, kind
	}
	for offset := 0; offset < len(data); offset += base64ChunkBytes {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return domain.SHA{}, kind
		}
		end := offset + base64ChunkBytes
		if end > len(data) {
			end = len(data)
		}
		if kind := writeGitBlobHash(hasher, data[offset:end]); kind != "" {
			return domain.SHA{}, kind
		}
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return domain.SHA{}, kind
	}
	sha, err := domain.ParseSHA(hex.EncodeToString(hasher.Sum(nil)))
	if err != nil {
		return domain.SHA{}, ports.BlobFailureSource
	}
	return sha, ""
}

func writeGitBlobHash(hasher hash.Hash, data []byte) ports.BlobFailureKind {
	if _, err := hasher.Write(data); err != nil {
		return ports.BlobFailureSource
	}
	return ""
}

func inspectSupportedText(ctx context.Context, data []byte) (int64, bool, ports.BlobFailureKind, ports.BlobFailureKind) {
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return 0, false, "", kind
	}
	looksLikePointer, failure := looksLikeLFSPointer(ctx, data)
	if failure != "" {
		return 0, false, "", failure
	}
	if looksLikePointer {
		return 0, false, ports.BlobFailureLFSAmbiguity, ""
	}
	validUTF8, failure := blobUTF8Valid(ctx, data)
	if failure != "" {
		return 0, false, "", failure
	}
	if !validUTF8 {
		return 0, false, ports.BlobFailureUnsupportedTextEncoding, ""
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return 0, false, "", kind
	}
	for _, value := range data {
		if value == 0 || value == '\r' {
			return 0, false, ports.BlobFailureUnsupportedTextEncoding, ""
		}
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return 0, false, "", kind
	}
	var lineCount int64
	for offset := 0; offset < len(data); offset += base64ChunkBytes {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return 0, false, "", kind
		}
		end := offset + base64ChunkBytes
		if end > len(data) {
			end = len(data)
		}
		for _, value := range data[offset:end] {
			if value == '\n' {
				lineCount++
			}
		}
	}
	trailingNewline := len(data) > 0 && data[len(data)-1] == '\n'
	if len(data) > 0 && !trailingNewline {
		lineCount++
	}
	return lineCount, trailingNewline, "", ""
}

func blobUTF8Valid(ctx context.Context, data []byte) (bool, ports.BlobFailureKind) {
	for offset := 0; offset < len(data); {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return false, kind
		}
		end := offset + base64ChunkBytes
		if end > len(data) {
			end = len(data)
		}
		for offset < end {
			_, width := utf8.DecodeRune(data[offset:])
			if width == 1 && data[offset] >= utf8.RuneSelf {
				return false, ""
			}
			offset += width
		}
	}
	return true, ""
}

// validateBlobJSONUnicode rejects invalid raw UTF-8 and unpaired UTF-16
// surrogate escapes before encoding/json can replace them with U+FFFD.
func validateBlobJSONUnicode(ctx context.Context, data []byte) ports.BlobFailureKind {
	validUTF8, failure := blobUTF8Valid(ctx, data)
	if failure != "" {
		return failure
	}
	if !validUTF8 {
		return ports.BlobFailureInvalidMetadata
	}

	inString := false
	for offset, nextCheck := 0, 0; offset < len(data); {
		if offset >= nextCheck {
			if kind := blobContextFailure(ctx.Err()); kind != "" {
				return kind
			}
			nextCheck = offset + base64ChunkBytes
		}
		value := data[offset]
		if !inString {
			if value == '"' {
				inString = true
			}
			offset++
			continue
		}
		if value == '"' {
			inString = false
			offset++
			continue
		}
		if value != '\\' {
			offset++
			continue
		}
		if offset+1 >= len(data) {
			return ports.BlobFailureInvalidMetadata
		}
		if data[offset+1] != 'u' {
			offset += 2
			continue
		}
		codeUnit, ok := jsonUnicodeCodeUnit(data, offset)
		if !ok {
			return ports.BlobFailureInvalidMetadata
		}
		switch {
		case codeUnit >= 0xD800 && codeUnit <= 0xDBFF:
			lowOffset := offset + 6
			low, validPair := jsonUnicodeCodeUnit(data, lowOffset)
			if !validPair || low < 0xDC00 || low > 0xDFFF {
				return ports.BlobFailureInvalidMetadata
			}
			offset += 12
		case codeUnit >= 0xDC00 && codeUnit <= 0xDFFF:
			return ports.BlobFailureInvalidMetadata
		default:
			offset += 6
		}
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return kind
	}
	return ""
}

func jsonUnicodeCodeUnit(data []byte, offset int) (uint16, bool) {
	if offset < 0 || offset+6 > len(data) || data[offset] != '\\' || data[offset+1] != 'u' {
		return 0, false
	}
	var value uint16
	for index := offset + 2; index < offset+6; index++ {
		value <<= 4
		switch digit := data[index]; {
		case digit >= '0' && digit <= '9':
			value |= uint16(digit - '0')
		case digit >= 'a' && digit <= 'f':
			value |= uint16(digit-'a') + 10
		case digit >= 'A' && digit <= 'F':
			value |= uint16(digit-'A') + 10
		default:
			return 0, false
		}
	}
	return value, true
}

func looksLikeLFSPointer(ctx context.Context, data []byte) (bool, ports.BlobFailureKind) {
	// Trim only this inspection view; the caller retains and hashes the original bytes.
	data = bytes.TrimSpace(data)
	// Git LFS decodeKVData skips empty lines and permits extension records before version.
	for len(data) > 0 {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return false, kind
		}
		line := data
		if newline := bytes.IndexByte(data, '\n'); newline >= 0 {
			line = data[:newline]
			data = data[newline+1:]
		} else {
			data = nil
		}
		line = bytes.TrimLeft(line, " \t")
		if len(line) == 0 {
			continue
		}
		for _, prefix := range lfsPointerVersionPrefixes {
			if bytes.HasPrefix(line, prefix) {
				return true, ""
			}
		}
		if isLFSPointerExtensionPreamble(line) {
			continue
		}
		return false, ""
	}
	return false, ""
}

func isLFSPointerExtensionPreamble(line []byte) bool {
	key := line
	if separator := bytes.IndexByte(line, ' '); separator >= 0 {
		key = line[:separator]
	}
	return len(key) >= len("ext-0-x") &&
		bytes.HasPrefix(key, []byte("ext-")) &&
		key[4] >= '0' && key[4] <= '9' &&
		key[5] == '-' && isLFSPointerExtensionNameByte(key[6])
}

func isLFSPointerExtensionNameByte(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' ||
		value >= '0' && value <= '9' || value == '_'
}

func zeroBytes(data []byte) {
	for index := range data {
		data[index] = 0
	}
}

func parseBlobSHAObservation(observation domain.Observation[string]) domain.Observation[domain.SHA] {
	switch observation.State {
	case domain.ObservationUnknown:
		return domain.UnknownObservation[domain.SHA]()
	case domain.ObservationMissing:
		return domain.MissingObservation[domain.SHA]()
	case domain.ObservationNull:
		return domain.NullObservation[domain.SHA]()
	case domain.ObservationConflicted:
		return domain.ConflictedObservation[domain.SHA]()
	case domain.ObservationValid:
		sha, err := domain.ParseSHA(observation.Value)
		if err != nil {
			return domain.InvalidObservation[domain.SHA]()
		}
		return domain.KnownObservation(sha)
	default:
		return domain.InvalidObservation[domain.SHA]()
	}
}

func blobJSONDecoder(data []byte) *json.Decoder {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder
}

func decodeBlobJSONObject(
	ctx context.Context,
	decoder *json.Decoder,
	maximumFields int,
	handle func(string) ports.BlobFailureKind,
) ports.BlobFailureKind {
	token, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return failure
	}
	if delimiter, ok := token.(json.Delim); !ok || delimiter != '{' {
		if failure := skipBlobJSONContainer(ctx, decoder, token); failure != "" {
			return failure
		}
		return ports.BlobFailureInvalidMetadata
	}
	return decodeBlobJSONObjectAfterOpen(ctx, decoder, maximumFields, handle)
}

func decodeBlobJSONObjectAfterOpen(
	ctx context.Context,
	decoder *json.Decoder,
	maximumFields int,
	handle func(string) ports.BlobFailureKind,
) ports.BlobFailureKind {
	fieldCount := 0
	for decoder.More() {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return kind
		}
		fieldCount++
		if fieldCount > maximumFields {
			return ports.BlobFailureResourceLimit
		}
		keyToken, failure := nextBlobJSONToken(ctx, decoder)
		if failure != "" {
			return failure
		}
		key, ok := keyToken.(string)
		if !ok || len(key) > maximumJSONFieldNameBytes {
			if failure := skipBlobJSONValue(ctx, decoder); failure != "" {
				return failure
			}
			return ports.BlobFailureInvalidMetadata
		}
		if kind := handle(key); kind != "" {
			return kind
		}
	}
	closing, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return failure
	}
	if delimiter, ok := closing.(json.Delim); !ok || delimiter != '}' {
		return ports.BlobFailureInvalidMetadata
	}
	return ""
}

func nextBlobJSONToken(ctx context.Context, decoder *json.Decoder) (any, ports.BlobFailureKind) {
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return nil, kind
	}
	token, err := decoder.Token()
	if err != nil {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return nil, kind
		}
		return nil, ports.BlobFailureInvalidMetadata
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return nil, kind
	}
	return token, ""
}

func readBlobJSONString(ctx context.Context, decoder *json.Decoder) (domain.Observation[string], ports.BlobFailureKind) {
	token, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return domain.InvalidObservation[string](), failure
	}
	switch value := token.(type) {
	case string:
		return domain.KnownObservation(value), ""
	case nil:
		return domain.NullObservation[string](), ""
	default:
		if failure := skipBlobJSONContainer(ctx, decoder, token); failure != "" {
			return domain.InvalidObservation[string](), failure
		}
		return domain.InvalidObservation[string](), ""
	}
}

func readBlobJSONBool(ctx context.Context, decoder *json.Decoder) (domain.Observation[bool], ports.BlobFailureKind) {
	token, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return domain.InvalidObservation[bool](), failure
	}
	switch value := token.(type) {
	case bool:
		return domain.KnownObservation(value), ""
	case nil:
		return domain.NullObservation[bool](), ""
	default:
		if failure := skipBlobJSONContainer(ctx, decoder, token); failure != "" {
			return domain.InvalidObservation[bool](), failure
		}
		return domain.InvalidObservation[bool](), ""
	}
}

func readBlobJSONInt64(ctx context.Context, decoder *json.Decoder) (domain.Observation[int64], ports.BlobFailureKind) {
	token, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return domain.InvalidObservation[int64](), failure
	}
	switch value := token.(type) {
	case json.Number:
		text := value.String()
		if text == "" {
			return domain.InvalidObservation[int64](), ""
		}
		for index := range text {
			if text[index] < '0' || text[index] > '9' {
				return domain.InvalidObservation[int64](), ""
			}
		}
		parsed, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return domain.InvalidObservation[int64](), ""
		}
		return domain.KnownObservation(parsed), ""
	case nil:
		return domain.NullObservation[int64](), ""
	default:
		if failure := skipBlobJSONContainer(ctx, decoder, token); failure != "" {
			return domain.InvalidObservation[int64](), failure
		}
		return domain.InvalidObservation[int64](), ""
	}
}

func skipBlobJSONValue(ctx context.Context, decoder *json.Decoder) ports.BlobFailureKind {
	token, failure := nextBlobJSONToken(ctx, decoder)
	if failure != "" {
		return failure
	}
	return skipBlobJSONContainer(ctx, decoder, token)
}

func skipBlobJSONContainer(ctx context.Context, decoder *json.Decoder, first any) ports.BlobFailureKind {
	delimiter, ok := first.(json.Delim)
	if !ok || (delimiter != '{' && delimiter != '[') {
		return ""
	}
	var stack [maximumJSONDepth]json.Delim
	depth := 1
	stack[0] = delimiter
	for depth > 0 {
		if kind := blobContextFailure(ctx.Err()); kind != "" {
			return kind
		}
		token, failure := nextBlobJSONToken(ctx, decoder)
		if failure != "" {
			return failure
		}
		delim, isDelimiter := token.(json.Delim)
		if !isDelimiter {
			continue
		}
		if delim == '{' || delim == '[' {
			if depth == len(stack) {
				return ports.BlobFailureResourceLimit
			}
			stack[depth] = delim
			depth++
			continue
		}
		if delim != '}' && delim != ']' {
			return ports.BlobFailureInvalidMetadata
		}
		want := json.Delim('}')
		if stack[depth-1] == '[' {
			want = ']'
		}
		if delim != want {
			return ports.BlobFailureInvalidMetadata
		}
		depth--
	}
	return ""
}

func finishBlobJSON(ctx context.Context, decoder *json.Decoder) ports.BlobFailureKind {
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return kind
	}
	_, err := decoder.Token()
	if errors.Is(err, io.EOF) {
		return ""
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return kind
	}
	return ports.BlobFailureInvalidMetadata
}
