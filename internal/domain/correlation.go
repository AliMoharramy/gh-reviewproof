package domain

import "sort"

// Correlate compares one reconciled anchor with immutable endpoint identities
// and C14-verified patch facts. It performs O(r+b) work for r removed ranges
// and b insertion boundaries and never allocates in proportion to a line
// coordinate.
func Correlate(input CorrelationInput) Evidence {
	reasons := correlationInputReasons(input)
	anchor, anchorEligible := inspectCorrelationAnchor(input.Anchor, &reasons)
	anchorIdentityEligible := correlationAnchorIdentityEligible(input.Anchor, anchor)
	relationship, relationshipEligible := inspectCommitRelationship(input.Relationship, &reasons)
	if anchor.OriginalCommit.Known() && relationship.OriginalCommit.Known() &&
		anchor.OriginalCommit.Value != relationship.OriginalCommit.Value {
		addCorrelationReason(&reasons, ReasonIdentityConflict)
		relationshipEligible = false
	}

	original, originalIdentityValid := inspectImmutableFile(
		input.OriginalFile, relationship.OriginalCommit, anchor.Path, &reasons,
	)
	head, headIdentityValid := inspectImmutableFile(
		input.HeadFile, relationship.HeadCommit, anchor.Path, &reasons,
	)
	comparison, comparisonCoverageValid := inspectComparisonFile(input.ComparisonFile, input.ComparisonFiles, anchor.Path, &reasons)

	var patchReasons []Reason
	patchVerification, patchValid := inspectCorrelationPatch(input.Patch, &patchReasons)
	fileChanged := UnknownObservation[bool]()
	fileChangeConflict := false
	samePathEndpointsAvailable := relationshipEligible && relationship.OriginalCommit.Known() &&
		(relationship.Kind == CommitRelationAncestor || relationship.Kind == CommitRelationIdentical) &&
		originalIdentityValid && original.identity == EndpointIdentityRegularFile &&
		headIdentityValid && head.identity == EndpointIdentityRegularFile
	if samePathEndpointsAvailable {
		equalBlobs := original.blob.Value == head.blob.Value
		if input.Relationship.Kind == CommitRelationIdentical && !equalBlobs {
			addCorrelationReason(&reasons, ReasonIdentityConflict)
			fileChangeConflict = true
		}
		if input.FileContentEqual.State > ObservationConflicted {
			addCorrelationReason(&reasons, ReasonInvalidResponse)
			fileChangeConflict = true
		} else if input.FileContentEqual.Known() && input.FileContentEqual.Value != equalBlobs {
			addCorrelationReason(&reasons, ReasonIdentityConflict)
			fileChangeConflict = true
		} else if input.FileContentEqual.State == ObservationInvalid || input.FileContentEqual.State == ObservationErrorAffected {
			addCorrelationReason(&reasons, ReasonInvalidResponse)
			fileChangeConflict = true
		} else if input.FileContentEqual.State == ObservationConflicted {
			addCorrelationReason(&reasons, ReasonIdentityConflict)
			fileChangeConflict = true
		}
		anchorBoundToRelationship := anchorIdentityEligible && anchor.OriginalCommit.Known() &&
			relationship.OriginalCommit.Known() && anchor.OriginalCommit.Value == relationship.OriginalCommit.Value
		if anchorBoundToRelationship && !fileChangeConflict {
			fileChanged = KnownObservation(!equalBlobs)
		}
	}

	if comparisonCoverageValid && comparison.matchesAnchor && headIdentityValid && head.identity == EndpointIdentityRegularFile {
		switch comparison.status {
		case ComparisonFileChangeRemoved, ComparisonFileChangeRenamed:
			addCorrelationReason(&reasons, ReasonIdentityConflict)
		case ComparisonFileChangeModified:
			if originalIdentityValid && original.identity == EndpointIdentityRegularFile &&
				original.blob.Known() && head.blob.Known() && original.blob.Value == head.blob.Value {
				addCorrelationReason(&reasons, ReasonIdentityConflict)
			}
		}
	}

	patchVerification = admitCorrelationPatch(
		input, anchorIdentityEligible, anchor, relationship, relationshipEligible,
		originalIdentityValid, original, headIdentityValid, head,
		fileChanged, fileChangeConflict, patchVerification, patchValid, &reasons,
	)
	if headIdentityValid && head.identity == EndpointIdentityPathAbsent {
		return correlateAbsentHead(input, anchor, anchorIdentityEligible, relationship, relationshipEligible,
			original, originalIdentityValid, comparison, comparisonCoverageValid, patchVerification,
			fileChanged, reasons, patchReasons)
	}
	appendCorrelationReasons(&reasons, patchReasons)

	if !originalIdentityValid || original.identity != EndpointIdentityRegularFile {
		if originalIdentityValid && original.identity == EndpointIdentityPathAbsent {
			addCorrelationReason(&reasons, ReasonIdentityConflict)
		}
		return unknownEvidence(fileChanged, patchVerification, reasons)
	}
	if !headIdentityValid || head.identity != EndpointIdentityRegularFile {
		return unknownEvidence(fileChanged, patchVerification, reasons)
	}

	if !anchorEligible || !relationshipEligible || !comparisonCoverageValid || !patchValid || !patchVerification.Verified() ||
		!fileChanged.Known() || hasRangeBlockingReason(reasons) {
		return unknownEvidence(fileChanged, patchVerification, reasons)
	}

	if original.text != EndpointTextSupported || head.text != EndpointTextSupported {
		if original.text == EndpointTextUnsupported || head.text == EndpointTextUnsupported {
			addCorrelationReason(&reasons, ReasonBinaryOrUnsupportedEncoding)
		} else {
			addCorrelationReason(&reasons, ReasonBaselineUnavailable)
		}
		return unknownEvidence(fileChanged, patchVerification, reasons)
	}
	if !original.lineCount.Known() || !head.lineCount.Known() {
		addObservationUnavailableReason(original.lineCount.State, &reasons)
		addObservationUnavailableReason(head.lineCount.State, &reasons)
		return unknownEvidence(fileChanged, patchVerification, reasons)
	}
	if original.lineCount.Value < 0 || head.lineCount.Value < 0 {
		addCorrelationReason(&reasons, ReasonInvalidResponse)
		return unknownEvidence(fileChanged, patchVerification, reasons)
	}
	if int64(anchor.OriginalRange.End) > original.lineCount.Value {
		addCorrelationReason(&reasons, ReasonInvalidAnchorRange)
		return unknownEvidence(fileChanged, patchVerification, reasons)
	}

	// PatchResult constructors own and freeze these slices. Admission above has
	// validated their state and shape, so read them directly instead of making
	// another complete getter copy before building the owned Evidence result.
	removed := input.Patch.facts.removedOldLines
	insertions := input.Patch.facts.pureInsertionLines
	result := evidenceForVerifiedFacts(anchor.OriginalRange, fileChanged.Value, patchVerification, removed, insertions)
	result.reasons = sortedUniqueCorrelationReasons(reasons)
	return result
}

func admitCorrelationPatch(
	input CorrelationInput,
	anchorIdentityEligible bool,
	anchor correlationAnchorFacts,
	relationship eligibleCorrelationRelationship,
	relationshipEligible bool,
	originalIdentityValid bool,
	original immutableFileFacts,
	headIdentityValid bool,
	head immutableFileFacts,
	fileChanged Observation[bool],
	fileChangeConflict bool,
	verification PatchVerification,
	patchValid bool,
	reasons *[]Reason,
) PatchVerification {
	if !patchValid || !verification.Verified() {
		return verification
	}

	if !anchorIdentityEligible {
		switch {
		case !input.Anchor.OriginalCommit.Known():
			addCorrelationReason(reasons, ReasonMissingOriginalCommit)
			return PatchUnavailable
		case input.Anchor.OriginalCommit.State == ObservationConflicted:
			return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
		case input.Anchor.OriginalCommit.State == ObservationInvalid || input.Anchor.OriginalCommit.State == ObservationErrorAffected ||
			input.Anchor.OriginalCommit.State > ObservationConflicted:
			return rejectVerifiedPatch(reasons, ReasonInvalidResponse)
		case !input.Anchor.Path.Known():
			return unavailableVerifiedPatch(reasons, ReasonBaselineUnavailable)
		case input.Anchor.Path.State == ObservationConflicted:
			return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
		case input.Anchor.Path.State == ObservationInvalid || input.Anchor.Path.State == ObservationErrorAffected ||
			input.Anchor.Path.State > ObservationConflicted || !anchor.Path.Valid():
			return rejectVerifiedPatch(reasons, ReasonInvalidResponse)
		case !input.Anchor.IdentityTrusted:
			return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
		case !input.Anchor.ProvenanceConsistent:
			return rejectVerifiedPatch(reasons, ReasonInvalidResponse)
		default:
			return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
		}
	}
	if !relationshipEligible {
		switch relationship.Kind {
		case CommitRelationUnknown:
			return unavailableVerifiedPatch(reasons, ReasonBaselineUnavailable)
		case CommitRelationBehind, CommitRelationDiverged:
			return unavailableVerifiedPatch(reasons, ReasonDivergedHistory)
		case CommitRelationConflicted:
			return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
		default:
			if input.Relationship.OriginalCommit.State == ObservationConflicted ||
				input.Relationship.HeadCommit.State == ObservationConflicted {
				return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
			}
			if input.Relationship.OriginalCommit.State == ObservationInvalid ||
				input.Relationship.OriginalCommit.State == ObservationErrorAffected ||
				input.Relationship.HeadCommit.State == ObservationInvalid ||
				input.Relationship.HeadCommit.State == ObservationErrorAffected ||
				input.Relationship.OriginalCommit.State > ObservationConflicted ||
				input.Relationship.HeadCommit.State > ObservationConflicted {
				return rejectVerifiedPatch(reasons, ReasonInvalidResponse)
			}
			if !relationship.OriginalCommit.Known() || !relationship.HeadCommit.Known() {
				return unavailableVerifiedPatch(reasons, ReasonBaselineUnavailable)
			}
			return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
		}
	}
	if !anchor.OriginalCommit.Known() || !relationship.OriginalCommit.Known() ||
		anchor.OriginalCommit.Value != relationship.OriginalCommit.Value {
		return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
	}
	if relationship.Kind != CommitRelationAncestor && relationship.Kind != CommitRelationIdentical {
		return unavailableVerifiedPatch(reasons, ReasonBaselineUnavailable)
	}

	if failure, reason, failed := correlationPatchEndpointFailure(
		input.OriginalFile, originalIdentityValid, relationship.OriginalCommit.Value, anchor.Path,
	); failed {
		if failure == PatchFailed {
			return rejectVerifiedPatch(reasons, reason)
		}
		return unavailableVerifiedPatch(reasons, reason)
	}
	if failure, reason, failed := correlationPatchEndpointFailure(
		input.HeadFile, headIdentityValid, relationship.HeadCommit.Value, anchor.Path,
	); failed {
		if failure == PatchFailed {
			return rejectVerifiedPatch(reasons, reason)
		}
		return unavailableVerifiedPatch(reasons, reason)
	}
	if fileChangeConflict {
		if input.FileContentEqual.State == ObservationInvalid || input.FileContentEqual.State == ObservationErrorAffected ||
			input.FileContentEqual.State > ObservationConflicted {
			return rejectVerifiedPatch(reasons, ReasonInvalidResponse)
		}
		return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
	}

	equalBlobs := original.blob.Value == head.blob.Value
	switch input.FileContentEqual.State {
	case ObservationConflicted:
		return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
	case ObservationInvalid, ObservationErrorAffected:
		return rejectVerifiedPatch(reasons, ReasonInvalidResponse)
	default:
		if input.FileContentEqual.State > ObservationConflicted {
			return rejectVerifiedPatch(reasons, ReasonInvalidResponse)
		}
		if input.FileContentEqual.Known() && input.FileContentEqual.Value != equalBlobs {
			return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
		}
	}
	if relationship.Kind == CommitRelationIdentical && !equalBlobs {
		return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
	}

	removed := input.Patch.facts.removedOldLines
	insertions := input.Patch.facts.pureInsertionLines
	if !patchFactsConsistentWithBlobIdentities(verification, removed, insertions, original.blob.Value, head.blob.Value) {
		if verification == PatchIdenticalBytesVerified || equalBlobs {
			return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
		}
		return rejectVerifiedPatch(reasons, ReasonPatchMismatch)
	}
	if fileChanged.Known() && !fileChanged.Value && (len(removed) != 0 || len(insertions) != 0) {
		return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
	}
	if relationship.Kind == CommitRelationIdentical &&
		(fileChanged.Known() && fileChanged.Value || len(removed) != 0 || len(insertions) != 0) {
		return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
	}

	if verification == PatchIdenticalBytesVerified {
		if !fileChanged.Known() {
			return unavailableVerifiedPatch(reasons, ReasonBaselineUnavailable)
		}
		if fileChanged.Value {
			return rejectVerifiedPatch(reasons, ReasonIdentityConflict)
		}
		if reason, contradicted := endpointLineCountContradiction(input.OriginalFile, input.HeadFile); contradicted {
			return rejectVerifiedPatch(reasons, reason)
		}
		return verification
	}

	if original.text == EndpointTextUnsupported || head.text == EndpointTextUnsupported {
		return unavailableVerifiedPatch(reasons, ReasonBinaryOrUnsupportedEncoding)
	}
	if original.text != EndpointTextSupported || head.text != EndpointTextSupported {
		return unavailableVerifiedPatch(reasons, ReasonBaselineUnavailable)
	}
	if reason, unavailable := requiredLineCountFailure(input.OriginalFile.LineCount); unavailable {
		if reason == ReasonIdentityConflict || reason == ReasonInvalidResponse {
			return rejectVerifiedPatch(reasons, reason)
		}
		return unavailableVerifiedPatch(reasons, reason)
	}
	if reason, unavailable := requiredLineCountFailure(input.HeadFile.LineCount); unavailable {
		if reason == ReasonIdentityConflict || reason == ReasonInvalidResponse {
			return rejectVerifiedPatch(reasons, reason)
		}
		return unavailableVerifiedPatch(reasons, reason)
	}
	if !patchFactsFitOriginalFile(removed, insertions, input.OriginalFile.LineCount.Value) ||
		!patchFactsAgreeWithLineCounts(removed, insertions,
			input.OriginalFile.LineCount.Value, input.HeadFile.LineCount.Value) {
		return rejectVerifiedPatch(reasons, ReasonPatchMismatch)
	}
	if !fileChanged.Known() {
		return unavailableVerifiedPatch(reasons, ReasonBaselineUnavailable)
	}
	return verification
}

func correlationPatchEndpointFailure(
	file ImmutableFileObservation,
	identityValid bool,
	expectedCommit SHA,
	expectedPath RepoPath,
) (PatchVerification, Reason, bool) {
	switch file.Identity {
	case EndpointIdentityUnsupportedObject:
		return PatchUnavailable, ReasonUnsupportedFileType, true
	case EndpointIdentityUnknown:
		return PatchUnavailable, ReasonBaselineUnavailable, true
	case EndpointIdentityPathAbsent, EndpointIdentityConflicted:
		return PatchFailed, ReasonIdentityConflict, true
	case EndpointIdentityRegularFile:
	default:
		return PatchFailed, ReasonInvalidResponse, true
	}
	if file.Commit.State == ObservationConflicted || file.Path.State == ObservationConflicted ||
		file.Blob.State == ObservationConflicted {
		return PatchFailed, ReasonIdentityConflict, true
	}
	if file.Commit.State == ObservationInvalid || file.Commit.State == ObservationErrorAffected ||
		file.Path.State == ObservationInvalid || file.Path.State == ObservationErrorAffected ||
		file.Blob.State == ObservationInvalid || file.Blob.State == ObservationErrorAffected ||
		file.Commit.State > ObservationConflicted || file.Path.State > ObservationConflicted ||
		file.Blob.State > ObservationConflicted {
		return PatchFailed, ReasonInvalidResponse, true
	}
	if !file.Commit.Known() || !file.Path.Known() || !file.Blob.Known() {
		return PatchUnavailable, ReasonBaselineUnavailable, true
	}
	if !file.Commit.Value.Valid() || !file.Path.Value.Valid() || !file.Blob.Value.Valid() {
		return PatchFailed, ReasonInvalidResponse, true
	}
	if file.Commit.Value != expectedCommit || file.Path.Value != expectedPath {
		return PatchFailed, ReasonIdentityConflict, true
	}
	if !identityValid {
		return PatchFailed, ReasonIdentityConflict, true
	}
	return PatchUnknown, ReasonNone, false
}

func endpointLineCountContradiction(original, head ImmutableFileObservation) (Reason, bool) {
	for _, lineCount := range []Observation[int64]{original.LineCount, head.LineCount} {
		if lineCount.State == ObservationConflicted {
			return ReasonIdentityConflict, true
		}
		if lineCount.State == ObservationInvalid || lineCount.State == ObservationErrorAffected ||
			lineCount.State > ObservationConflicted || lineCount.Known() && lineCount.Value < 0 {
			return ReasonInvalidResponse, true
		}
	}
	if original.Text == EndpointTextSupported && head.Text == EndpointTextSupported &&
		original.LineCount.Known() && head.LineCount.Known() &&
		original.LineCount.Value != head.LineCount.Value {
		return ReasonIdentityConflict, true
	}
	return ReasonNone, false
}

func requiredLineCountFailure(lineCount Observation[int64]) (Reason, bool) {
	if lineCount.State == ObservationConflicted {
		return ReasonIdentityConflict, true
	}
	if lineCount.State == ObservationInvalid || lineCount.State == ObservationErrorAffected ||
		lineCount.State > ObservationConflicted || lineCount.Known() && lineCount.Value < 0 {
		return ReasonInvalidResponse, true
	}
	if !lineCount.Known() {
		return ReasonBaselineUnavailable, true
	}
	return ReasonNone, false
}

func patchFactsAgreeWithLineCounts(removed []LineRange, insertions []int, originalCount, headCount int64) bool {
	if originalCount < 0 || headCount < 0 {
		return false
	}
	removedCount := int64(0)
	for _, interval := range removed {
		length := int64(interval.End) - int64(interval.Start) + 1
		if length <= 0 || length > originalCount-removedCount {
			return false
		}
		removedCount += length
	}
	remaining := originalCount - removedCount
	if headCount < remaining {
		return false
	}
	availableAdditions := headCount - remaining
	return availableAdditions >= int64(len(insertions))
}

func rejectVerifiedPatch(reasons *[]Reason, reason Reason) PatchVerification {
	addCorrelationReason(reasons, reason)
	return PatchFailed
}

func unavailableVerifiedPatch(reasons *[]Reason, reason Reason) PatchVerification {
	addCorrelationReason(reasons, reason)
	return PatchUnavailable
}

type correlationAnchorFacts struct {
	OriginalCommit Observation[SHA]
	Path           RepoPath
	OriginalRange  LineRange
}

type immutableFileFacts struct {
	identity  EndpointIdentityState
	blob      Observation[SHA]
	text      EndpointTextState
	lineCount Observation[int64]
}

type comparisonFileFacts struct {
	matchesAnchor bool
	status        ComparisonFileChange
	destination   Observation[RepoPath]
}

func correlationInputReasons(input CorrelationInput) []Reason {
	var reasons []Reason
	for _, reason := range input.Limitations {
		addCorrelationReason(&reasons, reason)
	}
	for _, reason := range input.Anchor.Limitations {
		addCorrelationReason(&reasons, reason)
	}
	return reasons
}

func inspectCorrelationAnchor(reconciled ReconciledAnchor, reasons *[]Reason) (correlationAnchorFacts, bool) {
	anchor := Anchor{}
	if reconciled.OriginalCommit.Known() {
		anchor.OriginalCommit = reconciled.OriginalCommit.Value
	}
	if reconciled.Path.Known() {
		anchor.Path = reconciled.Path.Value
	}
	if reconciled.Side.Known() {
		anchor.Side = reconciled.Side.Value
	}
	if reconciled.StartSide.Known() {
		anchor.StartSide = reconciled.StartSide.Value
	}
	if reconciled.Subject.Known() {
		anchor.Subject = reconciled.Subject.Value
	}
	if reconciled.Range.Known() {
		anchor.OriginalRange = reconciled.Range.Value
	}
	if reconciled.StartSide.State == ObservationUnknown || reconciled.StartSide.State == ObservationMissing ||
		reconciled.StartSide.State == ObservationNull {
		anchor = NormalizeKnownSingleLineRightAnchor(anchor)
	}

	eligibility := EvaluateAnchorEligibility(anchor)
	for _, reason := range eligibility.Reasons {
		addCorrelationReason(reasons, reason)
	}
	for _, state := range []ObservationState{
		reconciled.OriginalCommit.State,
		reconciled.Path.State,
		reconciled.Side.State,
		reconciled.StartSide.State,
		reconciled.Subject.State,
		reconciled.Range.State,
	} {
		if state > ObservationConflicted {
			addCorrelationReason(reasons, ReasonInvalidResponse)
			continue
		}
		switch state {
		case ObservationInvalid, ObservationErrorAffected:
			addCorrelationReason(reasons, ReasonInvalidResponse)
		case ObservationConflicted:
			addCorrelationReason(reasons, ReasonIdentityConflict)
		}
	}
	if !reconciled.IdentityTrusted {
		addCorrelationReason(reasons, ReasonIdentityConflict)
	}
	if !reconciled.ProvenanceConsistent {
		addCorrelationReason(reasons, ReasonInvalidResponse)
	}
	if reconciled.Hunk == HunkContradictsAnchor {
		addCorrelationReason(reasons, ReasonIdentityConflict)
	} else if reconciled.Hunk > HunkContradictsAnchor {
		addCorrelationReason(reasons, ReasonInvalidResponse)
	}
	if reconciled.StructuralEligible == false && eligibility.Eligible {
		addCorrelationReason(reasons, ReasonBaselineUnavailable)
	}

	facts := correlationAnchorFacts{
		OriginalCommit: reconciled.OriginalCommit,
		Path:           anchor.Path,
		OriginalRange:  anchor.OriginalRange,
	}
	eligible := reconciled.StructuralEligible && reconciled.IdentityTrusted && reconciled.ProvenanceConsistent &&
		eligibility.Eligible && !hasReason(*reasons, ReasonIdentityConflict) && !hasReason(*reasons, ReasonInvalidResponse)
	return facts, eligible
}

func correlationAnchorIdentityEligible(reconciled ReconciledAnchor, anchor correlationAnchorFacts) bool {
	return reconciled.IdentityTrusted && reconciled.ProvenanceConsistent &&
		anchor.OriginalCommit.Known() && anchor.OriginalCommit.Value.Valid() && anchor.Path.Valid() &&
		reconciled.OriginalCommit.State <= ObservationConflicted && reconciled.Path.State <= ObservationConflicted &&
		reconciled.OriginalCommit.State != ObservationInvalid && reconciled.OriginalCommit.State != ObservationErrorAffected &&
		reconciled.OriginalCommit.State != ObservationConflicted &&
		reconciled.Path.State != ObservationInvalid && reconciled.Path.State != ObservationErrorAffected &&
		reconciled.Path.State != ObservationConflicted
}

func inspectCommitRelationship(relationship CommitRelationship, reasons *[]Reason) (eligibleCorrelationRelationship, bool) {
	if !relationship.Kind.Valid() {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return eligibleCorrelationRelationship{}, false
	}
	original := relationship.OriginalCommit
	head := relationship.HeadCommit
	if original.State > ObservationConflicted || head.State > ObservationConflicted {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return eligibleCorrelationRelationship{Kind: relationship.Kind, OriginalCommit: original, HeadCommit: head}, false
	}
	if !original.Known() || !head.Known() {
		if original.State == ObservationConflicted || head.State == ObservationConflicted {
			addCorrelationReason(reasons, ReasonIdentityConflict)
		} else if original.State == ObservationInvalid || head.State == ObservationInvalid ||
			original.State == ObservationErrorAffected || head.State == ObservationErrorAffected {
			addCorrelationReason(reasons, ReasonInvalidResponse)
		} else {
			addCorrelationReason(reasons, ReasonBaselineUnavailable)
		}
		return eligibleCorrelationRelationship{Kind: relationship.Kind, OriginalCommit: original, HeadCommit: head}, false
	}
	if !original.Value.Valid() || !head.Value.Valid() {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return eligibleCorrelationRelationship{Kind: relationship.Kind, OriginalCommit: original, HeadCommit: head}, false
	}

	valid := true
	switch relationship.Kind {
	case CommitRelationIdentical:
		if original.Value != head.Value {
			addCorrelationReason(reasons, ReasonIdentityConflict)
			valid = false
		}
	case CommitRelationAncestor:
		if original.Value == head.Value {
			addCorrelationReason(reasons, ReasonIdentityConflict)
			valid = false
		}
	case CommitRelationBehind, CommitRelationDiverged:
		addCorrelationReason(reasons, ReasonDivergedHistory)
		valid = false
	case CommitRelationConflicted:
		addCorrelationReason(reasons, ReasonIdentityConflict)
		valid = false
	case CommitRelationUnknown:
		addCorrelationReason(reasons, ReasonBaselineUnavailable)
		valid = false
	}
	return eligibleCorrelationRelationship{Kind: relationship.Kind, OriginalCommit: original, HeadCommit: head}, valid
}

type eligibleCorrelationRelationship struct {
	Kind           CommitRelation
	OriginalCommit Observation[SHA]
	HeadCommit     Observation[SHA]
}

func inspectImmutableFile(
	file ImmutableFileObservation,
	expectedCommit Observation[SHA],
	expectedPath RepoPath,
	reasons *[]Reason,
) (immutableFileFacts, bool) {
	facts := immutableFileFacts{
		identity:  file.Identity,
		blob:      file.Blob,
		text:      file.Text,
		lineCount: file.LineCount,
	}
	if !file.Identity.Valid() || !file.Text.Valid() || file.Commit.State > ObservationConflicted ||
		file.Path.State > ObservationConflicted || file.Blob.State > ObservationConflicted ||
		file.LineCount.State > ObservationConflicted {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return facts, false
	}
	if file.Identity == EndpointIdentityConflicted {
		addCorrelationReason(reasons, ReasonIdentityConflict)
		return facts, false
	}
	if file.Identity == EndpointIdentityUnsupportedObject {
		addCorrelationReason(reasons, ReasonUnsupportedFileType)
		return facts, false
	}
	if file.Identity != EndpointIdentityRegularFile && file.Identity != EndpointIdentityPathAbsent {
		addCorrelationReason(reasons, ReasonBaselineUnavailable)
		return facts, false
	}
	if !expectedCommit.Known() {
		addObservationUnavailableReason(expectedCommit.State, reasons)
		return facts, false
	}
	if !expectedPath.Valid() {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return facts, false
	}
	if !file.Commit.Known() || !file.Path.Known() {
		addUnavailableIdentityReason(file.Commit.State, file.Path.State, reasons)
		return facts, false
	}
	if !file.Commit.Value.Valid() || !file.Path.Value.Valid() {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return facts, false
	}
	if file.Commit.Value != expectedCommit.Value || file.Path.Value != expectedPath {
		addCorrelationReason(reasons, ReasonIdentityConflict)
		return facts, false
	}
	if file.Identity == EndpointIdentityPathAbsent {
		if file.Blob.Known() || file.LineCount.Known() || file.Text != EndpointTextUnknown {
			addCorrelationReason(reasons, ReasonIdentityConflict)
			return facts, false
		}
		if file.Blob.State == ObservationConflicted || file.LineCount.State == ObservationConflicted {
			addCorrelationReason(reasons, ReasonIdentityConflict)
			return facts, false
		}
		if file.Blob.State == ObservationInvalid || file.Blob.State == ObservationErrorAffected ||
			file.LineCount.State == ObservationInvalid || file.LineCount.State == ObservationErrorAffected {
			addCorrelationReason(reasons, ReasonInvalidResponse)
			return facts, false
		}
		return facts, true
	}
	if !file.Blob.Known() {
		addUnavailableIdentityReason(file.Blob.State, ObservationUnknown, reasons)
		return facts, false
	}
	if !file.Blob.Value.Valid() {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return facts, false
	}
	if file.LineCount.Known() && file.LineCount.Value < 0 {
		addCorrelationReason(reasons, ReasonInvalidResponse)
	}
	if file.LineCount.State == ObservationInvalid || file.LineCount.State == ObservationErrorAffected {
		addCorrelationReason(reasons, ReasonInvalidResponse)
	}
	if file.LineCount.State == ObservationConflicted {
		addCorrelationReason(reasons, ReasonIdentityConflict)
	}
	return facts, true
}

func addUnavailableIdentityReason(first, second ObservationState, reasons *[]Reason) {
	for _, state := range []ObservationState{first, second} {
		switch state {
		case ObservationConflicted:
			addCorrelationReason(reasons, ReasonIdentityConflict)
			return
		case ObservationInvalid, ObservationErrorAffected:
			addCorrelationReason(reasons, ReasonInvalidResponse)
			return
		}
	}
	addCorrelationReason(reasons, ReasonBaselineUnavailable)
}

func inspectComparisonFile(
	comparison FileComparisonObservation,
	coverage ComparisonFileListCoverage,
	anchorPath RepoPath,
	reasons *[]Reason,
) (comparisonFileFacts, bool) {
	if !coverage.Valid() || comparison.Status.State > ObservationConflicted ||
		comparison.OriginalPath.State > ObservationConflicted || comparison.DestinationPath.State > ObservationConflicted {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return comparisonFileFacts{}, false
	}
	if !comparison.OriginalPath.Known() {
		if comparison.OriginalPath.State == ObservationInvalid || comparison.OriginalPath.State == ObservationErrorAffected {
			addCorrelationReason(reasons, ReasonInvalidResponse)
			return comparisonFileFacts{}, false
		}
		if comparison.OriginalPath.State == ObservationConflicted {
			addCorrelationReason(reasons, ReasonIdentityConflict)
			return comparisonFileFacts{}, false
		}
		return comparisonFileFacts{}, true
	}
	if !comparison.OriginalPath.Value.Valid() {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return comparisonFileFacts{}, false
	}
	if comparison.OriginalPath.Value != anchorPath {
		return comparisonFileFacts{}, true
	}
	facts := comparisonFileFacts{matchesAnchor: true, destination: comparison.DestinationPath}
	if !comparison.Status.Known() {
		if comparison.Status.State == ObservationConflicted {
			addCorrelationReason(reasons, ReasonIdentityConflict)
		} else if comparison.Status.State == ObservationInvalid || comparison.Status.State == ObservationErrorAffected {
			addCorrelationReason(reasons, ReasonInvalidResponse)
		} else {
			addCorrelationReason(reasons, ReasonBaselineUnavailable)
		}
		return facts, false
	}
	if !comparison.Status.Value.Valid() || comparison.Status.Value == ComparisonFileChangeUnknown {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return facts, false
	}
	facts.status = comparison.Status.Value
	switch facts.status {
	case ComparisonFileChangeModified, ComparisonFileChangeRemoved:
		if comparison.DestinationPath.Known() {
			addCorrelationReason(reasons, ReasonIdentityConflict)
			return facts, false
		}
		if comparison.DestinationPath.State == ObservationConflicted {
			addCorrelationReason(reasons, ReasonIdentityConflict)
			return facts, false
		}
		if comparison.DestinationPath.State == ObservationInvalid || comparison.DestinationPath.State == ObservationErrorAffected {
			addCorrelationReason(reasons, ReasonInvalidResponse)
			return facts, false
		}
	case ComparisonFileChangeRenamed:
		if !comparison.DestinationPath.Known() {
			if comparison.DestinationPath.State == ObservationConflicted {
				addCorrelationReason(reasons, ReasonIdentityConflict)
			} else if comparison.DestinationPath.State == ObservationInvalid || comparison.DestinationPath.State == ObservationErrorAffected {
				addCorrelationReason(reasons, ReasonInvalidResponse)
			} else {
				addCorrelationReason(reasons, ReasonBaselineUnavailable)
			}
			return facts, false
		}
		if !comparison.DestinationPath.Value.Valid() || comparison.DestinationPath.Value == anchorPath {
			addCorrelationReason(reasons, ReasonIdentityConflict)
			return facts, false
		}
	}
	return facts, true
}

func inspectCorrelationPatch(patch PatchResult, reasons *[]Reason) (PatchVerification, bool) {
	verification := patch.Verification()
	if !verification.Valid() {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return PatchFailed, false
	}
	if verification.Verified() {
		if !patch.HasVerifiedFacts() || patch.reason != ReasonNone {
			addCorrelationReason(reasons, ReasonInvalidResponse)
			return PatchFailed, false
		}
		return verification, true
	}
	if patch.hasFacts || patch.facts.verification != PatchUnknown || len(patch.facts.removedOldLines) != 0 || len(patch.facts.pureInsertionLines) != 0 {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return PatchFailed, false
	}
	if verification == PatchUnknown {
		if patch.reason != ReasonNone {
			addCorrelationReason(reasons, ReasonInvalidResponse)
			return PatchFailed, false
		}
		addCorrelationReason(reasons, ReasonBaselineUnavailable)
		return verification, true
	}
	if !patch.reason.Valid() || patch.reason == ReasonNone {
		addCorrelationReason(reasons, ReasonInvalidResponse)
		return PatchFailed, false
	}
	addCorrelationReason(reasons, patch.reason)
	return verification, true
}

func correlateAbsentHead(
	input CorrelationInput,
	anchor correlationAnchorFacts,
	anchorIdentityEligible bool,
	relationship eligibleCorrelationRelationship,
	relationshipEligible bool,
	original immutableFileFacts,
	originalIdentityValid bool,
	comparison comparisonFileFacts,
	comparisonCoverageValid bool,
	patchVerification PatchVerification,
	fileChanged Observation[bool],
	reasons []Reason,
	patchReasons []Reason,
) Evidence {
	if !originalIdentityValid || original.identity != EndpointIdentityRegularFile {
		addCorrelationReason(&reasons, ReasonIdentityConflict)
		appendCorrelationReasons(&reasons, patchReasons)
		return unknownEvidence(fileChanged, patchVerification, reasons)
	}
	if !comparisonCoverageValid || !comparison.matchesAnchor {
		if comparisonCoverageValid {
			switch input.ComparisonFiles {
			case ComparisonFileListPotentiallyTruncated:
				addCorrelationReason(&reasons, ReasonComparisonTruncated)
			case ComparisonFileListNotTruncated:
				addCorrelationReason(&reasons, ReasonIdentityConflict)
			default:
				addCorrelationReason(&reasons, ReasonBaselineUnavailable)
			}
		}
		appendCorrelationReasons(&reasons, patchReasons)
		return unknownEvidence(UnknownObservation[bool](), patchVerification, reasons)
	}
	if !relationshipEligible || relationship.Kind != CommitRelationAncestor || !anchorIdentityEligible {
		if relationshipEligible && relationship.Kind == CommitRelationIdentical {
			addCorrelationReason(&reasons, ReasonIdentityConflict)
		}
		appendCorrelationReasons(&reasons, patchReasons)
		return unknownEvidence(UnknownObservation[bool](), patchVerification, reasons)
	}
	if input.FileContentEqual.Known() || input.FileContentEqual.State == ObservationConflicted {
		addCorrelationReason(&reasons, ReasonIdentityConflict)
		appendCorrelationReasons(&reasons, patchReasons)
		return unknownEvidence(UnknownObservation[bool](), patchVerification, reasons)
	}
	if input.FileContentEqual.State == ObservationInvalid || input.FileContentEqual.State == ObservationErrorAffected ||
		input.FileContentEqual.State > ObservationConflicted {
		addCorrelationReason(&reasons, ReasonInvalidResponse)
		appendCorrelationReasons(&reasons, patchReasons)
		return unknownEvidence(UnknownObservation[bool](), patchVerification, reasons)
	}

	switch comparison.status {
	case ComparisonFileChangeRemoved:
		fileChanged = KnownObservation(true)
		addCorrelationReason(&reasons, ReasonFileRemoved)
		appendCorrelationReasons(&reasons, patchReasons)
		if input.Anchor.Range.Known() && !input.Anchor.Range.Value.Valid() {
			addCorrelationReason(&reasons, ReasonInvalidAnchorRange)
		}
		if anchor.OriginalRange.Valid() && original.lineCount.Known() &&
			int64(anchor.OriginalRange.End) > original.lineCount.Value {
			addCorrelationReason(&reasons, ReasonInvalidAnchorRange)
		}
		return fileLevelEvidence(EvidenceFileRemoved, fileChanged, patchVerification, reasons)
	case ComparisonFileChangeRenamed:
		destination, destinationValid := inspectImmutableFile(input.DestinationFile,
			relationship.HeadCommit, comparison.destination.Value, &reasons)
		if !destinationValid || destination.identity != EndpointIdentityRegularFile {
			if destinationValid {
				addCorrelationReason(&reasons, ReasonIdentityConflict)
			}
			appendCorrelationReasons(&reasons, patchReasons)
			return unknownEvidence(UnknownObservation[bool](), patchVerification, reasons)
		}
		_ = destination // Validated immutable identity is the complete rename endpoint fact.
		fileChanged = KnownObservation(true)
		addCorrelationReason(&reasons, ReasonUnsupportedRename)
		appendCorrelationReasons(&reasons, patchReasons)
		if input.Anchor.Range.Known() && !input.Anchor.Range.Value.Valid() {
			addCorrelationReason(&reasons, ReasonInvalidAnchorRange)
		}
		if anchor.OriginalRange.Valid() && original.lineCount.Known() &&
			int64(anchor.OriginalRange.End) > original.lineCount.Value {
			addCorrelationReason(&reasons, ReasonInvalidAnchorRange)
		}
		return fileLevelEvidence(EvidenceFileRenamed, fileChanged, patchVerification, reasons)
	case ComparisonFileChangeModified:
		addCorrelationReason(&reasons, ReasonIdentityConflict)
		appendCorrelationReasons(&reasons, patchReasons)
		return unknownEvidence(UnknownObservation[bool](), patchVerification, reasons)
	default:
		addCorrelationReason(&reasons, ReasonBaselineUnavailable)
		appendCorrelationReasons(&reasons, patchReasons)
		return unknownEvidence(UnknownObservation[bool](), patchVerification, reasons)
	}
}

func fileLevelEvidence(classification EvidenceClassification, fileChanged Observation[bool], patch PatchVerification, reasons []Reason) Evidence {
	if patch == PatchUnknown {
		patch = PatchNotApplicable
	}
	if patch == PatchLineReconstructionVerified || patch == PatchIdenticalBytesVerified {
		patch = PatchFailed
		addCorrelationReason(&reasons, ReasonIdentityConflict)
	}
	return Evidence{
		classification: classification,
		fileChanged:    fileChanged,
		patch:          patch,
		rangeCoverage:  CoveragePartial,
		reasons:        sortedUniqueCorrelationReasons(reasons),
	}
}

func patchFactsFitOriginalFile(removed []LineRange, insertions []int, lineCount int64) bool {
	if lineCount < 0 {
		return false
	}
	for _, interval := range removed {
		if !interval.Valid() || int64(interval.Start) > lineCount || int64(interval.End) > lineCount {
			return false
		}
	}
	for _, boundary := range insertions {
		if boundary < 0 || int64(boundary) > lineCount {
			return false
		}
	}
	return true
}

func patchFactsConsistentWithBlobIdentities(
	verification PatchVerification,
	removed []LineRange,
	insertions []int,
	originalBlob, headBlob SHA,
) bool {
	equalBlobs := originalBlob == headBlob
	if verification == PatchIdenticalBytesVerified {
		return equalBlobs && len(removed) == 0 && len(insertions) == 0
	}
	if verification != PatchLineReconstructionVerified {
		return false
	}
	if equalBlobs {
		return len(removed) == 0 && len(insertions) == 0
	}
	return len(removed) != 0 || len(insertions) != 0
}

func evidenceForVerifiedFacts(anchor LineRange, fileChanged bool, verification PatchVerification, removed []LineRange, insertions []int) Evidence {
	changed := make([]LineRange, len(removed))
	copy(changed, removed)
	boundaries := make([]int, len(insertions))
	copy(boundaries, insertions)

	nearestDistance := NullObservation[int64]()
	nearest := make([]LineRange, 0)
	directOverlap := false
	if len(removed) > 0 {
		minimum := int64(-1)
		nearestCount := 0
		for _, interval := range removed {
			distance := oldLineIntervalDistance(anchor, interval)
			if distance == 0 {
				directOverlap = true
			}
			if minimum < 0 || distance < minimum {
				minimum = distance
				nearestCount = 1
			} else if distance == minimum {
				nearestCount++
			}
		}
		nearestDistance = KnownObservation(minimum)
		nearest = make([]LineRange, 0, nearestCount)
		for _, interval := range removed {
			if oldLineIntervalDistance(anchor, interval) == minimum {
				nearest = append(nearest, interval)
			}
		}
	}

	adjacent := false
	for _, boundary := range insertions {
		if boundary >= anchor.Start-1 && boundary <= anchor.End {
			adjacent = true
			break
		}
	}

	classification := EvidenceChangeElsewhere
	if !fileChanged {
		classification = EvidenceFileUnchanged
	} else if directOverlap {
		classification = EvidenceRangeOverlap
	} else if adjacent {
		classification = EvidenceAdjacentInsertion
	}
	return Evidence{
		classification:  classification,
		fileChanged:     KnownObservation(fileChanged),
		directOverlap:   KnownObservation(directOverlap),
		nearestDistance: nearestDistance,
		nearestLines:    KnownObservation(nearest),
		changedRanges:   KnownObservation(changed),
		insertions:      KnownObservation(boundaries),
		adjacentInsert:  KnownObservation(adjacent),
		patch:           verification,
		rangeCoverage:   CoverageComplete,
	}
}

func oldLineIntervalDistance(anchor, interval LineRange) int64 {
	if interval.Start > anchor.End {
		return int64(interval.Start - anchor.End)
	}
	if anchor.Start > interval.End {
		return int64(anchor.Start - interval.End)
	}
	return 0
}

func unknownEvidence(fileChanged Observation[bool], verification PatchVerification, reasons []Reason) Evidence {
	if len(reasons) == 0 {
		addCorrelationReason(&reasons, ReasonBaselineUnavailable)
	}
	coverage := CoverageUnknown
	if fileChanged.Known() {
		coverage = CoveragePartial
	}
	return Evidence{
		classification: EvidenceUnknown,
		fileChanged:    fileChanged,
		patch:          verification,
		rangeCoverage:  coverage,
		reasons:        sortedUniqueCorrelationReasons(reasons),
	}
}

func hasRangeBlockingReason(reasons []Reason) bool {
	return len(reasons) != 0
}

func addObservationUnavailableReason(state ObservationState, reasons *[]Reason) {
	switch state {
	case ObservationConflicted:
		addCorrelationReason(reasons, ReasonIdentityConflict)
	case ObservationInvalid, ObservationErrorAffected:
		addCorrelationReason(reasons, ReasonInvalidResponse)
	default:
		addCorrelationReason(reasons, ReasonBaselineUnavailable)
	}
}

func addCorrelationReason(reasons *[]Reason, reason Reason) {
	if !reason.Valid() {
		reason = ReasonInvalidResponse
	}
	for _, existing := range *reasons {
		if existing == reason {
			return
		}
	}
	*reasons = append(*reasons, reason)
}

func appendCorrelationReasons(reasons *[]Reason, additions []Reason) {
	for _, reason := range additions {
		addCorrelationReason(reasons, reason)
	}
}

func hasReason(reasons []Reason, reason Reason) bool {
	for _, existing := range reasons {
		if existing == reason {
			return true
		}
	}
	return false
}

func sortedUniqueCorrelationReasons(reasons []Reason) []Reason {
	if len(reasons) == 0 {
		return nil
	}
	result := make([]Reason, 0, len(reasons))
	for _, reason := range reasons {
		if !reason.Valid() {
			reason = ReasonInvalidResponse
		}
		if !hasReason(result, reason) {
			result = append(result, reason)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i] < result[j] })
	return result
}
