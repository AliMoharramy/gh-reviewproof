package patch

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

// MaxEndpointBytes is the maximum decoded size admitted for either endpoint.
const MaxEndpointBytes = 1 << 20

// ReplayMemoryEstimateBytes returns a conservative C16 admission estimate for
// parser metadata, candidate facts, and both domain-constructor fact copies.
// Endpoint bytes are borrowed and excluded. This is not an invocation budget,
// a retained-heap measurement, or a promise about allocator traffic.
func ReplayMemoryEstimateBytes(patchBytes int) (uint64, bool) {
	if patchBytes < 0 || patchBytes > MaxPatchBytes {
		return 0, false
	}
	return uint64(patchBytes)*64 + 4096, true
}

// Verify checks two eligible immutable text endpoints against the selected
// C13 patch syntax and returns domain-owned verified facts only after complete
// replay, EOF, and metadata validation succeed.
//
// Endpoint and selected-patch byte slices are borrowed. Endpoint bytes must
// still correspond to the independently verified C12 acquisition evidence at
// this call, and neither input may be mutated during Verify. Pre-call changes
// that invalidate acquisition provenance are not authorized by borrowing.
// Endpoints are never copied; Parse owns one copy of selected patch bytes.
// Temporary replay state consists of two streaming line cursors, parsed C13
// records, and bounded candidate facts. The parser's dense near-limit
// allocation traffic can exceed its input size; C16 should use
// ReplayMemoryEstimateBytes before admitting concurrent work.
// Cancellation is observed at bounded checkpoints; concurrent cancellation
// can still race with a successful return under normal Go context semantics.
func Verify(ctx context.Context, input VerificationInput) (domain.PatchResult, *VerificationError) {
	if ctx == nil {
		return failureOutcome(VerifyFailureInvalidContext, MetadataFieldUnknown, domain.ObservationUnknown)
	}
	if kind := verificationContextFailure(ctx); kind != "" {
		return failureOutcome(kind, MetadataFieldUnknown, domain.ObservationUnknown)
	}

	oldEndpoint, diagnostic := admitEndpoint(ctx, input.Old)
	if diagnostic != nil {
		return failureOutcome(diagnostic.kind, diagnostic.metadataField, diagnostic.observationState)
	}
	headEndpoint, diagnostic := admitEndpoint(ctx, input.Head)
	if diagnostic != nil {
		return failureOutcome(diagnostic.kind, diagnostic.metadataField, diagnostic.observationState)
	}

	equal, kind := equalBytes(ctx, oldEndpoint.content, headEndpoint.content)
	if kind != "" {
		return failureOutcome(kind, MetadataFieldUnknown, domain.ObservationUnknown)
	}
	if equal {
		// Optional diff metadata describes a patch observation, not endpoint
		// identity. It cannot manufacture changed-line facts on this path.
		return verifiedOutcomeWithContext(ctx, domain.PatchIdenticalBytesVerified, nil, nil)
	}

	additions, diagnostic := requiredTotal(input.Additions, MetadataAdditions)
	if diagnostic != nil {
		return failureOutcome(diagnostic.kind, diagnostic.metadataField, diagnostic.observationState)
	}
	deletions, diagnostic := requiredTotal(input.Deletions, MetadataDeletions)
	if diagnostic != nil {
		return failureOutcome(diagnostic.kind, diagnostic.metadataField, diagnostic.observationState)
	}
	changes, hasChanges, diagnostic := optionalTotal(input.Changes, MetadataChanges)
	if diagnostic != nil {
		return failureOutcome(diagnostic.kind, diagnostic.metadataField, diagnostic.observationState)
	}
	if hasChanges && (additions > uint64(maxInt64)-deletions || changes != additions+deletions) {
		return failureOutcome(VerifyFailureInvalidMetadata, MetadataChanges, input.Changes.State)
	}

	parsed, diagnostic := parseSelectedPatch(ctx, input.Patch)
	if diagnostic != nil {
		return failureOutcome(diagnostic.kind, diagnostic.metadataField, diagnostic.observationState)
	}

	removed, insertions, actualAdds, actualDeletes, diagnostic := replay(ctx, parsed, oldEndpoint, headEndpoint)
	if diagnostic != nil {
		return failureOutcome(diagnostic.kind, diagnostic.metadataField, diagnostic.observationState)
	}
	if actualAdds != additions || actualDeletes != deletions {
		return failureOutcome(VerifyFailurePatchMismatch, MetadataFieldUnknown, domain.ObservationUnknown)
	}
	return verifiedOutcomeWithContext(ctx, domain.PatchLineReconstructionVerified, removed, insertions)
}

type replayEndpoint struct {
	content   []byte
	lineCount uint64
}

func admitEndpoint(ctx context.Context, input EndpointInput) (replayEndpoint, *VerificationError) {
	if input.availability > EndpointAvailable || input.eligibility > EndpointIdentityConflict {
		return replayEndpoint{}, newVerificationError(VerifyFailureInvalidResponse)
	}

	switch input.eligibility {
	case EndpointEligibilityUnknown:
		if input.content != nil {
			return replayEndpoint{}, newVerificationError(VerifyFailureInvalidResponse)
		}
		return replayEndpoint{}, newVerificationError(VerifyFailureBaselineUnavailable)
	case EndpointUnsupportedEncoding, EndpointLFSAmbiguous:
		return replayEndpoint{}, newVerificationError(VerifyFailureUnsupportedEncoding)
	case EndpointUnsupportedFileType:
		return replayEndpoint{}, newVerificationError(VerifyFailureUnsupportedFileType)
	case EndpointIdentityConflict:
		return replayEndpoint{}, newVerificationError(VerifyFailureIdentityConflict)
	case EndpointEligible:
		// Admission continues below.
	default:
		return replayEndpoint{}, newVerificationError(VerifyFailureInvalidResponse)
	}

	if input.availability == EndpointUnavailable {
		if input.content != nil {
			return replayEndpoint{}, newVerificationError(VerifyFailureInvalidResponse)
		}
		return replayEndpoint{}, newVerificationError(VerifyFailureBaselineUnavailable)
	}
	if len(input.content) > MaxEndpointBytes {
		return replayEndpoint{}, newVerificationError(VerifyFailureResourceLimit)
	}
	lineCount, kind := inspectText(ctx, input.content)
	if kind != "" {
		return replayEndpoint{}, newVerificationError(kind)
	}
	return replayEndpoint{content: input.content, lineCount: lineCount}, nil
}

func inspectText(ctx context.Context, content []byte) (uint64, VerificationFailure) {
	var newlineCount uint64
	nextContextCheck := 0
	for offset := 0; offset < len(content); {
		if offset >= nextContextCheck {
			if kind := verificationContextFailure(ctx); kind != "" {
				return 0, kind
			}
			nextContextCheck = offset + 4096
		}
		value := content[offset]
		if value == 0 || value == '\r' {
			return 0, VerifyFailureUnsupportedEncoding
		}
		if value < utf8.RuneSelf {
			if value == '\n' {
				newlineCount++
			}
			offset++
			continue
		}
		runeValue, size := utf8.DecodeRune(content[offset:])
		if runeValue == utf8.RuneError && size == 1 {
			return 0, VerifyFailureUnsupportedEncoding
		}
		offset += size
	}
	if kind := verificationContextFailure(ctx); kind != "" {
		return 0, kind
	}
	if len(content) == 0 {
		return 0, ""
	}
	if content[len(content)-1] != '\n' {
		newlineCount++
	}
	return newlineCount, ""
}

func equalBytes(ctx context.Context, left, right []byte) (bool, VerificationFailure) {
	if len(left) != len(right) {
		return false, ""
	}
	for index := range left {
		if index&4095 == 0 {
			if kind := verificationContextFailure(ctx); kind != "" {
				return false, kind
			}
		}
		if left[index] != right[index] {
			return false, ""
		}
	}
	if kind := verificationContextFailure(ctx); kind != "" {
		return false, kind
	}
	return true, ""
}

func requiredTotal(observation domain.Observation[int64], field MetadataField) (uint64, *VerificationError) {
	if !observation.Known() {
		return 0, &VerificationError{
			kind: VerifyFailureMetadataUnavailable, metadataField: field, observationState: observation.State,
		}
	}
	if observation.Value < 0 {
		return 0, &VerificationError{
			kind: VerifyFailureInvalidMetadata, metadataField: field, observationState: observation.State,
		}
	}
	return uint64(observation.Value), nil
}

func optionalTotal(observation domain.Observation[int64], field MetadataField) (uint64, bool, *VerificationError) {
	switch observation.State {
	case domain.ObservationUnknown, domain.ObservationMissing, domain.ObservationNull:
		return 0, false, nil
	case domain.ObservationValid:
		if observation.Value < 0 {
			return 0, false, &VerificationError{
				kind: VerifyFailureInvalidMetadata, metadataField: field, observationState: observation.State,
			}
		}
		return uint64(observation.Value), true, nil
	default:
		return 0, false, &VerificationError{
			kind: VerifyFailureMetadataUnavailable, metadataField: field, observationState: observation.State,
		}
	}
}

func parseSelectedPatch(ctx context.Context, input PatchInput) (*ParsedPatch, *VerificationError) {
	switch input.state {
	case PatchStateUnknown:
		if input.data != nil {
			return nil, newVerificationError(VerifyFailureInvalidResponse)
		}
		return nil, newVerificationError(VerifyFailurePatchUnavailable)
	case PatchMissing:
		if input.data != nil {
			return nil, newVerificationError(VerifyFailureInvalidResponse)
		}
		return nil, newVerificationError(VerifyFailurePatchMissing)
	case PatchUnavailable:
		if input.data != nil {
			return nil, newVerificationError(VerifyFailureInvalidResponse)
		}
		return nil, newVerificationError(VerifyFailurePatchUnavailable)
	case PatchUnsupported:
		return nil, newVerificationError(VerifyFailurePatchUnsupported)
	case PatchConflicted:
		return nil, newVerificationError(VerifyFailurePatchConflicted)
	case PatchLimited:
		return nil, newVerificationError(VerifyFailureResourceLimit)
	case PatchSelected:
		if input.data == nil {
			return nil, newVerificationError(VerifyFailureInvalidResponse)
		}
	default:
		return nil, newVerificationError(VerifyFailureInvalidResponse)
	}
	if len(input.data) > MaxPatchBytes {
		return nil, newVerificationError(VerifyFailureResourceLimit)
	}
	parsed, err := Parse(ctx, input.data)
	if err == nil {
		if parsed == nil {
			return nil, newVerificationError(VerifyFailureInvalidResponse)
		}
		return parsed, nil
	}
	var parseErr *ParseError
	if !errors.As(err, &parseErr) || parseErr == nil {
		return nil, newVerificationError(VerifyFailureInvalidResponse)
	}
	switch parseErr.Kind() {
	case FailureEmpty, FailureMalformed:
		return nil, newVerificationError(VerifyFailurePatchMismatch)
	case FailureUnsupported:
		return nil, newVerificationError(VerifyFailurePatchUnsupported)
	case FailureResourceLimit:
		return nil, newVerificationError(VerifyFailureResourceLimit)
	case FailureCanceled:
		return nil, newVerificationError(VerifyFailureCanceled)
	case FailureDeadline:
		return nil, newVerificationError(VerifyFailureDeadline)
	case FailureInvalidContext:
		return nil, newVerificationError(VerifyFailureInvalidContext)
	case FailureMissing:
		return nil, newVerificationError(VerifyFailurePatchMissing)
	default:
		return nil, newVerificationError(VerifyFailureInvalidResponse)
	}
}

type replayLine struct {
	content    []byte
	terminated bool
	index      uint64
}

type lineCursor struct {
	content   []byte
	lineCount uint64
	offset    int
	index     uint64
}

func (cursor *lineCursor) next(ctx context.Context) (replayLine, bool, VerificationFailure) {
	if cursor.index >= cursor.lineCount {
		return replayLine{}, false, ""
	}
	start := cursor.offset
	for cursor.offset < len(cursor.content) {
		if cursor.offset&4095 == 0 {
			if kind := verificationContextFailure(ctx); kind != "" {
				return replayLine{}, false, kind
			}
		}
		if cursor.content[cursor.offset] == '\n' {
			line := replayLine{content: cursor.content[start:cursor.offset], terminated: true, index: cursor.index}
			cursor.offset++
			cursor.index++
			return line, true, ""
		}
		cursor.offset++
	}
	line := replayLine{content: cursor.content[start:], index: cursor.index}
	cursor.index++
	return line, true, ""
}

func (line replayLine) matches(ctx context.Context, payload string) (bool, VerificationFailure) {
	if len(line.content) != len(payload) {
		return false, ""
	}
	for index, value := range line.content {
		if index&4095 == 0 {
			if kind := verificationContextFailure(ctx); kind != "" {
				return false, kind
			}
		}
		if value != payload[index] {
			return false, ""
		}
	}
	if kind := verificationContextFailure(ctx); kind != "" {
		return false, kind
	}
	return true, ""
}

func sameLine(ctx context.Context, left, right replayLine) (bool, VerificationFailure) {
	if len(left.content) != len(right.content) || left.terminated != right.terminated {
		return false, ""
	}
	for index, value := range left.content {
		if index&4095 == 0 {
			if kind := verificationContextFailure(ctx); kind != "" {
				return false, kind
			}
		}
		if value != right.content[index] {
			return false, ""
		}
	}
	if kind := verificationContextFailure(ctx); kind != "" {
		return false, kind
	}
	return true, ""
}

func validLineEOF(line replayLine, lineCount uint64, marked bool) bool {
	isFinal := line.index+1 == lineCount
	if marked {
		return isFinal && !line.terminated
	}
	return !isFinal || line.terminated
}

type editGroup struct {
	active    bool
	boundary  uint64
	additions uint64
	deletions uint64
}

func replay(
	ctx context.Context,
	parsed *ParsedPatch,
	oldEndpoint, headEndpoint replayEndpoint,
) ([]domain.LineRange, []int, uint64, uint64, *VerificationError) {
	if parsed == nil || parsed.HunkCount() == 0 {
		return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
	}
	oldCursor := lineCursor{content: oldEndpoint.content, lineCount: oldEndpoint.lineCount}
	headCursor := lineCursor{content: headEndpoint.content, lineCount: headEndpoint.lineCount}
	var oldPosition, newPosition uint64
	var additions, deletions uint64
	var removed []domain.LineRange
	var insertionBoundaries []int
	var edits editGroup

	finishEdits := func() *VerificationError {
		if !edits.active {
			return nil
		}
		if edits.additions > 0 && edits.deletions == 0 {
			if edits.boundary > oldEndpoint.lineCount {
				return newVerificationError(VerifyFailureInvalidResponse)
			}
			boundary := int(edits.boundary)
			if len(insertionBoundaries) == 0 || boundary > insertionBoundaries[len(insertionBoundaries)-1] {
				insertionBoundaries = append(insertionBoundaries, boundary)
			} else if boundary < insertionBoundaries[len(insertionBoundaries)-1] {
				return newVerificationError(VerifyFailureInvalidResponse)
			}
		}
		edits = editGroup{}
		return nil
	}

	for hunkIndex := 0; hunkIndex < parsed.HunkCount(); hunkIndex++ {
		if kind := verificationContextFailure(ctx); kind != "" {
			return nil, nil, 0, 0, newVerificationError(kind)
		}
		hunk, ok := parsed.HunkAt(hunkIndex)
		if !ok || !hunk.Valid() {
			return nil, nil, 0, 0, newVerificationError(VerifyFailureInvalidResponse)
		}
		oldRange, newRange := hunk.OldRange(), hunk.NewRange()
		oldBefore, oldStartOK := oldRange.BeforeLines()
		oldEnd, oldEndOK := oldRange.EndBoundary()
		newBefore, newStartOK := newRange.BeforeLines()
		newEnd, newEndOK := newRange.EndBoundary()
		if !oldStartOK || !oldEndOK || !newStartOK || !newEndOK ||
			oldBefore > oldEndpoint.lineCount || oldEnd > oldEndpoint.lineCount ||
			newBefore > headEndpoint.lineCount || newEnd > headEndpoint.lineCount ||
			oldBefore < oldPosition || newBefore < newPosition {
			return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
		}
		oldGap, newGap := oldBefore-oldPosition, newBefore-newPosition
		if oldGap != newGap {
			return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
		}
		if oldGap > 0 {
			if diagnostic := finishEdits(); diagnostic != nil {
				return nil, nil, 0, 0, diagnostic
			}
			for remaining := oldGap; remaining > 0; remaining-- {
				oldLine, oldOK, oldFailure := oldCursor.next(ctx)
				headLine, headOK, headFailure := headCursor.next(ctx)
				if oldFailure != "" {
					return nil, nil, 0, 0, newVerificationError(oldFailure)
				}
				if headFailure != "" {
					return nil, nil, 0, 0, newVerificationError(headFailure)
				}
				if !oldOK || !headOK {
					return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
				}
				equal, failure := sameLine(ctx, oldLine, headLine)
				if failure != "" {
					return nil, nil, 0, 0, newVerificationError(failure)
				}
				if !equal {
					return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
				}
				oldPosition++
				newPosition++
			}
		}

		var consumedOld, consumedNew uint64
		for operationIndex := 0; operationIndex < hunk.OperationCount(); operationIndex++ {
			if kind := verificationContextFailure(ctx); kind != "" {
				return nil, nil, 0, 0, newVerificationError(kind)
			}
			operation, ok := hunk.OperationAt(operationIndex)
			if !ok || !operation.Valid() {
				return nil, nil, 0, 0, newVerificationError(VerifyFailureInvalidResponse)
			}
			payload, present := operation.Payload()
			if !present {
				return nil, nil, 0, 0, newVerificationError(VerifyFailureInvalidResponse)
			}
			switch operation.Kind() {
			case OperationContext:
				oldLine, oldOK, oldFailure := oldCursor.next(ctx)
				headLine, headOK, headFailure := headCursor.next(ctx)
				if oldFailure != "" {
					return nil, nil, 0, 0, newVerificationError(oldFailure)
				}
				if headFailure != "" {
					return nil, nil, 0, 0, newVerificationError(headFailure)
				}
				if !oldOK || !headOK || oldPosition >= oldEnd || newPosition >= newEnd {
					return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
				}
				matchesPayload, failure := oldLine.matches(ctx, payload)
				if failure != "" {
					return nil, nil, 0, 0, newVerificationError(failure)
				}
				if !matchesPayload ||
					!validLineEOF(oldLine, oldEndpoint.lineCount, operation.MarksOldEOF()) ||
					!validLineEOF(headLine, headEndpoint.lineCount, operation.MarksNewEOF()) {
					return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
				}
				equal, failure := sameLine(ctx, oldLine, headLine)
				if failure != "" {
					return nil, nil, 0, 0, newVerificationError(failure)
				}
				if !equal {
					return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
				}
				if diagnostic := finishEdits(); diagnostic != nil {
					return nil, nil, 0, 0, diagnostic
				}
				oldPosition++
				newPosition++
				consumedOld++
				consumedNew++
			case OperationRemoval:
				oldLine, oldOK, oldFailure := oldCursor.next(ctx)
				if oldFailure != "" {
					return nil, nil, 0, 0, newVerificationError(oldFailure)
				}
				if !oldOK || oldPosition >= oldEnd {
					return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
				}
				matchesPayload, failure := oldLine.matches(ctx, payload)
				if failure != "" {
					return nil, nil, 0, 0, newVerificationError(failure)
				}
				if !matchesPayload || !validLineEOF(oldLine, oldEndpoint.lineCount, operation.MarksOldEOF()) {
					return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
				}
				if !edits.active {
					edits.active = true
					edits.boundary = oldPosition
				}
				if edits.deletions == ^uint64(0) || deletions == ^uint64(0) {
					return nil, nil, 0, 0, newVerificationError(VerifyFailureResourceLimit)
				}
				edits.deletions++
				deletions++
				lineNumber := int(oldLine.index + 1) // endpoint admission bounds this to 1 MiB.
				if len(removed) == 0 || removed[len(removed)-1].End+1 != lineNumber {
					single, err := domain.NewSingleLineRange(lineNumber)
					if err != nil {
						return nil, nil, 0, 0, newVerificationError(VerifyFailureInvalidResponse)
					}
					removed = append(removed, single)
				} else {
					merged, err := domain.NewLineRange(removed[len(removed)-1].Start, lineNumber)
					if err != nil {
						return nil, nil, 0, 0, newVerificationError(VerifyFailureInvalidResponse)
					}
					removed[len(removed)-1] = merged
				}
				oldPosition++
				consumedOld++
			case OperationAddition:
				headLine, headOK, headFailure := headCursor.next(ctx)
				if headFailure != "" {
					return nil, nil, 0, 0, newVerificationError(headFailure)
				}
				if !headOK || newPosition >= newEnd {
					return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
				}
				matchesPayload, failure := headLine.matches(ctx, payload)
				if failure != "" {
					return nil, nil, 0, 0, newVerificationError(failure)
				}
				if !matchesPayload || !validLineEOF(headLine, headEndpoint.lineCount, operation.MarksNewEOF()) {
					return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
				}
				if !edits.active {
					edits.active = true
					edits.boundary = oldPosition
				}
				if edits.additions == ^uint64(0) || additions == ^uint64(0) {
					return nil, nil, 0, 0, newVerificationError(VerifyFailureResourceLimit)
				}
				edits.additions++
				additions++
				newPosition++
				consumedNew++
			default:
				return nil, nil, 0, 0, newVerificationError(VerifyFailureInvalidResponse)
			}
		}
		if consumedOld != oldRange.Count() || consumedNew != newRange.Count() ||
			oldPosition != oldEnd || newPosition != newEnd {
			return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
		}
	}

	oldSuffix, headSuffix := oldEndpoint.lineCount-oldPosition, headEndpoint.lineCount-newPosition
	if oldSuffix != headSuffix {
		return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
	}
	if oldSuffix > 0 {
		if diagnostic := finishEdits(); diagnostic != nil {
			return nil, nil, 0, 0, diagnostic
		}
		for remaining := oldSuffix; remaining > 0; remaining-- {
			oldLine, oldOK, oldFailure := oldCursor.next(ctx)
			headLine, headOK, headFailure := headCursor.next(ctx)
			if oldFailure != "" {
				return nil, nil, 0, 0, newVerificationError(oldFailure)
			}
			if headFailure != "" {
				return nil, nil, 0, 0, newVerificationError(headFailure)
			}
			if !oldOK || !headOK {
				return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
			}
			equal, failure := sameLine(ctx, oldLine, headLine)
			if failure != "" {
				return nil, nil, 0, 0, newVerificationError(failure)
			}
			if !equal {
				return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
			}
			oldPosition++
			newPosition++
		}
	}
	if diagnostic := finishEdits(); diagnostic != nil {
		return nil, nil, 0, 0, diagnostic
	}
	if oldPosition != oldEndpoint.lineCount || newPosition != headEndpoint.lineCount ||
		oldCursor.index != oldEndpoint.lineCount || headCursor.index != headEndpoint.lineCount {
		return nil, nil, 0, 0, newVerificationError(VerifyFailurePatchMismatch)
	}
	for _, interval := range removed {
		if kind := verificationContextFailure(ctx); kind != "" {
			return nil, nil, 0, 0, newVerificationError(kind)
		}
		if !interval.Valid() || uint64(interval.End) > oldEndpoint.lineCount {
			return nil, nil, 0, 0, newVerificationError(VerifyFailureInvalidResponse)
		}
	}
	for _, boundary := range insertionBoundaries {
		if kind := verificationContextFailure(ctx); kind != "" {
			return nil, nil, 0, 0, newVerificationError(kind)
		}
		if boundary < 0 || uint64(boundary) > oldEndpoint.lineCount {
			return nil, nil, 0, 0, newVerificationError(VerifyFailureInvalidResponse)
		}
	}
	return removed, insertionBoundaries, additions, deletions, nil
}

func verificationContextFailure(ctx context.Context) VerificationFailure {
	if ctx == nil {
		return VerifyFailureInvalidContext
	}
	select {
	case <-ctx.Done():
		err := ctx.Err()
		if errors.Is(err, context.DeadlineExceeded) {
			return VerifyFailureDeadline
		}
		return VerifyFailureCanceled
	default:
	}
	err := ctx.Err()
	if errors.Is(err, context.DeadlineExceeded) {
		return VerifyFailureDeadline
	}
	if errors.Is(err, context.Canceled) {
		return VerifyFailureCanceled
	}
	return ""
}

func newVerificationError(kind VerificationFailure) *VerificationError {
	return &VerificationError{kind: kind}
}

func failureOutcome(kind VerificationFailure, field MetadataField, state domain.ObservationState) (domain.PatchResult, *VerificationError) {
	verification, reason := failureStateAndReason(kind)
	result, err := domain.NewPatchResult(verification, nil, reason)
	if err != nil {
		return domain.PatchResult{}, newVerificationError(VerifyFailureInvalidResponse)
	}
	return result, &VerificationError{kind: kind, metadataField: field, observationState: state}
}

// failureStateAndReason uses only the approved wire vocabulary. Baseline
// unavailability is reserved for missing endpoint evidence; missing,
// unavailable, or unknown patch selection uses patch_missing. Metadata states
// (missing/null/unknown, invalid, conflicted, or limited), unsupported patch
// formats, resource limits, and cancellation use invalid_response while the
// sanitized VerificationError retains their specific internal category and
// metadata observation state. Endpoint encoding, file type, and identity
// conflicts retain their distinct approved reasons.
func failureStateAndReason(kind VerificationFailure) (domain.PatchVerification, domain.Reason) {
	switch kind {
	case VerifyFailurePatchMismatch:
		return domain.PatchFailed, domain.ReasonPatchMismatch
	case VerifyFailureInvalidResponse, VerifyFailureInvalidMetadata:
		return domain.PatchFailed, domain.ReasonInvalidResponse
	case VerifyFailurePatchConflicted, VerifyFailureIdentityConflict:
		return domain.PatchUnavailable, domain.ReasonIdentityConflict
	case VerifyFailurePatchMissing, VerifyFailurePatchUnavailable:
		return domain.PatchUnavailable, domain.ReasonPatchMissing
	case VerifyFailureUnsupportedEncoding:
		return domain.PatchUnavailable, domain.ReasonBinaryOrUnsupportedEncoding
	case VerifyFailureBaselineUnavailable:
		return domain.PatchUnavailable, domain.ReasonBaselineUnavailable
	case VerifyFailureUnsupportedFileType:
		return domain.PatchUnavailable, domain.ReasonUnsupportedFileType
	case VerifyFailurePatchUnsupported,
		VerifyFailureResourceLimit,
		VerifyFailureCanceled,
		VerifyFailureDeadline,
		VerifyFailureInvalidContext,
		VerifyFailureMetadataUnavailable:
		return domain.PatchUnavailable, domain.ReasonInvalidResponse
	default:
		return domain.PatchUnavailable, domain.ReasonInvalidResponse
	}
}

func verifiedOutcome(
	verification domain.PatchVerification,
	removed []domain.LineRange,
	insertions []int,
) (domain.PatchResult, *VerificationError) {
	facts, err := domain.NewVerifiedPatch(verification, removed, insertions)
	if err != nil {
		return domain.PatchResult{}, newVerificationError(VerifyFailureInvalidResponse)
	}
	result, err := domain.NewPatchResult(verification, &facts, domain.ReasonNone)
	if err != nil {
		return domain.PatchResult{}, newVerificationError(VerifyFailureInvalidResponse)
	}
	return result, nil
}

func verifiedOutcomeWithContext(
	ctx context.Context,
	verification domain.PatchVerification,
	removed []domain.LineRange,
	insertions []int,
) (domain.PatchResult, *VerificationError) {
	if kind := verificationContextFailure(ctx); kind != "" {
		return failureOutcome(kind, MetadataFieldUnknown, domain.ObservationUnknown)
	}
	result, diagnostic := verifiedOutcome(verification, removed, insertions)
	if diagnostic != nil {
		return result, diagnostic
	}
	if kind := verificationContextFailure(ctx); kind != "" {
		return failureOutcome(kind, MetadataFieldUnknown, domain.ObservationUnknown)
	}
	return result, nil
}

const maxInt64 = int64(^uint64(0) >> 1)
