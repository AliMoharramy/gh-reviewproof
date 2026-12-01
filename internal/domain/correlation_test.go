package domain

import (
	"fmt"
	"strings"
	"testing"
)

func TestCorrelateVerifiedRemovedOverlap(t *testing.T) {
	t.Parallel()

	input := correlationFixture(t)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceRangeOverlap {
		t.Fatalf("classification = %q, want %q", got.Classification(), EvidenceRangeOverlap)
	}
	if observed, known := got.FileChanged().ValueIfKnown(); !known || !observed {
		t.Fatalf("file_changed = (%t,%t), want (true,true)", observed, known)
	}
	if observed, known := got.DirectOverlap().ValueIfKnown(); !known || !observed {
		t.Fatalf("direct_overlap = (%t,%t), want (true,true)", observed, known)
	}
	if observed, known := got.NearestChangedOldLineDistance().ValueIfKnown(); !known || observed != 0 {
		t.Fatalf("nearest distance = (%d,%t), want (0,true)", observed, known)
	}
	if observed := got.NearestChangedOldLines(); !observed.Known() || len(observed.Value) != 1 || observed.Value[0] != (LineRange{Start: 23, End: 27}) {
		t.Fatalf("nearest intervals = (%v,%t), want full interval [23,27]", observed.Value, observed.Known())
	}
	if observed := got.ChangedOldRanges(); !observed.Known() || len(observed.Value) != 1 || observed.Value[0] != (LineRange{Start: 23, End: 27}) {
		t.Fatalf("changed intervals = (%v,%t), want [23,27]", observed.Value, observed.Known())
	}
	if observed := got.InsertionBoundaries(); !observed.Known() || observed.Value == nil || len(observed.Value) != 0 {
		t.Fatalf("insertion boundaries = (%v,%t), want known empty", observed.Value, observed.Known())
	}
	if observed, known := got.AdjacentInsertion().ValueIfKnown(); !known || observed {
		t.Fatalf("adjacent insertion = (%t,%t), want (false,true)", observed, known)
	}
	if got.PatchVerification() != PatchLineReconstructionVerified || got.RangeCoverage() != CoverageComplete {
		t.Fatalf("patch/coverage = (%v,%v), want line reconstruction/complete", got.PatchVerification(), got.RangeCoverage())
	}
	if reasons := got.Reasons(); len(reasons) != 0 {
		t.Fatalf("reasons = %v, want none", reasons)
	}
}

func TestCorrelateClassificationsAndNearestTies(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		removed           []LineRange
		insertions        []int
		wantClass         EvidenceClassification
		wantDistance      int64
		wantDistanceKnown bool
		wantNearest       []LineRange
		replacementAdds   int64
		wantOverlap       bool
		wantAdjacent      bool
	}{
		{
			name:              "changed elsewhere",
			removed:           []LineRange{{Start: 1, End: 3}},
			wantClass:         EvidenceChangeElsewhere,
			wantDistance:      17,
			wantDistanceKnown: true,
			wantNearest:       []LineRange{{Start: 1, End: 3}},
		},
		{
			name:              "all equally near intervals are retained",
			removed:           []LineRange{{Start: 10, End: 11}, {Start: 34, End: 35}},
			wantClass:         EvidenceChangeElsewhere,
			wantDistance:      9,
			wantDistanceKnown: true,
			wantNearest:       []LineRange{{Start: 10, End: 11}, {Start: 34, End: 35}},
		},
		{
			name:              "preceding interval at distance one",
			removed:           []LineRange{{Start: 10, End: 19}},
			wantClass:         EvidenceChangeElsewhere,
			wantDistance:      1,
			wantDistanceKnown: true,
			wantNearest:       []LineRange{{Start: 10, End: 19}},
		},
		{
			name:              "following interval at distance one",
			removed:           []LineRange{{Start: 26, End: 30}},
			wantClass:         EvidenceChangeElsewhere,
			wantDistance:      1,
			wantDistanceKnown: true,
			wantNearest:       []LineRange{{Start: 26, End: 30}},
		},
		{
			name:              "both distance one intervals tie",
			removed:           []LineRange{{Start: 10, End: 19}, {Start: 26, End: 30}},
			wantClass:         EvidenceChangeElsewhere,
			wantDistance:      1,
			wantDistanceKnown: true,
			wantNearest:       []LineRange{{Start: 10, End: 19}, {Start: 26, End: 30}},
		},
		{
			name:              "multiple overlapping intervals all tie at zero",
			removed:           []LineRange{{Start: 19, End: 20}, {Start: 25, End: 30}},
			wantClass:         EvidenceRangeOverlap,
			wantDistance:      0,
			wantDistanceKnown: true,
			wantNearest:       []LineRange{{Start: 19, End: 20}, {Start: 25, End: 30}},
			wantOverlap:       true,
		},
		{
			name:              "entire anchor removed",
			removed:           []LineRange{{Start: 20, End: 25}},
			wantClass:         EvidenceRangeOverlap,
			wantDistance:      0,
			wantDistanceKnown: true,
			wantNearest:       []LineRange{{Start: 20, End: 25}},
			wantOverlap:       true,
		},
		{
			name:              "removed interval contained inside anchor",
			removed:           []LineRange{{Start: 21, End: 24}},
			wantClass:         EvidenceRangeOverlap,
			wantDistance:      0,
			wantDistanceKnown: true,
			wantNearest:       []LineRange{{Start: 21, End: 24}},
			wantOverlap:       true,
		},
		{
			name:              "distant intervals retain every closest full range",
			removed:           []LineRange{{Start: 1, End: 3}, {Start: 40, End: 40}},
			wantClass:         EvidenceChangeElsewhere,
			wantDistance:      15,
			wantDistanceKnown: true,
			wantNearest:       []LineRange{{Start: 40, End: 40}},
		},
		{
			name:         "insertion at anchor end is adjacent",
			insertions:   []int{25},
			wantClass:    EvidenceAdjacentInsertion,
			wantAdjacent: true,
		},
		{
			name:         "insertion immediately before anchor is adjacent",
			insertions:   []int{19},
			wantClass:    EvidenceAdjacentInsertion,
			wantAdjacent: true,
		},
		{
			name:       "insertion outside anchor neighborhood is elsewhere",
			insertions: []int{18},
			wantClass:  EvidenceChangeElsewhere,
		},
		{
			name: "final-newline-only change is represented by a removal and replacement", removed: []LineRange{{Start: 1, End: 1}}, insertions: []int{}, replacementAdds: 1, wantClass: EvidenceChangeElsewhere, wantDistance: 19, wantDistanceKnown: true, wantNearest: []LineRange{{Start: 1, End: 1}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			headCount := input.OriginalFile.LineCount.Value
			for _, interval := range test.removed {
				headCount -= int64(interval.End - interval.Start + 1)
			}
			headCount += int64(len(test.insertions)) + test.replacementAdds
			input.HeadFile.LineCount = KnownObservation(headCount)
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, test.removed, test.insertions)
			got := Correlate(input)
			if got.Classification() != test.wantClass {
				t.Fatalf("classification = %q, want %q", got.Classification(), test.wantClass)
			}
			if observed, known := got.NearestChangedOldLineDistance().ValueIfKnown(); known != test.wantDistanceKnown || known && observed != test.wantDistance {
				t.Fatalf("nearest distance = (%d,%t), want (%d,%t)", observed, known, test.wantDistance, test.wantDistanceKnown)
			}
			if observed := got.NearestChangedOldLines(); !observed.Known() || !equalRanges(observed.Value, test.wantNearest) {
				t.Fatalf("nearest intervals = (%v,%t), want %v", observed.Value, observed.Known(), test.wantNearest)
			}
			if observed, known := got.DirectOverlap().ValueIfKnown(); !known || observed != test.wantOverlap {
				t.Fatalf("direct overlap = (%t,%t), want (%t,true)", observed, known, test.wantOverlap)
			}
			if observed, known := got.AdjacentInsertion().ValueIfKnown(); !known || observed != test.wantAdjacent {
				t.Fatalf("adjacent insertion = (%t,%t), want (%t,true)", observed, known, test.wantAdjacent)
			}
		})
	}
}

func TestCorrelateUnchangedFileRequiresVerifiedEqualBytes(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	originalCommit := input.Relationship.OriginalCommit.Value
	input.Relationship = CommitRelationship{
		Kind:           CommitRelationIdentical,
		OriginalCommit: KnownObservation(originalCommit),
		HeadCommit:     KnownObservation(originalCommit),
	}
	input.HeadFile.Commit = KnownObservation(originalCommit)
	input.HeadFile.Blob = input.OriginalFile.Blob
	input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceFileUnchanged {
		t.Fatalf("classification = %q, want file unchanged", got.Classification())
	}
	if observed, known := got.FileChanged().ValueIfKnown(); !known || observed {
		t.Fatalf("file_changed = (%t,%t), want (false,true)", observed, known)
	}
	if got.RangeCoverage() != CoverageComplete || got.PatchVerification() != PatchIdenticalBytesVerified {
		t.Fatalf("coverage/patch = (%v,%v), want complete/identical-bytes-verified", got.RangeCoverage(), got.PatchVerification())
	}
	if distance := got.NearestChangedOldLineDistance(); distance.Known() {
		t.Fatalf("nearest distance = %d, want unknown for no deletions", distance.Value)
	}
	if intervals := got.NearestChangedOldLines(); !intervals.Known() || intervals.Value == nil || len(intervals.Value) != 0 {
		t.Fatalf("nearest intervals = (%v,%t), want known empty", intervals.Value, intervals.Known())
	}
	if overlap, known := got.DirectOverlap().ValueIfKnown(); !known || overlap {
		t.Fatalf("direct overlap = (%t,%t), want (false,true)", overlap, known)
	}
	if adjacent, known := got.AdjacentInsertion().ValueIfKnown(); !known || adjacent {
		t.Fatalf("adjacent insertion = (%t,%t), want (false,true)", adjacent, known)
	}
	if ranges := got.ChangedOldRanges(); !ranges.Known() || ranges.Value == nil || len(ranges.Value) != 0 {
		t.Fatalf("changed ranges = (%v,%t), want known empty", ranges.Value, ranges.Known())
	}
	if boundaries := got.InsertionBoundaries(); !boundaries.Known() || boundaries.Value == nil || len(boundaries.Value) != 0 {
		t.Fatalf("insertion boundaries = (%v,%t), want known empty", boundaries.Value, boundaries.Known())
	}
	assertSemanticSafety(t, got)
}

func TestCorrelateKeepsFileChangeWhenRangeEvidenceIsUnavailable(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Patch, _ = NewPatchResult(PatchUnavailable, nil, ReasonPatchMissing)

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if observed, known := got.FileChanged().ValueIfKnown(); !known || !observed {
		t.Fatalf("file_changed = (%t,%t), want independently known true", observed, known)
	}
	if got.RangeCoverage() != CoveragePartial {
		t.Fatalf("range coverage = %v, want partial", got.RangeCoverage())
	}
	if !containsCorrelationReason(got.Reasons(), ReasonPatchMissing) {
		t.Fatalf("reasons = %v, want patch_missing", got.Reasons())
	}
}

func TestCorrelateKeepsKnownUnchangedFileWhenPatchIsUnavailable(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.HeadFile.Blob = input.OriginalFile.Blob
	input.Patch, _ = NewPatchResult(PatchUnavailable, nil, ReasonPatchMissing)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown {
		t.Fatalf("classification = %q, want unknown while patch verification is unavailable", got.Classification())
	}
	if observed, known := got.FileChanged().ValueIfKnown(); !known || observed {
		t.Fatalf("file_changed = (%t,%t), want independently known false", observed, known)
	}
	assertUnknownRanges(t, got)
}

func TestCorrelateUnsupportedEncodingKeepsBlobChange(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.OriginalFile.Text = EndpointTextUnsupported
	input.OriginalFile.LineCount = UnknownObservation[int64]()
	input.Patch, _ = NewPatchResult(PatchUnavailable, nil, ReasonBinaryOrUnsupportedEncoding)

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if observed, known := got.FileChanged().ValueIfKnown(); !known || !observed {
		t.Fatalf("file_changed = (%t,%t), want independently known true", observed, known)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonBinaryOrUnsupportedEncoding) {
		t.Fatalf("reasons = %v, want unsupported encoding", got.Reasons())
	}
}

func TestCorrelateRejectsPatchFactsOutsideOriginalFile(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 41, End: 41}}, nil)

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if got.PatchVerification() != PatchFailed {
		t.Fatalf("patch verification = %v, want failed", got.PatchVerification())
	}
	if !containsCorrelationReason(got.Reasons(), ReasonPatchMismatch) {
		t.Fatalf("reasons = %v, want patch mismatch", got.Reasons())
	}
}

func TestCorrelateRejectsEndpointIdentityConflict(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	wrongHeadCommit, err := ParseSHA(strings.Repeat("e", 40))
	if err != nil {
		t.Fatal(err)
	}
	input.HeadFile.Commit = KnownObservation(wrongHeadCommit)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, nil, nil)

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if got.FileChanged().Known() {
		t.Fatalf("file_changed = %v, want unknown after endpoint identity conflict", got.FileChanged().Value)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
		t.Fatalf("reasons = %v, want identity conflict", got.Reasons())
	}
}

func TestCorrelateRejectsFileEqualityContradictingBlobIdentities(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.FileContentEqual = KnownObservation(true)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if got.FileChanged().Known() {
		t.Fatalf("file_changed = %v, want unknown on conflicting equality evidence", got.FileChanged().Value)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
		t.Fatalf("reasons = %v, want identity conflict", got.Reasons())
	}
}

func TestCorrelateDoesNotTreatUnsupportedAnchorAsRangeEligible(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Anchor.StartSide = KnownObservation(SideLeft)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if observed, known := got.FileChanged().ValueIfKnown(); !known || !observed {
		t.Fatalf("file_changed = (%t,%t), want independently known true", observed, known)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonUnsupportedAnchorSide) {
		t.Fatalf("reasons = %v, want unsupported anchor side", got.Reasons())
	}
}

func TestCorrelateConfirmsRemovedFileOnlyWithCompareAndTreeEvidence(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	setHeadPathAbsent(&input)
	input.ComparisonFiles = ComparisonFileListPotentiallyTruncated
	input.ComparisonFile = FileComparisonObservation{
		Status:          KnownObservation(ComparisonFileChangeRemoved),
		OriginalPath:    input.Anchor.Path,
		DestinationPath: NullObservation[RepoPath](),
	}
	input.Patch, _ = NewPatchResult(PatchNotApplicable, nil, ReasonFileRemoved)

	got := Correlate(input)
	if got.Classification() != EvidenceFileRemoved {
		t.Fatalf("classification = %q, want file removed", got.Classification())
	}
	if observed, known := got.FileChanged().ValueIfKnown(); !known || !observed {
		t.Fatalf("file_changed = (%t,%t), want (true,true)", observed, known)
	}
	assertUnknownRanges(t, got)
	if got.RangeCoverage() != CoveragePartial || got.PatchVerification() != PatchNotApplicable {
		t.Fatalf("coverage/patch = (%v,%v), want partial/not-applicable", got.RangeCoverage(), got.PatchVerification())
	}
	if !containsCorrelationReason(got.Reasons(), ReasonFileRemoved) {
		t.Fatalf("reasons = %v, want file_removed", got.Reasons())
	}
}

func TestCorrelateFileLevelEvidenceSurvivesPatchParseFailure(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	setHeadPathAbsent(&input)
	input.ComparisonFile = FileComparisonObservation{
		Status:       KnownObservation(ComparisonFileChangeRemoved),
		OriginalPath: input.Anchor.Path,
	}
	input.Patch, _ = NewPatchResult(PatchFailed, nil, ReasonInvalidResponse)

	got := Correlate(input)
	if got.Classification() != EvidenceFileRemoved {
		t.Fatalf("classification = %q, want file removed from independent compare/tree evidence", got.Classification())
	}
	if got.PatchVerification() != PatchFailed || !containsCorrelationReason(got.Reasons(), ReasonInvalidResponse) {
		t.Fatalf("patch/reasons = (%v,%v), want failed and invalid_response retained", got.PatchVerification(), got.Reasons())
	}
	if observed, known := got.FileChanged().ValueIfKnown(); !known || !observed {
		t.Fatalf("file_changed = (%t,%t), want (true,true)", observed, known)
	}
	assertUnknownRanges(t, got)
}

func TestCorrelateConfirmedRemovalSurvivesUnsupportedLineAnchor(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	setHeadPathAbsent(&input)
	input.Anchor.Side = KnownObservation(SideLeft)
	input.Anchor.StartSide = KnownObservation(SideLeft)
	input.Anchor.StructuralEligible = false
	input.ComparisonFile = FileComparisonObservation{
		Status:       KnownObservation(ComparisonFileChangeRemoved),
		OriginalPath: input.Anchor.Path,
	}
	input.Patch, _ = NewPatchResult(PatchNotApplicable, nil, ReasonFileRemoved)

	got := Correlate(input)
	if got.Classification() != EvidenceFileRemoved {
		t.Fatalf("classification = %q, want path-level file removed despite unsupported line side", got.Classification())
	}
	if changed, known := got.FileChanged().ValueIfKnown(); !known || !changed {
		t.Fatalf("file_changed = (%t,%t), want (true,true)", changed, known)
	}
	assertUnknownRanges(t, got)
	if !containsCorrelationReason(got.Reasons(), ReasonUnsupportedAnchorSide) || !containsCorrelationReason(got.Reasons(), ReasonFileRemoved) {
		t.Fatalf("reasons = %v, want both unsupported anchor and confirmed removal", got.Reasons())
	}
}

func TestCorrelateConfirmsRenameOnlyWithExactDestinationEvidence(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	setHeadPathAbsent(&input)
	destination, err := NewRepoPath("src/renamed.go")
	if err != nil {
		t.Fatal(err)
	}
	input.ComparisonFile = FileComparisonObservation{
		Status:          KnownObservation(ComparisonFileChangeRenamed),
		OriginalPath:    input.Anchor.Path,
		DestinationPath: KnownObservation(destination),
	}
	input.DestinationFile = ImmutableFileObservation{
		Commit:    input.Relationship.HeadCommit,
		Path:      KnownObservation(destination),
		Identity:  EndpointIdentityRegularFile,
		Text:      EndpointTextUnsupported,
		Blob:      input.OriginalFile.Blob,
		LineCount: UnknownObservation[int64](),
	}
	input.Patch, _ = NewPatchResult(PatchNotApplicable, nil, ReasonUnsupportedRename)

	got := Correlate(input)
	if got.Classification() != EvidenceFileRenamed {
		t.Fatalf("classification = %q, want file renamed", got.Classification())
	}
	if observed, known := got.FileChanged().ValueIfKnown(); !known || !observed {
		t.Fatalf("file_changed = (%t,%t), want path change true even when blob identity is preserved", observed, known)
	}
	assertUnknownRanges(t, got)
	if got.RangeCoverage() != CoveragePartial || got.PatchVerification() != PatchNotApplicable {
		t.Fatalf("coverage/patch = (%v,%v), want partial/not-applicable", got.RangeCoverage(), got.PatchVerification())
	}
	if !containsCorrelationReason(got.Reasons(), ReasonUnsupportedRename) {
		t.Fatalf("reasons = %v, want unsupported rename", got.Reasons())
	}
}

func TestCorrelateConfirmedRenameSurvivesUnsupportedLineAnchor(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	setHeadPathAbsent(&input)
	input.Anchor.Side = KnownObservation(SideLeft)
	input.Anchor.StartSide = KnownObservation(SideLeft)
	input.Anchor.StructuralEligible = false
	destination, err := NewRepoPath("src/renamed.go")
	if err != nil {
		t.Fatal(err)
	}
	input.ComparisonFile = FileComparisonObservation{
		Status:          KnownObservation(ComparisonFileChangeRenamed),
		OriginalPath:    input.Anchor.Path,
		DestinationPath: KnownObservation(destination),
	}
	input.DestinationFile = ImmutableFileObservation{
		Commit:    input.Relationship.HeadCommit,
		Path:      KnownObservation(destination),
		Identity:  EndpointIdentityRegularFile,
		Text:      EndpointTextUnsupported,
		Blob:      input.OriginalFile.Blob,
		LineCount: UnknownObservation[int64](),
	}
	input.Patch, _ = NewPatchResult(PatchNotApplicable, nil, ReasonUnsupportedRename)

	got := Correlate(input)
	if got.Classification() != EvidenceFileRenamed {
		t.Fatalf("classification = %q, want path-level file renamed despite unsupported line side", got.Classification())
	}
	if changed, known := got.FileChanged().ValueIfKnown(); !known || !changed {
		t.Fatalf("file_changed = (%t,%t), want (true,true)", changed, known)
	}
	assertUnknownRanges(t, got)
	if got.RangeCoverage() != CoveragePartial || got.PatchVerification() != PatchNotApplicable {
		t.Fatalf("coverage/patch = (%v,%v), want partial/not-applicable", got.RangeCoverage(), got.PatchVerification())
	}
	for _, reason := range []Reason{ReasonUnsupportedAnchorSide, ReasonUnsupportedRename} {
		if !containsCorrelationReason(got.Reasons(), reason) {
			t.Errorf("reasons = %v, want %q", got.Reasons(), reason)
		}
	}
}

func TestCorrelateRejectsRenameWithoutMatchingDestinationTreeFile(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	setHeadPathAbsent(&input)
	destination, err := NewRepoPath("src/renamed.go")
	if err != nil {
		t.Fatal(err)
	}
	input.ComparisonFile = FileComparisonObservation{
		Status:          KnownObservation(ComparisonFileChangeRenamed),
		OriginalPath:    input.Anchor.Path,
		DestinationPath: KnownObservation(destination),
	}
	input.DestinationFile = ImmutableFileObservation{
		Commit:   input.Relationship.HeadCommit,
		Path:     KnownObservation(destination),
		Identity: EndpointIdentityPathAbsent,
		Text:     EndpointTextUnknown,
	}
	input.Patch, _ = NewPatchResult(PatchNotApplicable, nil, ReasonUnsupportedRename)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown {
		t.Fatalf("classification = %q, want unknown", got.Classification())
	}
	if !containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
		t.Fatalf("reasons = %v, want identity conflict", got.Reasons())
	}
}

func TestCorrelateDoesNotConfirmMissingPathFromTruncatedListingAlone(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	setHeadPathAbsent(&input)
	input.ComparisonFiles = ComparisonFileListPotentiallyTruncated

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if got.Classification() != EvidenceUnknown {
		t.Fatalf("classification = %q, want unknown", got.Classification())
	}
	if got.FileChanged().Known() {
		t.Fatalf("file_changed = %v, want unknown until compare metadata confirms a file-level change", got.FileChanged().Value)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonComparisonTruncated) {
		t.Fatalf("reasons = %v, want comparison truncated", got.Reasons())
	}
}

func TestCorrelateTreatsAbsentPathWithoutRowInCompleteListingAsConflict(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	setHeadPathAbsent(&input)
	input.ComparisonFiles = ComparisonFileListNotTruncated

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.FileChanged().Known() {
		t.Fatalf("classification/file_changed = (%q,%v), want unknown/unknown", got.Classification(), got.FileChanged().Value)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
		t.Fatalf("reasons = %v, want identity conflict", got.Reasons())
	}
}

func TestCorrelateRejectsComparisonTreeContradiction(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.ComparisonFile = FileComparisonObservation{
		Status:       KnownObservation(ComparisonFileChangeRemoved),
		OriginalPath: input.Anchor.Path,
	}
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, nil, nil)

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if !containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
		t.Fatalf("reasons = %v, want identity conflict", got.Reasons())
	}
}

func TestCorrelateIgnoresComparisonRowForDifferentPath(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	otherPath, err := NewRepoPath("src/other.go")
	if err != nil {
		t.Fatal(err)
	}
	input.ComparisonFile = FileComparisonObservation{
		Status:       KnownObservation(ComparisonFileChangeRemoved),
		OriginalPath: KnownObservation(otherPath),
	}
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceRangeOverlap {
		t.Fatalf("classification = %q, want overlap from selected immutable file evidence", got.Classification())
	}
	if containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
		t.Fatalf("reasons = %v, unrelated path row should not conflict", got.Reasons())
	}
}

func TestCorrelateIgnoresGlobalTruncationWhenSelectedFileEvidenceIsComplete(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.ComparisonFiles = ComparisonFileListPotentiallyTruncated
	input.ComparisonFile = FileComparisonObservation{
		Status:       KnownObservation(ComparisonFileChangeModified),
		OriginalPath: input.Anchor.Path,
	}
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceRangeOverlap || got.RangeCoverage() != CoverageComplete {
		t.Fatalf("classification/coverage = (%q,%v), want overlap/complete", got.Classification(), got.RangeCoverage())
	}
	if containsCorrelationReason(got.Reasons(), ReasonComparisonTruncated) {
		t.Fatalf("reasons = %v, global list truncation must not limit complete selected evidence", got.Reasons())
	}
}

func TestCorrelateInsertionAtBoundaryZeroCanBeAdjacent(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Anchor.Range = KnownObservation(LineRange{Start: 1, End: 2})
	input.HeadFile.LineCount = KnownObservation[int64](41)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, nil, []int{0})

	got := Correlate(input)
	if got.Classification() != EvidenceAdjacentInsertion {
		t.Fatalf("classification = %q, want adjacent insertion", got.Classification())
	}
	if observed, known := got.AdjacentInsertion().ValueIfKnown(); !known || !observed {
		t.Fatalf("adjacent insertion = (%t,%t), want (true,true)", observed, known)
	}
}

func TestCorrelateHandlesCoordinatesNearMaximumInt(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	maximum := int(^uint(0) >> 1)
	input.Anchor.Range = KnownObservation(LineRange{Start: maximum - 10, End: maximum - 5})
	input.OriginalFile.LineCount = KnownObservation[int64](int64(maximum))
	input.HeadFile.LineCount = KnownObservation[int64](int64(maximum))
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 1, End: 1}}, nil)

	got := Correlate(input)
	wantDistance := int64(maximum - 11)
	if observed, known := got.NearestChangedOldLineDistance().ValueIfKnown(); !known || observed != wantDistance {
		t.Fatalf("nearest distance = (%d,%t), want (%d,true)", observed, known, wantDistance)
	}
	if got.Classification() != EvidenceChangeElsewhere {
		t.Fatalf("classification = %q, want change elsewhere", got.Classification())
	}
}

func TestCorrelateRejectsAnchorOutsideOriginalFile(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Anchor.Range = KnownObservation(LineRange{Start: 40, End: 41})
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if observed, known := got.FileChanged().ValueIfKnown(); !known || !observed {
		t.Fatalf("file_changed = (%t,%t), want independently known true", observed, known)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonInvalidAnchorRange) {
		t.Fatalf("reasons = %v, want invalid anchor range", got.Reasons())
	}
}

func TestCorrelateCopiesSliceObservations(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, []int{19})
	got := Correlate(input)

	changed := got.ChangedOldRanges()
	changed.Value[0].Start = 1
	insertions := got.InsertionBoundaries()
	insertions.Value[0] = 2
	nearest := got.NearestChangedOldLines()
	nearest.Value[0].End = 1

	if value := got.ChangedOldRanges().Value[0]; value != (LineRange{Start: 23, End: 27}) {
		t.Fatalf("mutating returned changed ranges modified evidence: %v", value)
	}
	if value := got.InsertionBoundaries().Value[0]; value != 19 {
		t.Fatalf("mutating returned boundaries modified evidence: %d", value)
	}
	if value := got.NearestChangedOldLines().Value[0]; value != (LineRange{Start: 23, End: 27}) {
		t.Fatalf("mutating returned nearest intervals modified evidence: %v", value)
	}
}

func TestCorrelationInputStringRedactsEvidence(t *testing.T) {
	input := correlationFixture(t)
	formatted := fmt.Sprintf("%v %+v %#v", input, input, input)
	for _, secret := range []string{
		input.Anchor.Path.Value.String(),
		input.Relationship.OriginalCommit.Value.String(),
		input.Relationship.HeadCommit.Value.String(),
	} {
		if strings.Contains(formatted, secret) {
			t.Fatalf("formatted input leaked %q: %s", secret, formatted)
		}
	}
}

func FuzzCorrelateDistanceMatchesBruteForce(f *testing.F) {
	f.Add(uint16(20), uint16(25), uint16(26), uint16(27))
	f.Add(uint16(1), uint16(1), uint16(1), uint16(1))
	f.Add(uint16(240), uint16(250), uint16(2), uint16(9))
	f.Fuzz(func(t *testing.T, rawAnchorStart, rawAnchorEnd, rawChangedStart, rawChangedEnd uint16) {
		anchorStart := int(rawAnchorStart%400) + 1
		anchorEnd := anchorStart + int(rawAnchorEnd%12)
		changedStart := int(rawChangedStart%400) + 1
		changedEnd := changedStart + int(rawChangedEnd%12)
		input := correlationFixture(t)
		input.Anchor.Range = KnownObservation(LineRange{Start: anchorStart, End: anchorEnd})
		input.OriginalFile.LineCount = KnownObservation[int64](1000)
		input.HeadFile.LineCount = KnownObservation[int64](1000)
		input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: changedStart, End: changedEnd}}, nil)

		got := Correlate(input)
		if got.RangeCoverage() != CoverageComplete {
			t.Fatalf("range coverage = %v, reasons %v", got.RangeCoverage(), got.Reasons())
		}
		wantDistance, wantOverlap := bruteForceLineDistance(anchorStart, anchorEnd, changedStart, changedEnd)
		if observed, known := got.NearestChangedOldLineDistance().ValueIfKnown(); !known || observed != wantDistance {
			t.Fatalf("nearest distance = (%d,%t), want (%d,true)", observed, known, wantDistance)
		}
		if observed, known := got.DirectOverlap().ValueIfKnown(); !known || observed != wantOverlap {
			t.Fatalf("direct overlap = (%t,%t), want (%t,true)", observed, known, wantOverlap)
		}
	})
}

func correlationFixture(t testing.TB) CorrelationInput {
	t.Helper()

	originalCommit, err := ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	headCommit, err := ParseSHA(strings.Repeat("b", 40))
	if err != nil {
		t.Fatal(err)
	}
	oldBlob, err := ParseSHA(strings.Repeat("c", 40))
	if err != nil {
		t.Fatal(err)
	}
	headBlob, err := ParseSHA(strings.Repeat("d", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := NewRepoPath("src/feature.go")
	if err != nil {
		t.Fatal(err)
	}
	anchorRange, err := NewLineRange(20, 25)
	if err != nil {
		t.Fatal(err)
	}

	return CorrelationInput{
		Anchor: ReconciledAnchor{
			OriginalCommit:       KnownObservation(originalCommit),
			CommentCommit:        KnownObservation(originalCommit),
			Path:                 KnownObservation(path),
			Side:                 KnownObservation(SideRight),
			StartSide:            KnownObservation(SideRight),
			Subject:              KnownObservation(SubjectLine),
			Range:                KnownObservation(anchorRange),
			StructuralEligible:   true,
			ProvenanceConsistent: true,
			IdentityTrusted:      true,
		},
		Relationship: CommitRelationship{
			Kind:           CommitRelationAncestor,
			OriginalCommit: KnownObservation(originalCommit),
			HeadCommit:     KnownObservation(headCommit),
		},
		OriginalFile: ImmutableFileObservation{
			Commit:    KnownObservation(originalCommit),
			Path:      KnownObservation(path),
			Identity:  EndpointIdentityRegularFile,
			Text:      EndpointTextSupported,
			Blob:      KnownObservation(oldBlob),
			LineCount: KnownObservation[int64](40),
		},
		HeadFile: ImmutableFileObservation{
			Commit:    KnownObservation(headCommit),
			Path:      KnownObservation(path),
			Identity:  EndpointIdentityRegularFile,
			Text:      EndpointTextSupported,
			Blob:      KnownObservation(headBlob),
			LineCount: KnownObservation[int64](40),
		},
		ComparisonFiles: ComparisonFileListNotTruncated,
	}
}

func mustCorrelationPatch(t testing.TB, verification PatchVerification, removed []LineRange, insertions []int) PatchResult {
	t.Helper()

	facts, err := NewVerifiedPatch(verification, removed, insertions)
	if err != nil {
		t.Fatal(err)
	}
	result, err := NewPatchResult(verification, &facts, ReasonNone)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func setHeadPathAbsent(input *CorrelationInput) {
	input.HeadFile = ImmutableFileObservation{
		Commit:   input.Relationship.HeadCommit,
		Path:     input.Anchor.Path,
		Identity: EndpointIdentityPathAbsent,
		Text:     EndpointTextUnknown,
	}
}

func assertUnknownRanges(t testing.TB, evidence Evidence) {
	t.Helper()
	assertSemanticSafety(t, evidence)
	if evidence.DirectOverlap().Known() || evidence.NearestChangedOldLineDistance().Known() ||
		evidence.NearestChangedOldLines().Known() || evidence.ChangedOldRanges().Known() ||
		evidence.InsertionBoundaries().Known() || evidence.AdjacentInsertion().Known() {
		t.Fatalf("expected all range observations unknown: direct=%v nearest=%v changed=%v insertions=%v adjacent=%v",
			evidence.DirectOverlap(), evidence.NearestChangedOldLines(), evidence.ChangedOldRanges(), evidence.InsertionBoundaries(), evidence.AdjacentInsertion())
	}
}

func containsCorrelationReason(reasons []Reason, target Reason) bool {
	for _, reason := range reasons {
		if reason == target {
			return true
		}
	}
	return false
}

func equalRanges(left, right []LineRange) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func bruteForceLineDistance(anchorStart, anchorEnd, changedStart, changedEnd int) (int64, bool) {
	minimum := int64(-1)
	overlap := false
	for changed := changedStart; changed <= changedEnd; changed++ {
		var distance int64
		switch {
		case changed < anchorStart:
			distance = int64(anchorStart - changed)
		case changed > anchorEnd:
			distance = int64(changed - anchorEnd)
		default:
			overlap = true
			distance = 0
		}
		if minimum < 0 || distance < minimum {
			minimum = distance
		}
	}
	return minimum, overlap
}
