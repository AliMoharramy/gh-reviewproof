package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	maximumComparisonFiles                 = 300
	maximumComparisonFilesExamined         = maximumComparisonFiles + 1
	maximumComparisonPatchBytes            = int64(2 << 20)
	maximumComparisonObjectFields          = 128
	maximumComparisonRetainedMetadataBytes = int64(256 << 10)
	maximumComparisonIssueKinds            = 32
)

var (
	comparisonResponseFields = map[string]struct{}{
		"base_commit": {}, "merge_base_commit": {}, "status": {}, "ahead_by": {}, "behind_by": {}, "files": {},
	}
	comparisonSHAFields  = map[string]struct{}{"sha": {}}
	comparisonFileFields = map[string]struct{}{
		"filename": {}, "previous_filename": {}, "status": {}, "additions": {}, "deletions": {},
		"changes": {}, "patch": {}, "sha": {},
	}
)

// ComparisonAdapter translates the fixed C06 compare operation into the
// provider-neutral comparison contract. It cannot choose a host or endpoint.
type ComparisonAdapter struct{ client *Client }

func NewComparisonAdapter(client *Client) (*ComparisonAdapter, error) {
	if client == nil {
		return nil, ports.NewComparisonError(ports.ComparisonFailureSource)
	}
	return &ComparisonAdapter{client: client}, nil
}

var _ ports.ComparisonSource = (*ComparisonAdapter)(nil)
var _ ports.ComparisonView = (*githubComparisonView)(nil)

type githubComparisonView struct {
	repository   ports.PublicRepositoryIdentity
	original     domain.SHA
	head         domain.SHA
	base         domain.Observation[domain.SHA]
	mergeBase    domain.Observation[domain.SHA]
	status       domain.Observation[ports.ComparisonProviderStatus]
	aheadBy      domain.Observation[int64]
	behindBy     domain.Observation[int64]
	relationship ports.VerifiedRelationship
	filesState   domain.Observation[ports.ComparisonFileListPresence]
	coverage     ports.ComparisonFileListCoverage
	counts       ports.ComparisonFileCounts
	files        []ports.ComparisonFileObservation
	issues       []ports.ComparisonIssue
	failure      ports.ComparisonFailureKind
	lease        *PayloadLease
	released     atomic.Bool
	releaseOnce  sync.Once
}

func (*githubComparisonView) String() string   { return "GitHubComparisonView(<bounded result>)" }
func (*githubComparisonView) GoString() string { return "GitHubComparisonView(<bounded result>)" }
func (*githubComparisonView) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "GitHubComparisonView(<bounded result>)")
}

func newGitHubComparisonView(repository ports.PublicRepositoryIdentity, original, head domain.SHA) *githubComparisonView {
	view := &githubComparisonView{
		repository: repository,
		original:   original,
		head:       head,
		coverage:   ports.ComparisonFileListCoverageUnknown,
	}
	view.refreshRelationship()
	return view
}

// Compare performs only the approved first-page comparison request. A valid
// local identical-SHA proof survives an acquisition error; distinct SHAs stay
// unknown unless the full provider relationship contract is satisfied.
func (adapter *ComparisonAdapter) Compare(
	ctx context.Context,
	repository ports.PublicRepositoryIdentity,
	original, head domain.SHA,
) (ports.ComparisonView, error) {
	if ctx == nil {
		return nil, ports.NewComparisonError(ports.ComparisonFailureInvalidContext)
	}
	if !repository.Valid() || repository.Visibility() != ports.VisibilityPublic {
		return nil, ports.NewComparisonError(ports.ComparisonFailureInvalidIdentity)
	}
	if !original.Valid() || !head.Valid() {
		return nil, ports.NewComparisonError(ports.ComparisonFailureInvalidSHA)
	}
	if adapter == nil || adapter.client == nil {
		return nil, ports.NewComparisonError(ports.ComparisonFailureSource)
	}
	view := newGitHubComparisonView(repository, original, head)
	if err := ctx.Err(); err != nil {
		return view, view.failForContext(err)
	}

	response, err := adapter.client.GetComparison(ctx, repository.Target(), original, head)
	if err != nil {
		comparisonError := neutralComparisonTransportError(err)
		view.addAcquisitionIssue(comparisonError.Kind())
		view.setFailure(comparisonError.Kind())
		return view, comparisonError
	}
	if response.Payload != nil {
		defer response.Payload.Release()
	}
	if response.Operation != OperationCompare || response.StatusCode != http.StatusOK || response.Payload == nil {
		view.addIssue(ports.ComparisonIssueInvalidResponse, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
		return view, ports.NewComparisonError(ports.ComparisonFailureInvalidResponse)
	}

	return adapter.decodeComparisonResponse(ctx, view, response.Payload)
}

func (adapter *ComparisonAdapter) decodeComparisonResponse(
	ctx context.Context,
	view *githubComparisonView,
	payload *Payload,
) (ports.ComparisonView, error) {
	data := payload.Bytes()
	if int64(len(data)) > maxResponsePayloadBytes || !utf8.Valid(data) || !json.Valid(data) {
		view.addIssue(ports.ComparisonIssueInvalidResponse, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
		return view, ports.NewComparisonError(ports.ComparisonFailureInvalidResponse)
	}
	if err := ctx.Err(); err != nil {
		return view, view.failForContext(err)
	}

	reservation, ok := comparisonRetentionReservation(len(data))
	if !ok {
		view.addIssue(ports.ComparisonIssueAcquisitionFailure, 1)
		view.setFailure(ports.ComparisonFailureResourceLimit)
		return view, ports.NewComparisonError(ports.ComparisonFailureResourceLimit)
	}
	lease, err := adapter.client.budget.RetainedPayloads().Reserve(reservation)
	if err != nil {
		view.addIssue(ports.ComparisonIssueAcquisitionFailure, 1)
		view.setFailure(ports.ComparisonFailureResourceLimit)
		return view, ports.NewComparisonError(ports.ComparisonFailureResourceLimit)
	}
	view.lease = lease

	fields, validObject := decodeComparisonObject(data, comparisonResponseFields, maximumComparisonObjectFields)
	if !validObject {
		view.addIssue(ports.ComparisonIssueInvalidResponse, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
		return view, ports.NewComparisonError(ports.ComparisonFailureInvalidResponse)
	}

	view.base = parseComparisonSHAObject(fields["base_commit"])
	view.mergeBase = parseComparisonSHAObject(fields["merge_base_commit"])
	view.status = parseComparisonStatus(fields["status"])
	view.aheadBy = parseComparisonCount(fields["ahead_by"])
	view.behindBy = parseComparisonCount(fields["behind_by"])
	view.recordResponseFieldIssues(fields)
	view.validateRequiredComparisonFields()
	view.validateProviderCountConsistency()
	view.validateReturnedIdentities()
	view.refreshRelationship()
	if view.original != view.head && view.relationship == ports.VerifiedRelationshipUnknown {
		view.addIssue(ports.ComparisonIssueUnverifiedRelationship, 1)
	}

	listFailure := view.parseFiles(ctx, fields["files"])
	if listFailure != "" {
		view.setFailure(listFailure)
	}
	if err := ctx.Err(); err != nil {
		view.failForContext(err)
	}
	if view.failure != "" {
		return view, ports.NewComparisonError(view.failure)
	}
	return view, nil
}

func comparisonRetentionReservation(payloadLength int) (int64, bool) {
	if payloadLength < 0 || int64(payloadLength) > math.MaxInt64-maximumComparisonRetainedMetadataBytes {
		return 0, false
	}
	return int64(payloadLength) + maximumComparisonRetainedMetadataBytes, true
}

type comparisonJSONField struct {
	raw        json.RawMessage
	seen       bool
	conflicted bool
}

type comparisonFileGroup struct {
	indices                 []int
	exactMetadata           map[ports.ComparisonFileObservation]struct{}
	duplicateRows           int64
	duplicateConflictedRows int64
	conflicted              bool
	known                   comparisonFileKnownFacts
}

type comparisonFileKnownFacts struct {
	previousFilename domain.Observation[domain.RepoPath]
	status           domain.Observation[ports.ComparisonFileStatus]
	additions        domain.Observation[int64]
	deletions        domain.Observation[int64]
	changes          domain.Observation[int64]
	patch            domain.Observation[string]
	blobSHA          domain.Observation[domain.SHA]
}

func (facts *comparisonFileKnownFacts) contradicts(file ports.ComparisonFileObservation) bool {
	return comparisonKnownValuesDiffer(facts.previousFilename, file.PreviousFilename) ||
		comparisonKnownValuesDiffer(facts.status, file.Status) ||
		comparisonKnownValuesDiffer(facts.additions, file.Additions) ||
		comparisonKnownValuesDiffer(facts.deletions, file.Deletions) ||
		comparisonKnownValuesDiffer(facts.changes, file.Changes) ||
		comparisonKnownValuesDiffer(facts.patch, file.Patch) ||
		comparisonKnownValuesDiffer(facts.blobSHA, file.BlobSHA)
}

func (facts *comparisonFileKnownFacts) remember(file ports.ComparisonFileObservation) {
	if !facts.previousFilename.Known() && file.PreviousFilename.Known() {
		facts.previousFilename = file.PreviousFilename
	}
	if !facts.status.Known() && file.Status.Known() {
		facts.status = file.Status
	}
	if !facts.additions.Known() && file.Additions.Known() {
		facts.additions = file.Additions
	}
	if !facts.deletions.Known() && file.Deletions.Known() {
		facts.deletions = file.Deletions
	}
	if !facts.changes.Known() && file.Changes.Known() {
		facts.changes = file.Changes
	}
	if !facts.patch.Known() && file.Patch.Known() {
		facts.patch = file.Patch
	}
	if !facts.blobSHA.Known() && file.BlobSHA.Known() {
		facts.blobSHA = file.BlobSHA
	}
}

func comparisonFileMetadataKey(file ports.ComparisonFileObservation) ports.ComparisonFileObservation {
	file.Conflicted = false
	return file
}

// decodeComparisonObject retains only selected field slices. Each RawMessage
// copy is bounded by the already admitted 8 MiB response and is temporary.
func decodeComparisonObject(data []byte, selected map[string]struct{}, maximumFields int) (map[string]comparisonJSONField, bool) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	token, err := decoder.Token()
	delimiter, ok := token.(json.Delim)
	if err != nil || !ok || delimiter != '{' {
		return nil, false
	}
	fields := make(map[string]comparisonJSONField, len(selected))
	fieldCount := 0
	for decoder.More() {
		fieldCount++
		if fieldCount > maximumFields {
			return nil, false
		}
		keyToken, err := decoder.Token()
		key, ok := keyToken.(string)
		if err != nil || !ok {
			return nil, false
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return nil, false
		}
		if _, retain := selected[key]; !retain {
			continue
		}
		field := fields[key]
		if field.seen {
			field.raw = nil
			field.conflicted = true
			fields[key] = field
			continue
		}
		field.raw = raw
		field.seen = true
		fields[key] = field
	}
	closing, err := decoder.Token()
	closingDelimiter, closingOK := closing.(json.Delim)
	if err != nil || !closingOK || closingDelimiter != '}' {
		return nil, false
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return fields, true
}

func parseComparisonSHAObject(field comparisonJSONField) domain.Observation[domain.SHA] {
	if !field.seen {
		return domain.MissingObservation[domain.SHA]()
	}
	if field.conflicted {
		return domain.ConflictedObservation[domain.SHA]()
	}
	raw := bytes.TrimSpace(field.raw)
	if bytes.Equal(raw, []byte("null")) {
		return domain.NullObservation[domain.SHA]()
	}
	if len(raw) == 0 || raw[0] != '{' {
		return domain.InvalidObservation[domain.SHA]()
	}
	fields, ok := decodeComparisonObject(raw, comparisonSHAFields, maximumComparisonObjectFields)
	if !ok {
		return domain.InvalidObservation[domain.SHA]()
	}
	return parseComparisonSHAString(fields["sha"])
}

func parseComparisonSHAString(field comparisonJSONField) domain.Observation[domain.SHA] {
	value := parseComparisonString(field)
	switch value.State {
	case domain.ObservationMissing:
		return domain.MissingObservation[domain.SHA]()
	case domain.ObservationNull:
		return domain.NullObservation[domain.SHA]()
	case domain.ObservationConflicted:
		return domain.ConflictedObservation[domain.SHA]()
	case domain.ObservationInvalid:
		return domain.InvalidObservation[domain.SHA]()
	case domain.ObservationValid:
		sha, err := domain.ParseSHA(value.Value)
		if err != nil {
			return domain.InvalidObservation[domain.SHA]()
		}
		return domain.KnownObservation(sha)
	default:
		return domain.InvalidObservation[domain.SHA]()
	}
}

func parseComparisonStatus(field comparisonJSONField) domain.Observation[ports.ComparisonProviderStatus] {
	value := parseComparisonString(field)
	switch value.State {
	case domain.ObservationMissing:
		return domain.MissingObservation[ports.ComparisonProviderStatus]()
	case domain.ObservationNull:
		return domain.NullObservation[ports.ComparisonProviderStatus]()
	case domain.ObservationConflicted:
		return domain.ConflictedObservation[ports.ComparisonProviderStatus]()
	case domain.ObservationInvalid:
		return domain.InvalidObservation[ports.ComparisonProviderStatus]()
	case domain.ObservationValid:
		var status ports.ComparisonProviderStatus
		switch value.Value {
		case "ahead":
			status = ports.ComparisonStatusAhead
		case "behind":
			status = ports.ComparisonStatusBehind
		case "diverged":
			status = ports.ComparisonStatusDiverged
		case "identical":
			status = ports.ComparisonStatusIdentical
		default:
			return domain.UnsupportedObservation[ports.ComparisonProviderStatus]()
		}
		return domain.KnownObservation(status)
	default:
		return domain.InvalidObservation[ports.ComparisonProviderStatus]()
	}
}

func parseComparisonCount(field comparisonJSONField) domain.Observation[int64] {
	if !field.seen {
		return domain.MissingObservation[int64]()
	}
	if field.conflicted {
		return domain.ConflictedObservation[int64]()
	}
	raw := bytes.TrimSpace(field.raw)
	if bytes.Equal(raw, []byte("null")) {
		return domain.NullObservation[int64]()
	}
	if len(raw) == 0 || raw[0] < '0' || raw[0] > '9' {
		return domain.InvalidObservation[int64]()
	}
	var count int64
	if err := json.Unmarshal(raw, &count); err != nil || count < 0 {
		return domain.InvalidObservation[int64]()
	}
	return domain.KnownObservation(count)
}

func parseComparisonString(field comparisonJSONField) domain.Observation[string] {
	if !field.seen {
		return domain.MissingObservation[string]()
	}
	if field.conflicted {
		return domain.ConflictedObservation[string]()
	}
	raw := bytes.TrimSpace(field.raw)
	if bytes.Equal(raw, []byte("null")) {
		return domain.NullObservation[string]()
	}
	if len(raw) == 0 || raw[0] != '"' {
		return domain.InvalidObservation[string]()
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil || !utf8.ValidString(value) {
		return domain.InvalidObservation[string]()
	}
	return domain.KnownObservation(value)
}

func (view *githubComparisonView) recordResponseFieldIssues(fields map[string]comparisonJSONField) {
	for _, key := range []string{"base_commit", "merge_base_commit", "status", "ahead_by", "behind_by"} {
		if fields[key].conflicted {
			view.addIssue(ports.ComparisonIssueConflictedResponseField, 1)
			view.setFailure(ports.ComparisonFailureInvalidResponse)
		}
	}
	if view.status.State == domain.ObservationUnsupported {
		view.addIssue(ports.ComparisonIssueUnsupportedStatus, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
	}
	if view.base.State == domain.ObservationConflicted || view.mergeBase.State == domain.ObservationConflicted {
		view.addIssue(ports.ComparisonIssueConflictedResponseField, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
	}
}

func (view *githubComparisonView) validateRequiredComparisonFields() {
	if !view.base.Known() || !view.mergeBase.Known() || !view.status.Known() ||
		!view.aheadBy.Known() || !view.behindBy.Known() {
		view.addIssue(ports.ComparisonIssueInvalidResponse, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
	}
	if !view.aheadBy.Known() || !view.behindBy.Known() {
		view.addIssue(ports.ComparisonIssueInvalidComparisonCount, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
	}
}

func (view *githubComparisonView) validateProviderCountConsistency() {
	if !view.status.Known() || !view.aheadBy.Known() || !view.behindBy.Known() {
		return
	}
	ahead, behind := view.aheadBy.Value, view.behindBy.Value
	consistent := false
	switch view.status.Value {
	case ports.ComparisonStatusAhead:
		consistent = view.original != view.head && ahead > 0 && behind == 0
	case ports.ComparisonStatusBehind:
		consistent = view.original != view.head && ahead == 0 && behind > 0
	case ports.ComparisonStatusDiverged:
		consistent = view.original != view.head && ahead > 0 && behind > 0
	case ports.ComparisonStatusIdentical:
		consistent = ahead == 0 && behind == 0 && view.original == view.head
	}
	if !consistent {
		view.addIssue(ports.ComparisonIssueInconsistentCounts, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
	}
}

func (view *githubComparisonView) validateReturnedIdentities() {
	if view.base.Known() && view.base.Value != view.original {
		view.addIssue(ports.ComparisonIssueReturnedBaseMismatch, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
	}
	if view.status.Known() && view.status.Value == ports.ComparisonStatusAhead &&
		view.behindBy.Known() && view.behindBy.Value == 0 &&
		view.mergeBase.Known() && view.mergeBase.Value != view.original {
		view.addIssue(ports.ComparisonIssueMergeBaseMismatch, 1)
	}
}

func (view *githubComparisonView) refreshRelationship() {
	if view == nil {
		return
	}
	view.relationship = ports.VerifyComparisonRelationship(
		view.original, view.head, view.base, view.mergeBase, view.status, view.aheadBy, view.behindBy,
	)
}

func (view *githubComparisonView) parseFiles(ctx context.Context, field comparisonJSONField) ports.ComparisonFailureKind {
	if !field.seen {
		view.filesState = domain.MissingObservation[ports.ComparisonFileListPresence]()
		view.coverage = ports.ComparisonFileListCoverageUnknown
		view.addIssue(ports.ComparisonIssueMissingFiles, 1)
		return ports.ComparisonFailureInvalidResponse
	}
	if field.conflicted {
		view.filesState = domain.ConflictedObservation[ports.ComparisonFileListPresence]()
		view.coverage = ports.ComparisonFileListCoverageUnknown
		view.addIssue(ports.ComparisonIssueConflictedResponseField, 1)
		return ports.ComparisonFailureInvalidResponse
	}
	raw := bytes.TrimSpace(field.raw)
	if bytes.Equal(raw, []byte("null")) {
		view.filesState = domain.NullObservation[ports.ComparisonFileListPresence]()
		view.coverage = ports.ComparisonFileListCoverageUnknown
		view.addIssue(ports.ComparisonIssueNullFiles, 1)
		return ports.ComparisonFailureInvalidResponse
	}
	if len(raw) == 0 || raw[0] != '[' {
		view.filesState = domain.InvalidObservation[ports.ComparisonFileListPresence]()
		view.coverage = ports.ComparisonFileListCoverageUnknown
		view.addIssue(ports.ComparisonIssueInvalidFiles, 1)
		return ports.ComparisonFailureInvalidResponse
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	delimiter, ok := token.(json.Delim)
	if err != nil || !ok || delimiter != '[' {
		view.filesState = domain.InvalidObservation[ports.ComparisonFileListPresence]()
		view.coverage = ports.ComparisonFileListCoverageUnknown
		view.addIssue(ports.ComparisonIssueInvalidFiles, 1)
		return ports.ComparisonFailureInvalidResponse
	}
	view.files = make([]ports.ComparisonFileObservation, 0, maximumComparisonFiles)
	groups := make(map[string]*comparisonFileGroup, maximumComparisonFiles)
	oversized := false
	for decoder.More() && view.counts.Examined < maximumComparisonFilesExamined {
		if err := ctx.Err(); err != nil {
			view.filesState = domain.LimitedObservation[ports.ComparisonFileListPresence]()
			view.coverage = ports.ComparisonFileListCoverageUnknown
			view.addContextIssue(err)
			return comparisonContextFailure(err)
		}
		var entry json.RawMessage
		if err := decoder.Decode(&entry); err != nil {
			view.filesState = domain.InvalidObservation[ports.ComparisonFileListPresence]()
			view.coverage = ports.ComparisonFileListCoverageUnknown
			view.addIssue(ports.ComparisonIssueInvalidFiles, 1)
			return ports.ComparisonFailureInvalidResponse
		}
		view.counts.Examined++
		file, invalid := view.parseFile(entry)
		if invalid {
			view.counts.Invalid++
		}
		if view.counts.Examined <= maximumComparisonFiles {
			view.retainFile(file, groups)
		} else {
			oversized = true
			view.recordFileWithoutRetention(file, groups)
		}
	}
	if err := ctx.Err(); err != nil {
		view.filesState = domain.LimitedObservation[ports.ComparisonFileListPresence]()
		view.coverage = ports.ComparisonFileListCoverageUnknown
		view.addContextIssue(err)
		return comparisonContextFailure(err)
	}
	if oversized {
		view.filesState = domain.LimitedObservation[ports.ComparisonFileListPresence]()
		view.coverage = ports.ComparisonFileListPotentiallyTruncated
		view.addIssue(ports.ComparisonIssueFilesPotentiallyTruncated, 1)
		view.addIssue(ports.ComparisonIssueOversizedFiles, 1)
		return ports.ComparisonFailureResourceLimit
	}
	closing, err := decoder.Token()
	closingDelimiter, closingOK := closing.(json.Delim)
	if err != nil || !closingOK || closingDelimiter != ']' {
		view.filesState = domain.InvalidObservation[ports.ComparisonFileListPresence]()
		view.coverage = ports.ComparisonFileListCoverageUnknown
		view.addIssue(ports.ComparisonIssueInvalidFiles, 1)
		return ports.ComparisonFailureInvalidResponse
	}
	var trailing json.RawMessage
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		view.filesState = domain.InvalidObservation[ports.ComparisonFileListPresence]()
		view.coverage = ports.ComparisonFileListCoverageUnknown
		view.addIssue(ports.ComparisonIssueInvalidFiles, 1)
		return ports.ComparisonFailureInvalidResponse
	}
	view.filesState = domain.KnownObservation(ports.ComparisonFilesPresent)
	if view.counts.Examined == maximumComparisonFiles {
		view.coverage = ports.ComparisonFileListPotentiallyTruncated
		view.addIssue(ports.ComparisonIssueFilesPotentiallyTruncated, 1)
	} else {
		view.coverage = ports.ComparisonFileListNotTruncatedObserved
	}
	return ""
}

func (view *githubComparisonView) parseFile(raw json.RawMessage) (ports.ComparisonFileObservation, bool) {
	file := ports.ComparisonFileObservation{
		Filename:         domain.InvalidObservation[domain.RepoPath](),
		PreviousFilename: domain.MissingObservation[domain.RepoPath](),
		Status:           domain.InvalidObservation[ports.ComparisonFileStatus](),
		Additions:        domain.InvalidObservation[int64](),
		Deletions:        domain.InvalidObservation[int64](),
		Changes:          domain.InvalidObservation[int64](),
		Patch:            domain.MissingObservation[string](),
		BlobSHA:          domain.MissingObservation[domain.SHA](),
	}
	fields, ok := decodeComparisonObject(raw, comparisonFileFields, maximumComparisonObjectFields)
	if !ok {
		view.addIssue(ports.ComparisonIssueInvalidFileEntry, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
		return file, true
	}
	file.Filename = parseComparisonPath(fields["filename"])
	file.PreviousFilename = parseComparisonPath(fields["previous_filename"])
	file.Status = parseComparisonFileStatus(fields["status"])
	file.Additions = parseComparisonCount(fields["additions"])
	file.Deletions = parseComparisonCount(fields["deletions"])
	file.Changes = parseComparisonCount(fields["changes"])
	file.BlobSHA = parseComparisonSHAString(fields["sha"])
	file.Patch = view.parsePatch(fields["patch"])

	invalid := !file.Filename.Known() || !file.Status.Known() || !file.Additions.Known() ||
		!file.Deletions.Known() || !file.Changes.Known()
	for _, key := range []string{"filename", "previous_filename", "status", "additions", "deletions", "changes", "patch", "sha"} {
		if fields[key].conflicted {
			view.addIssue(ports.ComparisonIssueConflictedFileField, 1)
			file.Conflicted = true
			invalid = true
		}
	}
	if file.Status.State == domain.ObservationUnsupported {
		view.addIssue(ports.ComparisonIssueUnsupportedStatus, 1)
		invalid = true
	}
	if file.Status.Known() && file.Status.Value == ports.ComparisonFileStatusRenamed && !file.PreviousFilename.Known() {
		view.addIssue(ports.ComparisonIssueRenamePreviousPathMissing, 1)
		invalid = true
	}
	if file.Status.Known() && file.Status.Value == ports.ComparisonFileStatusRenamed &&
		file.Filename.Known() && file.PreviousFilename.Known() && file.Filename.Value == file.PreviousFilename.Value {
		file.PreviousFilename = domain.ConflictedObservation[domain.RepoPath]()
		file.Conflicted = true
		view.addIssue(ports.ComparisonIssueConflictedFileField, 1)
		invalid = true
	}
	if file.Status.Known() && file.Status.Value != ports.ComparisonFileStatusRenamed && file.PreviousFilename.Known() {
		file.PreviousFilename = domain.ConflictedObservation[domain.RepoPath]()
		file.Conflicted = true
		view.addIssue(ports.ComparisonIssueConflictedFileField, 1)
		invalid = true
	}
	if file.Patch.State == domain.ObservationInvalid || file.BlobSHA.State == domain.ObservationInvalid {
		view.addIssue(ports.ComparisonIssueInvalidFileField, 1)
		invalid = true
	}
	if !comparisonFileCountsConsistent(file.Additions, file.Deletions, file.Changes) {
		if file.Additions.Known() && file.Deletions.Known() && file.Changes.Known() {
			file.Additions = domain.ConflictedObservation[int64]()
			file.Deletions = domain.ConflictedObservation[int64]()
			file.Changes = domain.ConflictedObservation[int64]()
			file.Conflicted = true
			view.addIssue(ports.ComparisonIssueInconsistentCounts, 1)
		} else {
			view.addIssue(ports.ComparisonIssueInvalidFileField, 1)
		}
		invalid = true
	}
	if file.Filename.State == domain.ObservationConflicted || file.PreviousFilename.State == domain.ObservationConflicted ||
		file.Status.State == domain.ObservationConflicted || file.Additions.State == domain.ObservationConflicted ||
		file.Deletions.State == domain.ObservationConflicted || file.Changes.State == domain.ObservationConflicted ||
		file.Patch.State == domain.ObservationConflicted || file.BlobSHA.State == domain.ObservationConflicted {
		file.Conflicted = true
	}
	if file.Conflicted {
		view.counts.Conflicted++
	}
	if invalid {
		view.addIssue(ports.ComparisonIssueInvalidFileField, 1)
		view.setFailure(ports.ComparisonFailureInvalidResponse)
	}
	return file, invalid
}

func parseComparisonPath(field comparisonJSONField) domain.Observation[domain.RepoPath] {
	value := parseComparisonString(field)
	switch value.State {
	case domain.ObservationMissing:
		return domain.MissingObservation[domain.RepoPath]()
	case domain.ObservationNull:
		return domain.NullObservation[domain.RepoPath]()
	case domain.ObservationConflicted:
		return domain.ConflictedObservation[domain.RepoPath]()
	case domain.ObservationInvalid:
		return domain.InvalidObservation[domain.RepoPath]()
	case domain.ObservationValid:
		path, err := domain.NewRepoPath(value.Value)
		if err != nil {
			return domain.InvalidObservation[domain.RepoPath]()
		}
		return domain.KnownObservation(path)
	default:
		return domain.InvalidObservation[domain.RepoPath]()
	}
}

func parseComparisonFileStatus(field comparisonJSONField) domain.Observation[ports.ComparisonFileStatus] {
	value := parseComparisonString(field)
	switch value.State {
	case domain.ObservationMissing:
		return domain.MissingObservation[ports.ComparisonFileStatus]()
	case domain.ObservationNull:
		return domain.NullObservation[ports.ComparisonFileStatus]()
	case domain.ObservationConflicted:
		return domain.ConflictedObservation[ports.ComparisonFileStatus]()
	case domain.ObservationInvalid:
		return domain.InvalidObservation[ports.ComparisonFileStatus]()
	case domain.ObservationValid:
		var status ports.ComparisonFileStatus
		switch value.Value {
		case "added":
			status = ports.ComparisonFileStatusAdded
		case "modified":
			status = ports.ComparisonFileStatusModified
		case "removed":
			status = ports.ComparisonFileStatusRemoved
		case "renamed":
			status = ports.ComparisonFileStatusRenamed
		default:
			return domain.UnsupportedObservation[ports.ComparisonFileStatus]()
		}
		return domain.KnownObservation(status)
	default:
		return domain.InvalidObservation[ports.ComparisonFileStatus]()
	}
}

func (view *githubComparisonView) parsePatch(field comparisonJSONField) domain.Observation[string] {
	patch := parseComparisonString(field)
	switch patch.State {
	case domain.ObservationValid:
		patchBytes := int64(len(patch.Value))
		if patchBytes > maximumComparisonPatchBytes {
			view.addIssue(ports.ComparisonIssuePatchLimited, 1)
			view.setFailure(ports.ComparisonFailureResourceLimit)
			return domain.LimitedObservation[string]()
		}
		return patch
	case domain.ObservationMissing:
		return domain.MissingObservation[string]()
	case domain.ObservationNull:
		return domain.NullObservation[string]()
	case domain.ObservationConflicted:
		return domain.ConflictedObservation[string]()
	default:
		return domain.InvalidObservation[string]()
	}
}

func comparisonFileCountsConsistent(additions, deletions, changes domain.Observation[int64]) bool {
	if !additions.Known() || !deletions.Known() || !changes.Known() {
		return false
	}
	if additions.Value > math.MaxInt64-deletions.Value {
		return false
	}
	return additions.Value+deletions.Value == changes.Value
}

func (view *githubComparisonView) retainFile(file ports.ComparisonFileObservation, groups map[string]*comparisonFileGroup) {
	if file.Filename.Known() {
		path := file.Filename.Value.String()
		group := groups[path]
		if group == nil {
			group = &comparisonFileGroup{exactMetadata: make(map[ports.ComparisonFileObservation]struct{})}
			groups[path] = group
		}
		key := comparisonFileMetadataKey(file)
		if _, duplicate := group.exactMetadata[key]; duplicate {
			view.recordDuplicateFile(group, &file)
			return
		}
		if !group.conflicted && group.known.contradicts(file) {
			view.conflictComparisonFileGroup(group)
		}
		if group.conflicted {
			view.markComparisonFileGroupObservation(&file)
		} else {
			group.known.remember(file)
		}
		index := len(view.files)
		view.files = append(view.files, file)
		group.indices = append(group.indices, index)
		group.exactMetadata[key] = struct{}{}
	} else {
		view.files = append(view.files, file)
	}
	view.counts.Retained++
}

func (view *githubComparisonView) recordFileWithoutRetention(file ports.ComparisonFileObservation, groups map[string]*comparisonFileGroup) {
	if !file.Filename.Known() {
		return
	}
	group := groups[file.Filename.Value.String()]
	if group == nil {
		return
	}
	key := comparisonFileMetadataKey(file)
	if _, duplicate := group.exactMetadata[key]; duplicate {
		view.recordDuplicateFile(group, &file)
		return
	}
	if !group.conflicted && group.known.contradicts(file) {
		view.conflictComparisonFileGroup(group)
	}
	if group.conflicted {
		view.markComparisonFileGroupObservation(&file)
	}
}

func (view *githubComparisonView) recordDuplicateFile(group *comparisonFileGroup, file *ports.ComparisonFileObservation) {
	view.counts.Duplicates++
	group.duplicateRows++
	if file.Conflicted {
		group.duplicateConflictedRows++
	}
	if group.conflicted {
		view.markComparisonFileGroupObservation(file)
	}
	view.addIssue(ports.ComparisonIssueDuplicateFileEntry, 1)
}

func (view *githubComparisonView) conflictComparisonFileGroup(group *comparisonFileGroup) {
	if group == nil || group.conflicted {
		return
	}
	group.conflicted = true
	for _, index := range group.indices {
		if index < 0 || index >= len(view.files) {
			continue
		}
		if !view.files[index].Conflicted {
			view.files[index].Conflicted = true
			view.counts.Conflicted++
		}
	}
	unconflictedDuplicates := group.duplicateRows - group.duplicateConflictedRows
	if unconflictedDuplicates > 0 {
		view.counts.Conflicted += unconflictedDuplicates
	}
	view.addIssue(ports.ComparisonIssueConflictedFileEntry, int64(len(group.indices))+group.duplicateRows)
	view.setFailure(ports.ComparisonFailureInvalidResponse)
}

func (view *githubComparisonView) markComparisonFileGroupObservation(file *ports.ComparisonFileObservation) {
	if file == nil {
		return
	}
	if !file.Conflicted {
		file.Conflicted = true
		view.counts.Conflicted++
	}
	view.addIssue(ports.ComparisonIssueConflictedFileEntry, 1)
	view.setFailure(ports.ComparisonFailureInvalidResponse)
}

func comparisonKnownValuesDiffer[T comparable](left, right domain.Observation[T]) bool {
	return left.Known() && right.Known() && left.Value != right.Value
}

func (view *githubComparisonView) addIssue(code ports.ComparisonIssueCode, count int64) {
	if view == nil || code == "" || count <= 0 {
		return
	}
	for index := range view.issues {
		if view.issues[index].Code == code {
			if view.issues[index].Count > math.MaxInt64-count {
				view.issues[index].Count = math.MaxInt64
			} else {
				view.issues[index].Count += count
			}
			return
		}
	}
	if len(view.issues) >= maximumComparisonIssueKinds {
		return
	}
	view.issues = append(view.issues, ports.ComparisonIssue{Code: code, Count: count})
}

func (view *githubComparisonView) addAcquisitionIssue(kind ports.ComparisonFailureKind) {
	view.addIssue(ports.ComparisonIssueAcquisitionFailure, 1)
	switch kind {
	case ports.ComparisonFailureCanceled:
		view.addIssue(ports.ComparisonIssueCanceled, 1)
	case ports.ComparisonFailureDeadline:
		view.addIssue(ports.ComparisonIssueDeadline, 1)
	}
}

func (view *githubComparisonView) setFailure(kind ports.ComparisonFailureKind) {
	if view == nil || kind == "" {
		return
	}
	if view.failure == "" || comparisonFailurePriority(kind) > comparisonFailurePriority(view.failure) {
		view.failure = kind
	}
}

func comparisonFailurePriority(kind ports.ComparisonFailureKind) int {
	switch kind {
	case ports.ComparisonFailureCanceled, ports.ComparisonFailureDeadline:
		return 4
	case ports.ComparisonFailureResourceLimit:
		return 3
	case ports.ComparisonFailureInvalidResponse:
		return 2
	case ports.ComparisonFailureSource:
		return 1
	default:
		return 1
	}
}

func (view *githubComparisonView) failForContext(err error) error {
	kind := comparisonContextFailure(err)
	view.addContextIssue(err)
	view.setFailure(kind)
	return ports.NewComparisonError(kind)
}

func (view *githubComparisonView) addContextIssue(err error) {
	if comparisonContextFailure(err) == ports.ComparisonFailureDeadline {
		view.addIssue(ports.ComparisonIssueDeadline, 1)
	} else {
		view.addIssue(ports.ComparisonIssueCanceled, 1)
	}
}

func comparisonContextFailure(err error) ports.ComparisonFailureKind {
	if errors.Is(err, context.DeadlineExceeded) {
		return ports.ComparisonFailureDeadline
	}
	return ports.ComparisonFailureCanceled
}

func neutralComparisonTransportError(err error) *ports.ComparisonError {
	var transport *TransportError
	if !errors.As(err, &transport) || transport == nil {
		return ports.NewComparisonError(ports.ComparisonFailureSource)
	}
	switch transport.Class() {
	case ErrorInvalidInput:
		return ports.NewComparisonError(ports.ComparisonFailureInvalidIdentity)
	case ErrorAuthenticationMissing:
		return ports.NewComparisonError(ports.ComparisonFailureAuthenticationMissing)
	case ErrorAuthenticationRejected:
		return ports.NewComparisonError(ports.ComparisonFailureAuthenticationRejected)
	case ErrorPermissionDenied:
		return ports.NewComparisonError(ports.ComparisonFailurePermissionDenied)
	case ErrorNotFoundOrHidden:
		return ports.NewComparisonError(ports.ComparisonFailureNotFoundOrHidden)
	case ErrorRateLimited:
		return ports.NewComparisonError(ports.ComparisonFailureRateLimited)
	case ErrorTransientTransport:
		return ports.NewComparisonError(ports.ComparisonFailureTransientTransport)
	case ErrorUnsupportedAPIVersion:
		return ports.NewComparisonError(ports.ComparisonFailureUnsupportedAPIVersion)
	case ErrorResourceLimit:
		return ports.NewComparisonError(ports.ComparisonFailureResourceLimit)
	case ErrorCanceled:
		return ports.NewComparisonError(ports.ComparisonFailureCanceled)
	case ErrorDeadline:
		return ports.NewComparisonError(ports.ComparisonFailureDeadline)
	case ErrorUnsafeDestination:
		return ports.NewComparisonError(ports.ComparisonFailureUnsafeDestination)
	case ErrorUnsafeRedirect:
		return ports.NewComparisonError(ports.ComparisonFailureUnsafeRedirect)
	case ErrorTransportSecurity:
		return ports.NewComparisonError(ports.ComparisonFailureTransportSecurity)
	case ErrorInvalidResponse:
		return ports.NewComparisonError(ports.ComparisonFailureInvalidResponse)
	default:
		return ports.NewComparisonError(ports.ComparisonFailureSource)
	}
}

func (view *githubComparisonView) Retained() bool {
	return view != nil && !view.released.Load()
}

func (view *githubComparisonView) Repository() ports.PublicRepositoryIdentity {
	if !view.Retained() {
		return ports.PublicRepositoryIdentity{}
	}
	return view.repository
}

func (view *githubComparisonView) RequestedOriginal() domain.SHA {
	if !view.Retained() {
		return domain.SHA{}
	}
	return view.original
}

func (view *githubComparisonView) RequestedHead() domain.SHA {
	if !view.Retained() {
		return domain.SHA{}
	}
	return view.head
}

func (view *githubComparisonView) ReturnedBase() domain.Observation[domain.SHA] {
	if !view.Retained() {
		return domain.Observation[domain.SHA]{}
	}
	return view.base
}

func (view *githubComparisonView) MergeBase() domain.Observation[domain.SHA] {
	if !view.Retained() {
		return domain.Observation[domain.SHA]{}
	}
	return view.mergeBase
}

func (view *githubComparisonView) ProviderStatus() domain.Observation[ports.ComparisonProviderStatus] {
	if !view.Retained() {
		return domain.Observation[ports.ComparisonProviderStatus]{}
	}
	return view.status
}

func (view *githubComparisonView) AheadBy() domain.Observation[int64] {
	if !view.Retained() {
		return domain.Observation[int64]{}
	}
	return view.aheadBy
}

func (view *githubComparisonView) BehindBy() domain.Observation[int64] {
	if !view.Retained() {
		return domain.Observation[int64]{}
	}
	return view.behindBy
}

func (view *githubComparisonView) Relationship() ports.VerifiedRelationship {
	if !view.Retained() {
		return ports.VerifiedRelationshipUnknown
	}
	return view.relationship
}

func (view *githubComparisonView) FileListObservation() domain.Observation[ports.ComparisonFileListPresence] {
	if !view.Retained() {
		return domain.Observation[ports.ComparisonFileListPresence]{}
	}
	return view.filesState
}

func (view *githubComparisonView) FileListCoverage() ports.ComparisonFileListCoverage {
	if !view.Retained() {
		return ports.ComparisonFileListCoverageUnknown
	}
	return view.coverage
}

func (view *githubComparisonView) Counts() ports.ComparisonFileCounts {
	if !view.Retained() {
		return ports.ComparisonFileCounts{}
	}
	return view.counts
}

func (view *githubComparisonView) Issues() []ports.ComparisonIssue {
	if !view.Retained() || len(view.issues) == 0 {
		return nil
	}
	return append([]ports.ComparisonIssue(nil), view.issues...)
}

func (view *githubComparisonView) FileCount() int {
	if !view.Retained() {
		return 0
	}
	return len(view.files)
}

func (view *githubComparisonView) FileAt(index int) (ports.ComparisonFileObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.files) {
		return ports.ComparisonFileObservation{}, false
	}
	return view.files[index], true
}

func (view *githubComparisonView) Release() {
	if view == nil {
		return
	}
	view.releaseOnce.Do(func() {
		for index := range view.files {
			view.files[index] = ports.ComparisonFileObservation{}
		}
		view.files = nil
		view.issues = nil
		view.repository = ports.PublicRepositoryIdentity{}
		view.original, view.head = domain.SHA{}, domain.SHA{}
		view.base, view.mergeBase = domain.Observation[domain.SHA]{}, domain.Observation[domain.SHA]{}
		view.status = domain.Observation[ports.ComparisonProviderStatus]{}
		view.aheadBy, view.behindBy = domain.Observation[int64]{}, domain.Observation[int64]{}
		view.relationship = ports.VerifiedRelationshipUnknown
		view.filesState = domain.Observation[ports.ComparisonFileListPresence]{}
		view.coverage = ports.ComparisonFileListCoverageUnknown
		view.counts = ports.ComparisonFileCounts{}
		if view.lease != nil {
			view.lease.Release()
			view.lease = nil
		}
		view.released.Store(true)
	})
}
