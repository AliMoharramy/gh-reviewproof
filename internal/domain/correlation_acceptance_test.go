package domain

import (
	"reflect"
	"testing"
)

func TestCorrelateAnchorEligibilityMatrix(t *testing.T) {
	tests := []struct {
		name            string
		mutate          func(*CorrelationInput)
		wantReason      Reason
		wantFileChanged bool
		fileChangeKnown bool
	}{
		{name: "left anchor", mutate: func(input *CorrelationInput) { input.Anchor.Side = KnownObservation(SideLeft) }, wantReason: ReasonUnsupportedAnchorSide, wantFileChanged: true, fileChangeKnown: true},
		{name: "mixed anchor sides", mutate: func(input *CorrelationInput) { input.Anchor.StartSide = KnownObservation(SideLeft) }, wantReason: ReasonUnsupportedAnchorSide, wantFileChanged: true, fileChangeKnown: true},
		{name: "file subject", mutate: func(input *CorrelationInput) { input.Anchor.Subject = KnownObservation(SubjectFile) }, wantReason: ReasonUnsupportedSubject, wantFileChanged: true, fileChangeKnown: true},
		{name: "missing original commit", mutate: func(input *CorrelationInput) { input.Anchor.OriginalCommit = MissingObservation[SHA]() }, wantReason: ReasonMissingOriginalCommit, fileChangeKnown: false},
		{name: "invalid repository path", mutate: func(input *CorrelationInput) { input.Anchor.Path = InvalidObservation[RepoPath]() }, wantReason: ReasonInvalidResponse},
		{name: "reversed range", mutate: func(input *CorrelationInput) { input.Anchor.Range = KnownObservation(LineRange{Start: 25, End: 20}) }, wantReason: ReasonInvalidAnchorRange, wantFileChanged: true, fileChangeKnown: true},
		{name: "zero coordinates", mutate: func(input *CorrelationInput) { input.Anchor.Range = KnownObservation(LineRange{Start: 0, End: 0}) }, wantReason: ReasonInvalidAnchorRange, wantFileChanged: true, fileChangeKnown: true},
		{name: "untrusted reconciled identity", mutate: func(input *CorrelationInput) { input.Anchor.IdentityTrusted = false }, wantReason: ReasonIdentityConflict},
		{name: "contradictory hunk", mutate: func(input *CorrelationInput) { input.Anchor.Hunk = HunkContradictsAnchor }, wantReason: ReasonIdentityConflict, wantFileChanged: true, fileChangeKnown: true},
		{name: "ineligible reconciled anchor", mutate: func(input *CorrelationInput) { input.Anchor.StructuralEligible = false }, wantReason: ReasonBaselineUnavailable, wantFileChanged: true, fileChangeKnown: true},
		{name: "empty original file", mutate: func(input *CorrelationInput) {
			input.OriginalFile.LineCount = KnownObservation[int64](0)
			input.HeadFile.LineCount = KnownObservation[int64](0)
			input.HeadFile.Blob = input.OriginalFile.Blob
			input.FileContentEqual = KnownObservation(true)
		}, wantReason: ReasonInvalidAnchorRange, fileChangeKnown: true},
		{name: "out of bounds original range", mutate: func(input *CorrelationInput) { input.Anchor.Range = KnownObservation(LineRange{Start: 40, End: 41}) }, wantReason: ReasonInvalidAnchorRange, wantFileChanged: true, fileChangeKnown: true},
		{name: "invalid hunk enum", mutate: func(input *CorrelationInput) { input.Anchor.Hunk = HunkConsistency(255) }, wantReason: ReasonInvalidResponse, wantFileChanged: true, fileChangeKnown: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			test.mutate(&input)
			if test.name == "empty original file" {
				input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)
			} else {
				input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)
			}
			got := Correlate(input)
			if got.Classification() != EvidenceUnknown {
				t.Fatalf("classification = %q, want unknown", got.Classification())
			}
			assertUnknownRanges(t, got)
			if !containsCorrelationReason(got.Reasons(), test.wantReason) {
				t.Fatalf("reasons = %v, want %q", got.Reasons(), test.wantReason)
			}
			if known := got.FileChanged().Known(); known != test.fileChangeKnown {
				t.Fatalf("file_changed known = %t, want %t", known, test.fileChangeKnown)
			}
			if test.fileChangeKnown && got.FileChanged().Value != test.wantFileChanged {
				t.Fatalf("file_changed = %t, want %t", got.FileChanged().Value, test.wantFileChanged)
			}
		})
	}
}

func TestCorrelateNormalizesOnlyMissingSingleLineRightStartSide(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Anchor.Range = KnownObservation(LineRange{Start: 20, End: 20})
	input.Anchor.StartSide = MissingObservation[Side]()
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 20, End: 20}}, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceRangeOverlap {
		t.Fatalf("classification = %q, want overlap after accepted single-line normalization", got.Classification())
	}
	assertSemanticSafety(t, got)
}

func TestCorrelateInvalidAnchorDoesNotBecomeUnchangedWhenCommitsAreIdentical(t *testing.T) {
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
	input.Anchor.Range = KnownObservation(LineRange{Start: 0, End: 1})
	input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown {
		t.Fatalf("classification = %q, want unknown for invalid anchor", got.Classification())
	}
	assertUnknownRanges(t, got)
	if changed, known := got.FileChanged().ValueIfKnown(); !known || changed {
		t.Fatalf("file_changed = (%t,%t), want independently known false", changed, known)
	}
}

func TestCorrelateSameCommitCannotAssertChangedSamePathFile(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	commit := input.Relationship.OriginalCommit.Value
	input.Relationship = CommitRelationship{Kind: CommitRelationIdentical, OriginalCommit: KnownObservation(commit), HeadCommit: KnownObservation(commit)}
	input.HeadFile.Commit = KnownObservation(commit)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.FileChanged().Known() {
		t.Fatalf("classification/file_changed = (%q,%v), want unknown/unknown", got.Classification(), got.FileChanged().Value)
	}
	assertUnknownRanges(t, got)
	if !containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
		t.Fatalf("reasons = %v, want identity conflict", got.Reasons())
	}
}

func TestCorrelatePatchVerificationMatrixFailsClosed(t *testing.T) {
	tests := []struct {
		name             string
		patch            func(*testing.T) PatchResult
		wantVerification PatchVerification
		wantReason       Reason
	}{
		{name: "zero unknown", patch: func(*testing.T) PatchResult { return PatchResult{} }, wantVerification: PatchUnknown, wantReason: ReasonBaselineUnavailable},
		{name: "failed patch", patch: func(*testing.T) PatchResult {
			result, _ := NewPatchResult(PatchFailed, nil, ReasonPatchMismatch)
			return result
		}, wantVerification: PatchFailed, wantReason: ReasonPatchMismatch},
		{name: "unavailable patch", patch: func(*testing.T) PatchResult {
			result, _ := NewPatchResult(PatchUnavailable, nil, ReasonPatchMissing)
			return result
		}, wantVerification: PatchUnavailable, wantReason: ReasonPatchMissing},
		{name: "not applicable patch", patch: func(*testing.T) PatchResult {
			result, _ := NewPatchResult(PatchNotApplicable, nil, ReasonUnsupportedRename)
			return result
		}, wantVerification: PatchNotApplicable, wantReason: ReasonUnsupportedRename},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			input.Patch = test.patch(t)
			got := Correlate(input)
			if got.Classification() != EvidenceUnknown || got.PatchVerification() != test.wantVerification {
				t.Fatalf("classification/patch = (%q,%v), want (unknown,%v)", got.Classification(), got.PatchVerification(), test.wantVerification)
			}
			assertUnknownRanges(t, got)
			if changed, known := got.FileChanged().ValueIfKnown(); !known || !changed {
				t.Fatalf("file_changed = (%t,%t), want independently known true", changed, known)
			}
			if !containsCorrelationReason(got.Reasons(), test.wantReason) {
				t.Fatalf("reasons = %v, want %q", got.Reasons(), test.wantReason)
			}
		})
	}
}

func TestCorrelateRejectsPatchStateWithHiddenFacts(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)
	input.Patch.verification = PatchUnavailable

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.PatchVerification() != PatchFailed {
		t.Fatalf("classification/patch = (%q,%v), want unknown/failed", got.Classification(), got.PatchVerification())
	}
	assertUnknownRanges(t, got)
	if changed, known := got.FileChanged().ValueIfKnown(); !known || !changed {
		t.Fatalf("file_changed = (%t,%t), want independently known true", changed, known)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonInvalidResponse) {
		t.Fatalf("reasons = %v, want invalid response", got.Reasons())
	}
}

func TestCorrelateRejectsIdenticalBytesWithDifferentBlobIDs(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.PatchVerification() != PatchFailed {
		t.Fatalf("classification/patch = (%q,%v), want unknown/failed", got.Classification(), got.PatchVerification())
	}
	assertUnknownRanges(t, got)
	if changed, known := got.FileChanged().ValueIfKnown(); !known || !changed {
		t.Fatalf("file_changed = (%t,%t), want independently known true", changed, known)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
		t.Fatalf("reasons = %v, want identity conflict", got.Reasons())
	}
}

func TestCorrelateRejectsNonemptyLineFactsWithIdenticalBlobs(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.HeadFile.Blob = input.OriginalFile.Blob
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.PatchVerification() != PatchFailed {
		t.Fatalf("classification/patch = (%q,%v), want unknown/failed", got.Classification(), got.PatchVerification())
	}
	assertUnknownRanges(t, got)
	if changed, known := got.FileChanged().ValueIfKnown(); !known || changed {
		t.Fatalf("file_changed = (%t,%t), want independently known false", changed, known)
	}
	if !containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
		t.Fatalf("reasons = %v, want identity conflict", got.Reasons())
	}
}

func TestCorrelateRelationshipMatrix(t *testing.T) {
	tests := []struct {
		name       string
		kind       CommitRelation
		headCommit func(CorrelationInput) Observation[SHA]
		wantReason Reason
	}{
		{name: "unknown", kind: CommitRelationUnknown, wantReason: ReasonBaselineUnavailable},
		{name: "behind", kind: CommitRelationBehind, wantReason: ReasonDivergedHistory},
		{name: "diverged", kind: CommitRelationDiverged, wantReason: ReasonDivergedHistory},
		{name: "conflicted", kind: CommitRelationConflicted, wantReason: ReasonIdentityConflict},
		{name: "invalid enum", kind: CommitRelation(255), wantReason: ReasonInvalidResponse},
		{name: "ancestor with identical SHAs", kind: CommitRelationAncestor, headCommit: func(input CorrelationInput) Observation[SHA] { return input.Relationship.OriginalCommit }, wantReason: ReasonIdentityConflict},
		{name: "identical with different SHAs", kind: CommitRelationIdentical, wantReason: ReasonIdentityConflict},
		{name: "invalid original SHA", kind: CommitRelationAncestor, wantReason: ReasonInvalidResponse, headCommit: func(input CorrelationInput) Observation[SHA] { return input.Relationship.HeadCommit }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			input.Relationship.Kind = test.kind
			if test.headCommit != nil {
				input.Relationship.HeadCommit = test.headCommit(input)
				input.HeadFile.Commit = input.Relationship.HeadCommit
			}
			if test.name == "invalid original SHA" {
				input.Relationship.OriginalCommit = KnownObservation(SHA{})
				input.OriginalFile.Commit = input.Relationship.OriginalCommit
			}
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)
			got := Correlate(input)
			if got.Classification() != EvidenceUnknown {
				t.Fatalf("classification = %q, want unknown", got.Classification())
			}
			assertUnknownRanges(t, got)
			if !containsCorrelationReason(got.Reasons(), test.wantReason) {
				t.Fatalf("reasons = %v, want %q", got.Reasons(), test.wantReason)
			}
		})
	}
}

func TestCorrelateImmutableFileEligibilityMatrix(t *testing.T) {
	tests := []struct {
		name            string
		mutate          func(*CorrelationInput)
		wantReason      Reason
		fileChanged     bool
		fileChangeKnown bool
	}{
		{name: "missing head identity", mutate: func(input *CorrelationInput) { input.HeadFile.Identity = EndpointIdentityUnknown }, wantReason: ReasonBaselineUnavailable},
		{name: "unsupported object", mutate: func(input *CorrelationInput) { input.HeadFile.Identity = EndpointIdentityUnsupportedObject }, wantReason: ReasonUnsupportedFileType},
		{name: "missing old blob", mutate: func(input *CorrelationInput) { input.OriginalFile.Blob = MissingObservation[SHA]() }, wantReason: ReasonBaselineUnavailable},
		{name: "invalid head blob", mutate: func(input *CorrelationInput) { input.HeadFile.Blob = KnownObservation(SHA{}) }, wantReason: ReasonInvalidResponse},
		{name: "unknown line count", mutate: func(input *CorrelationInput) { input.HeadFile.LineCount = UnknownObservation[int64]() }, wantReason: ReasonBaselineUnavailable, fileChanged: true, fileChangeKnown: true},
		{name: "unsupported text encoding", mutate: func(input *CorrelationInput) { input.HeadFile.Text = EndpointTextUnsupported }, wantReason: ReasonBinaryOrUnsupportedEncoding, fileChanged: true, fileChangeKnown: true},
		{name: "negative line count", mutate: func(input *CorrelationInput) { input.OriginalFile.LineCount = KnownObservation[int64](-1) }, wantReason: ReasonInvalidResponse, fileChanged: true, fileChangeKnown: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			test.mutate(&input)
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)
			got := Correlate(input)
			if got.Classification() != EvidenceUnknown {
				t.Fatalf("classification = %q, want unknown", got.Classification())
			}
			assertUnknownRanges(t, got)
			if !containsCorrelationReason(got.Reasons(), test.wantReason) {
				t.Fatalf("reasons = %v, want %q", got.Reasons(), test.wantReason)
			}
			if got.FileChanged().Known() != test.fileChangeKnown {
				t.Fatalf("file_changed known = %t, want %t", got.FileChanged().Known(), test.fileChangeKnown)
			}
			if test.fileChangeKnown && got.FileChanged().Value != test.fileChanged {
				t.Fatalf("file_changed = %t, want %t", got.FileChanged().Value, test.fileChanged)
			}
		})
	}
}

func TestCorrelateInsertionBoundaryMatrix(t *testing.T) {
	tests := []struct {
		name         string
		anchor       LineRange
		boundaries   []int
		wantAdjacent bool
	}{
		{name: "lower neighbor", anchor: LineRange{Start: 20, End: 25}, boundaries: []int{19}, wantAdjacent: true},
		{name: "anchor start", anchor: LineRange{Start: 20, End: 25}, boundaries: []int{20}, wantAdjacent: true},
		{name: "anchor end", anchor: LineRange{Start: 20, End: 25}, boundaries: []int{25}, wantAdjacent: true},
		{name: "before neighborhood", anchor: LineRange{Start: 20, End: 25}, boundaries: []int{18}},
		{name: "after neighborhood", anchor: LineRange{Start: 20, End: 25}, boundaries: []int{26}},
		{name: "final original boundary", anchor: LineRange{Start: 20, End: 25}, boundaries: []int{40}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			input.Anchor.Range = KnownObservation(test.anchor)
			input.HeadFile.LineCount = KnownObservation[int64](input.OriginalFile.LineCount.Value + int64(len(test.boundaries)))
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, nil, test.boundaries)
			got := Correlate(input)
			if observed, known := got.AdjacentInsertion().ValueIfKnown(); !known || observed != test.wantAdjacent {
				t.Fatalf("adjacent insertion = (%t,%t), want (%t,true)", observed, known, test.wantAdjacent)
			}
			if test.wantAdjacent && got.Classification() != EvidenceAdjacentInsertion {
				t.Fatalf("classification = %q, want adjacent insertion", got.Classification())
			}
			if !test.wantAdjacent && got.Classification() != EvidenceChangeElsewhere {
				t.Fatalf("classification = %q, want change elsewhere", got.Classification())
			}
		})
	}
}

func TestCorrelateOverlapPrecedesAdjacentInsertion(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, []int{19})

	got := Correlate(input)
	if got.Classification() != EvidenceRangeOverlap {
		t.Fatalf("classification = %q, want overlap before adjacent insertion", got.Classification())
	}
	if overlap, known := got.DirectOverlap().ValueIfKnown(); !known || !overlap {
		t.Fatalf("direct overlap = (%t,%t), want true", overlap, known)
	}
	if adjacent, known := got.AdjacentInsertion().ValueIfKnown(); !known || !adjacent {
		t.Fatalf("adjacent insertion = (%t,%t), want true", adjacent, known)
	}
	assertSemanticSafety(t, got)
}

func TestCorrelateRejectsInsertionBoundaryOutsideOriginalFile(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, nil, []int{41})

	got := Correlate(input)
	assertUnknownRanges(t, got)
	if got.PatchVerification() != PatchFailed || !containsCorrelationReason(got.Reasons(), ReasonPatchMismatch) {
		t.Fatalf("patch/reasons = (%v,%v), want failed/patch mismatch", got.PatchVerification(), got.Reasons())
	}
	if changed, known := got.FileChanged().ValueIfKnown(); !known || !changed {
		t.Fatalf("file_changed = (%t,%t), want independently known true", changed, known)
	}
}

func TestCorrelateZeroValuesAreSafeAndUnknown(t *testing.T) {
	t.Parallel()
	got := Correlate(CorrelationInput{})
	if got.Classification() != EvidenceUnknown || got.PatchVerification() != PatchUnknown || got.RangeCoverage() != CoverageUnknown {
		t.Fatalf("zero-input result has unsafe defaults: class=%v patch=%v coverage=%v", got.Classification(), got.PatchVerification(), got.RangeCoverage())
	}
	assertUnknownRanges(t, got)
	if got.FileChanged().Known() || len(got.Reasons()) == 0 {
		t.Fatalf("zero-input file/reasons = (%v,%v), want unknown file and applicable reasons", got.FileChanged(), got.Reasons())
	}

	var zero Evidence
	if zero.Classification() != EvidenceUnknown || zero.PatchVerification() != PatchUnknown || zero.RangeCoverage() != CoverageUnknown {
		t.Fatalf("zero Evidence has unsafe defaults: class=%v patch=%v coverage=%v", zero.Classification(), zero.PatchVerification(), zero.RangeCoverage())
	}
	assertUnknownRanges(t, zero)
	assertSemanticSafety(t, zero)
}

func TestCorrelateReasonsAreUniqueSortedAndRepeatable(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.Limitations = []Reason{ReasonPatchMissing, ReasonBaselineUnavailable, ReasonPatchMissing}
	input.Patch, _ = NewPatchResult(PatchUnavailable, nil, ReasonPatchMissing)
	first := Correlate(input)
	second := Correlate(input)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("repeat results differ: first=%#v second=%#v", first, second)
	}
	want := []Reason{ReasonBaselineUnavailable, ReasonPatchMissing}
	if !reflect.DeepEqual(first.Reasons(), want) {
		t.Fatalf("reasons = %v, want sorted unique %v", first.Reasons(), want)
	}
	reasons := first.Reasons()
	reasons[0] = ReasonInvalidResponse
	if !reflect.DeepEqual(first.Reasons(), want) {
		t.Fatalf("mutating returned reasons changed Evidence: %v", first.Reasons())
	}
	assertUnknownRanges(t, first)
}

func TestSemanticContractAcrossAllClassifications(t *testing.T) {
	tests := []struct {
		name string
		want EvidenceClassification
		make func(*testing.T) CorrelationInput
	}{
		{name: "unknown", want: EvidenceUnknown, make: func(t *testing.T) CorrelationInput { return CorrelationInput{} }},
		{name: "overlap", want: EvidenceRangeOverlap, make: func(t *testing.T) CorrelationInput {
			input := correlationFixture(t)
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)
			return input
		}},
		{name: "adjacent insertion", want: EvidenceAdjacentInsertion, make: func(t *testing.T) CorrelationInput {
			input := correlationFixture(t)
			input.HeadFile.LineCount = KnownObservation[int64](41)
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, nil, []int{25})
			return input
		}},
		{name: "change elsewhere", want: EvidenceChangeElsewhere, make: func(t *testing.T) CorrelationInput {
			input := correlationFixture(t)
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 1, End: 3}}, nil)
			return input
		}},
		{name: "unchanged", want: EvidenceFileUnchanged, make: func(t *testing.T) CorrelationInput {
			input := correlationFixture(t)
			commit := input.Relationship.OriginalCommit.Value
			input.Relationship = CommitRelationship{Kind: CommitRelationIdentical, OriginalCommit: KnownObservation(commit), HeadCommit: KnownObservation(commit)}
			input.HeadFile.Commit = KnownObservation(commit)
			input.HeadFile.Blob = input.OriginalFile.Blob
			input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)
			return input
		}},
		{name: "removed", want: EvidenceFileRemoved, make: func(t *testing.T) CorrelationInput {
			input := correlationFixture(t)
			setHeadPathAbsent(&input)
			input.ComparisonFile = FileComparisonObservation{Status: KnownObservation(ComparisonFileChangeRemoved), OriginalPath: input.Anchor.Path}
			input.Patch, _ = NewPatchResult(PatchNotApplicable, nil, ReasonFileRemoved)
			return input
		}},
		{name: "renamed", want: EvidenceFileRenamed, make: func(t *testing.T) CorrelationInput {
			input := correlationFixture(t)
			setHeadPathAbsent(&input)
			destination, err := NewRepoPath("src/renamed.go")
			if err != nil {
				t.Fatal(err)
			}
			input.ComparisonFile = FileComparisonObservation{Status: KnownObservation(ComparisonFileChangeRenamed), OriginalPath: input.Anchor.Path, DestinationPath: KnownObservation(destination)}
			input.DestinationFile = ImmutableFileObservation{Commit: input.Relationship.HeadCommit, Path: KnownObservation(destination), Identity: EndpointIdentityRegularFile, Text: EndpointTextUnsupported, Blob: input.OriginalFile.Blob}
			input.Patch, _ = NewPatchResult(PatchNotApplicable, nil, ReasonUnsupportedRename)
			return input
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := test.make(t)
			got := Correlate(input)
			if got.Classification() != test.want {
				t.Fatalf("classification = %q, want %q", got.Classification(), test.want)
			}
			assertSemanticSafety(t, got)
		})
	}
}

func assertSemanticSafety(t testing.TB, evidence Evidence) {
	t.Helper()
	if evidence.SemanticVerification() != "unknown" || !evidence.RequiresHumanReview() {
		t.Fatalf("semantic/human contract = (%q,%t), want (unknown,true)", evidence.SemanticVerification(), evidence.RequiresHumanReview())
	}
}

func TestCorrelateNotFoundIdentityDoesNotConfirmRemoval(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	input.HeadFile.Identity = EndpointIdentityUnknown // A lookup miss is not complete-tree absence.
	input.ComparisonFile = FileComparisonObservation{
		Status:       KnownObservation(ComparisonFileChangeRemoved),
		OriginalPath: input.Anchor.Path,
	}
	input.Patch, _ = NewPatchResult(PatchUnavailable, nil, ReasonPatchMissing)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.FileChanged().Known() {
		t.Fatalf("classification/file_changed = (%q,%v), want unknown/unknown", got.Classification(), got.FileChanged().Value)
	}
	assertUnknownRanges(t, got)
	if containsCorrelationReason(got.Reasons(), ReasonFileRemoved) {
		t.Fatalf("reasons = %v, a lookup miss must not be reported as confirmed removal", got.Reasons())
	}
}

func TestCorrelateRenameMetadataAloneIsInsufficient(t *testing.T) {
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
	input.Patch, _ = NewPatchResult(PatchNotApplicable, nil, ReasonUnsupportedRename)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.FileChanged().Known() {
		t.Fatalf("classification/file_changed = (%q,%v), want unknown/unknown without destination tree proof", got.Classification(), got.FileChanged().Value)
	}
	assertUnknownRanges(t, got)
	if !containsCorrelationReason(got.Reasons(), ReasonBaselineUnavailable) {
		t.Fatalf("reasons = %v, want baseline unavailable", got.Reasons())
	}
}

func TestCorrelateRemovalRequiresVerifiedAncestorRelationship(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	setHeadPathAbsent(&input)
	input.Relationship.Kind = CommitRelationDiverged
	input.ComparisonFile = FileComparisonObservation{
		Status:       KnownObservation(ComparisonFileChangeRemoved),
		OriginalPath: input.Anchor.Path,
	}
	input.Patch, _ = NewPatchResult(PatchNotApplicable, nil, ReasonFileRemoved)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.FileChanged().Known() {
		t.Fatalf("classification/file_changed = (%q,%v), want unknown/unknown for diverged history", got.Classification(), got.FileChanged().Value)
	}
	assertUnknownRanges(t, got)
	if !containsCorrelationReason(got.Reasons(), ReasonDivergedHistory) {
		t.Fatalf("reasons = %v, want diverged history", got.Reasons())
	}
}

func TestCorrelateFileChangeRequiresTrustedAnchorIdentity(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*CorrelationInput)
		wantKnown bool
		wantValue bool
	}{
		{name: "missing original commit", mutate: func(input *CorrelationInput) { input.Anchor.OriginalCommit = MissingObservation[SHA]() }},
		{name: "conflicted original commit", mutate: func(input *CorrelationInput) { input.Anchor.OriginalCommit = ConflictedObservation[SHA]() }},
		{name: "anchor original conflicts with relationship", mutate: func(input *CorrelationInput) { input.Anchor.OriginalCommit = input.Relationship.HeadCommit }},
		{name: "missing path", mutate: func(input *CorrelationInput) { input.Anchor.Path = MissingObservation[RepoPath]() }},
		{name: "conflicted path", mutate: func(input *CorrelationInput) { input.Anchor.Path = ConflictedObservation[RepoPath]() }},
		{name: "untrusted root identity", mutate: func(input *CorrelationInput) { input.Anchor.IdentityTrusted = false }},
		{name: "invalid anchor provenance", mutate: func(input *CorrelationInput) { input.Anchor.ProvenanceConsistent = false }},
		{name: "unsupported left side", mutate: func(input *CorrelationInput) { input.Anchor.Side = KnownObservation(SideLeft) }, wantKnown: true, wantValue: true},
		{name: "file subject", mutate: func(input *CorrelationInput) { input.Anchor.Subject = KnownObservation(SubjectFile) }, wantKnown: true, wantValue: true},
		{name: "invalid range", mutate: func(input *CorrelationInput) { input.Anchor.Range = KnownObservation(LineRange{Start: 0, End: 1}) }, wantKnown: true, wantValue: true},
		{name: "out-of-file range", mutate: func(input *CorrelationInput) { input.Anchor.Range = KnownObservation(LineRange{Start: 40, End: 41}) }, wantKnown: true, wantValue: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			test.mutate(&input)
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)

			got := Correlate(input)
			if got.FileChanged().Known() != test.wantKnown {
				t.Fatalf("file_changed known = %t, want %t (classification %q, reasons %v)", got.FileChanged().Known(), test.wantKnown, got.Classification(), got.Reasons())
			}
			if test.wantKnown && got.FileChanged().Value != test.wantValue {
				t.Fatalf("file_changed = %t, want %t", got.FileChanged().Value, test.wantValue)
			}
			if got.Classification() != EvidenceUnknown {
				t.Fatalf("classification = %q, want unknown for unsupported line evidence", got.Classification())
			}
			assertUnknownRanges(t, got)
		})
	}
}

func TestCorrelateIdenticalBytesDoNotAssertFileChangeWithoutAnchorIdentity(t *testing.T) {
	t.Parallel()
	input := correlationFixture(t)
	commit := input.Relationship.OriginalCommit.Value
	input.Relationship = CommitRelationship{Kind: CommitRelationIdentical, OriginalCommit: KnownObservation(commit), HeadCommit: KnownObservation(commit)}
	input.HeadFile.Commit = KnownObservation(commit)
	input.HeadFile.Blob = input.OriginalFile.Blob
	input.Anchor.OriginalCommit = MissingObservation[SHA]()
	input.Anchor.StructuralEligible = false
	input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.FileChanged().Known() {
		t.Fatalf("classification/file_changed = (%q,%v), want unknown/unknown without anchor identity", got.Classification(), got.FileChanged().Value)
	}
	if got.PatchVerification().Verified() {
		t.Fatalf("patch verification = %v, want nonverified without anchor identity", got.PatchVerification())
	}
	assertUnknownRanges(t, got)
}

func TestCorrelateVerifiedPatchAdmissionMatrix(t *testing.T) {
	outOfFilePatch := mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 41, End: 41}}, nil)
	tests := []struct {
		name             string
		mutate           func(*CorrelationInput)
		wantVerification PatchVerification
		wantReason       Reason
		wantFileKnown    bool
		wantFileChanged  bool
	}{
		{name: "unknown relationship", mutate: func(input *CorrelationInput) { input.Relationship.Kind = CommitRelationUnknown }, wantVerification: PatchUnavailable, wantReason: ReasonBaselineUnavailable},
		{name: "behind relationship", mutate: func(input *CorrelationInput) { input.Relationship.Kind = CommitRelationBehind }, wantVerification: PatchUnavailable, wantReason: ReasonDivergedHistory},
		{name: "diverged relationship", mutate: func(input *CorrelationInput) { input.Relationship.Kind = CommitRelationDiverged }, wantVerification: PatchUnavailable, wantReason: ReasonDivergedHistory},
		{name: "conflicted relationship", mutate: func(input *CorrelationInput) { input.Relationship.Kind = CommitRelationConflicted }, wantVerification: PatchFailed, wantReason: ReasonIdentityConflict},
		{name: "missing anchor original commit", mutate: func(input *CorrelationInput) { input.Anchor.OriginalCommit = MissingObservation[SHA]() }, wantVerification: PatchUnavailable, wantReason: ReasonMissingOriginalCommit},
		{name: "missing original endpoint identity", mutate: func(input *CorrelationInput) { input.OriginalFile.Identity = EndpointIdentityUnknown }, wantVerification: PatchUnavailable, wantReason: ReasonBaselineUnavailable},
		{name: "missing head endpoint identity", mutate: func(input *CorrelationInput) { input.HeadFile.Identity = EndpointIdentityUnknown }, wantVerification: PatchUnavailable, wantReason: ReasonBaselineUnavailable},
		{name: "unsupported endpoint object", mutate: func(input *CorrelationInput) { input.HeadFile.Identity = EndpointIdentityUnsupportedObject }, wantVerification: PatchUnavailable, wantReason: ReasonUnsupportedFileType},
		{name: "unsupported text encoding", mutate: func(input *CorrelationInput) {
			input.HeadFile.Text = EndpointTextUnsupported
			input.HeadFile.LineCount = UnknownObservation[int64]()
		}, wantVerification: PatchUnavailable, wantReason: ReasonBinaryOrUnsupportedEncoding, wantFileKnown: true, wantFileChanged: true},
		{name: "missing original line count", mutate: func(input *CorrelationInput) { input.OriginalFile.LineCount = MissingObservation[int64]() }, wantVerification: PatchUnavailable, wantReason: ReasonBaselineUnavailable, wantFileKnown: true, wantFileChanged: true},
		{name: "missing head line count", mutate: func(input *CorrelationInput) { input.HeadFile.LineCount = MissingObservation[int64]() }, wantVerification: PatchUnavailable, wantReason: ReasonBaselineUnavailable, wantFileKnown: true, wantFileChanged: true},
		{name: "different blobs conflict with equal bytes", mutate: func(input *CorrelationInput) { input.FileContentEqual = KnownObservation(true) }, wantVerification: PatchFailed, wantReason: ReasonIdentityConflict},
		{name: "unsupported anchor side keeps independently valid patch", mutate: func(input *CorrelationInput) { input.Anchor.Side = KnownObservation(SideLeft) }, wantVerification: PatchLineReconstructionVerified, wantReason: ReasonUnsupportedAnchorSide, wantFileKnown: true, wantFileChanged: true},
		{name: "invalid range keeps independently valid patch", mutate: func(input *CorrelationInput) { input.Anchor.Range = KnownObservation(LineRange{Start: 0, End: 1}) }, wantVerification: PatchLineReconstructionVerified, wantReason: ReasonInvalidAnchorRange, wantFileKnown: true, wantFileChanged: true},
		{name: "out-of-file patch facts fail despite unsupported anchor", mutate: func(input *CorrelationInput) {
			input.Anchor.Side = KnownObservation(SideLeft)
			input.Patch = outOfFilePatch
		}, wantVerification: PatchFailed, wantReason: ReasonPatchMismatch, wantFileKnown: true, wantFileChanged: true},
		{name: "wrong immutable head commit", mutate: func(input *CorrelationInput) { input.HeadFile.Commit = input.Relationship.OriginalCommit }, wantVerification: PatchFailed, wantReason: ReasonIdentityConflict},
		{name: "identical-byte state conflicts with endpoint blobs", mutate: func(input *CorrelationInput) {
			input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)
		}, wantVerification: PatchFailed, wantReason: ReasonIdentityConflict, wantFileKnown: true, wantFileChanged: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)
			test.mutate(&input)

			got := Correlate(input)
			if got.Classification() != EvidenceUnknown {
				t.Fatalf("classification = %q, want unknown", got.Classification())
			}
			if got.PatchVerification() != test.wantVerification {
				t.Fatalf("patch verification = %v, want %v", got.PatchVerification(), test.wantVerification)
			}
			if got.FileChanged().Known() != test.wantFileKnown {
				t.Fatalf("file_changed known = %t, want %t", got.FileChanged().Known(), test.wantFileKnown)
			}
			if test.wantFileKnown && got.FileChanged().Value != test.wantFileChanged {
				t.Fatalf("file_changed = %t, want %t", got.FileChanged().Value, test.wantFileChanged)
			}
			if !containsCorrelationReason(got.Reasons(), test.wantReason) {
				t.Fatalf("reasons = %v, want %q", got.Reasons(), test.wantReason)
			}
			assertUnknownRanges(t, got)
		})
	}
}

func TestCorrelateIdenticalBytesRequiresEligibleTextAndLineCounts(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(*CorrelationInput)
		wantState  PatchVerification
		wantReason Reason
	}{
		{
			name: "unsupported old text",
			mutate: func(input *CorrelationInput) {
				input.OriginalFile.Text = EndpointTextUnsupported
				input.OriginalFile.LineCount = UnknownObservation[int64]()
			},
			wantState: PatchUnavailable, wantReason: ReasonBinaryOrUnsupportedEncoding,
		},
		{
			name: "unsupported head text",
			mutate: func(input *CorrelationInput) {
				input.HeadFile.Text = EndpointTextUnsupported
				input.HeadFile.LineCount = UnknownObservation[int64]()
			},
			wantState: PatchUnavailable, wantReason: ReasonBinaryOrUnsupportedEncoding,
		},
		{
			name: "both endpoints have unsupported text",
			mutate: func(input *CorrelationInput) {
				input.OriginalFile.Text = EndpointTextUnsupported
				input.OriginalFile.LineCount = UnknownObservation[int64]()
				input.HeadFile.Text = EndpointTextUnsupported
				input.HeadFile.LineCount = UnknownObservation[int64]()
			},
			wantState: PatchUnavailable, wantReason: ReasonBinaryOrUnsupportedEncoding,
		},
		{
			name: "old text eligibility is unknown",
			mutate: func(input *CorrelationInput) {
				input.OriginalFile.Text = EndpointTextUnknown
				input.OriginalFile.LineCount = UnknownObservation[int64]()
			},
			wantState: PatchUnavailable, wantReason: ReasonBaselineUnavailable,
		},
		{
			name: "head text eligibility is unknown",
			mutate: func(input *CorrelationInput) {
				input.HeadFile.Text = EndpointTextUnknown
				input.HeadFile.LineCount = UnknownObservation[int64]()
			},
			wantState: PatchUnavailable, wantReason: ReasonBaselineUnavailable,
		},
		{
			name: "old line count is missing",
			mutate: func(input *CorrelationInput) {
				input.OriginalFile.LineCount = MissingObservation[int64]()
			},
			wantState: PatchUnavailable, wantReason: ReasonBaselineUnavailable,
		},
		{
			name: "head line count is missing",
			mutate: func(input *CorrelationInput) {
				input.HeadFile.LineCount = MissingObservation[int64]()
			},
			wantState: PatchUnavailable, wantReason: ReasonBaselineUnavailable,
		},
		{
			name: "head line count is conflicted",
			mutate: func(input *CorrelationInput) {
				input.HeadFile.LineCount = ConflictedObservation[int64]()
			},
			wantState: PatchFailed, wantReason: ReasonIdentityConflict,
		},
		{
			name: "supported endpoint line counts differ",
			mutate: func(input *CorrelationInput) {
				input.HeadFile.LineCount = KnownObservation[int64](41)
			},
			wantState: PatchFailed, wantReason: ReasonIdentityConflict,
		},
		{
			name: "old line count is negative",
			mutate: func(input *CorrelationInput) {
				input.OriginalFile.LineCount = KnownObservation[int64](-1)
			},
			wantState: PatchFailed, wantReason: ReasonInvalidResponse,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			input.HeadFile.Blob = input.OriginalFile.Blob
			input.FileContentEqual = KnownObservation(true)
			input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)
			test.mutate(&input)

			got := Correlate(input)
			if got.Classification() != EvidenceUnknown {
				t.Fatalf("classification = %q, want unknown", got.Classification())
			}
			if got.PatchVerification() != test.wantState {
				t.Fatalf("patch verification = %v, want %v", got.PatchVerification(), test.wantState)
			}
			if changed, known := got.FileChanged().ValueIfKnown(); !known || changed {
				t.Fatalf("file_changed = (%t,%t), want (false,true) from equal blob identities", changed, known)
			}
			if got.RangeCoverage() != CoveragePartial {
				t.Fatalf("range coverage = %v, want partial", got.RangeCoverage())
			}
			if !containsCorrelationReason(got.Reasons(), test.wantReason) {
				t.Fatalf("reasons = %v, want %q", got.Reasons(), test.wantReason)
			}
			assertUnknownRanges(t, got)
		})
	}
}

func TestCorrelateLineReconstructionRejectsEqualBlobs(t *testing.T) {
	tests := []struct {
		name          string
		headLineCount int64
	}{
		{name: "different line counts", headLineCount: 41},
		{name: "equal line counts", headLineCount: 40},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			input.HeadFile.Blob = input.OriginalFile.Blob
			input.HeadFile.LineCount = KnownObservation(test.headLineCount)
			input.FileContentEqual = KnownObservation(true)
			input.Patch = mustCorrelationPatch(t, PatchLineReconstructionVerified, nil, nil)

			got := Correlate(input)
			if got.Classification() != EvidenceUnknown || got.PatchVerification() != PatchFailed {
				t.Fatalf("classification/patch = (%q,%v), want unknown/failed", got.Classification(), got.PatchVerification())
			}
			if changed, known := got.FileChanged().ValueIfKnown(); !known || changed {
				t.Fatalf("file_changed = (%t,%t), want (false,true) from equal blob identities", changed, known)
			}
			if got.RangeCoverage() != CoveragePartial {
				t.Fatalf("range coverage = %v, want partial", got.RangeCoverage())
			}
			if !containsCorrelationReason(got.Reasons(), ReasonIdentityConflict) {
				t.Fatalf("reasons = %v, want %q", got.Reasons(), ReasonIdentityConflict)
			}
			assertUnknownRanges(t, got)
		})
	}
}

func TestCorrelateIdenticalBytesSurviveUnsupportedAnchor(t *testing.T) {
	input := correlationFixture(t)
	input.HeadFile.Blob = input.OriginalFile.Blob
	input.FileContentEqual = KnownObservation(true)
	input.Anchor.Side = KnownObservation(SideLeft)
	input.Patch = mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil)

	got := Correlate(input)
	if got.Classification() != EvidenceUnknown || got.PatchVerification() != PatchIdenticalBytesVerified {
		t.Fatalf("classification/patch = (%q,%v), want unknown/identical-bytes-verified", got.Classification(), got.PatchVerification())
	}
	if changed, known := got.FileChanged().ValueIfKnown(); !known || changed {
		t.Fatalf("file_changed = (%t,%t), want (false,true)", changed, known)
	}
	if got.RangeCoverage() != CoveragePartial {
		t.Fatalf("range coverage = %v, want partial", got.RangeCoverage())
	}
	if !containsCorrelationReason(got.Reasons(), ReasonUnsupportedAnchorSide) {
		t.Fatalf("reasons = %v, want %q", got.Reasons(), ReasonUnsupportedAnchorSide)
	}
	assertUnknownRanges(t, got)
}

func TestCorrelatePatchFactsMustAgreeWithEndpointLineCounts(t *testing.T) {
	maximumInt := int(^uint(0) >> 1)
	maximumLineCount := int64(maximumInt)
	emptyPatch := mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{}, []int{})
	singleRemovalPatch := mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 1, End: 1}}, nil)
	twoInsertionPatch := mustCorrelationPatch(t, PatchLineReconstructionVerified, nil, []int{19, 30})
	deletionOnlyPatch := mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 1, End: 3}}, nil)
	replacementPatch := mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 25}}, nil)
	largePatch := mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 1, End: 1}}, []int{maximumInt})
	tests := []struct {
		name             string
		patch            PatchResult
		mutate           func(*CorrelationInput)
		wantClass        EvidenceClassification
		wantVerification PatchVerification
		wantReason       Reason
		wantFileKnown    bool
		wantFileChanged  bool
	}{
		{
			name:      "changed bytes need at least one represented change fact",
			patch:     emptyPatch,
			mutate:    func(input *CorrelationInput) {},
			wantClass: EvidenceUnknown, wantVerification: PatchFailed, wantReason: ReasonPatchMismatch, wantFileKnown: true, wantFileChanged: true,
		},
		{
			name:  "equal blobs conflict with negative equality observation",
			patch: emptyPatch,
			mutate: func(input *CorrelationInput) {
				input.HeadFile.Blob = input.OriginalFile.Blob
				input.FileContentEqual = KnownObservation(false)
			},
			wantClass: EvidenceUnknown, wantVerification: PatchFailed, wantReason: ReasonIdentityConflict,
		},
		{
			name:  "identical bytes with different supported line counts",
			patch: mustCorrelationPatch(t, PatchIdenticalBytesVerified, nil, nil),
			mutate: func(input *CorrelationInput) {
				input.HeadFile.Blob = input.OriginalFile.Blob
				input.HeadFile.LineCount = KnownObservation[int64](39)
			},
			wantClass: EvidenceUnknown, wantVerification: PatchFailed, wantReason: ReasonIdentityConflict, wantFileKnown: true,
		},
		{
			name:      "head line count is too small for removals",
			patch:     singleRemovalPatch,
			mutate:    func(input *CorrelationInput) { input.HeadFile.LineCount = KnownObservation[int64](38) },
			wantClass: EvidenceUnknown, wantVerification: PatchFailed, wantReason: ReasonPatchMismatch, wantFileKnown: true, wantFileChanged: true,
		},
		{
			name:      "boundary count is a minimum addition count",
			patch:     twoInsertionPatch,
			mutate:    func(input *CorrelationInput) { input.HeadFile.LineCount = KnownObservation[int64](43) },
			wantClass: EvidenceAdjacentInsertion, wantVerification: PatchLineReconstructionVerified, wantFileKnown: true, wantFileChanged: true,
		},
		{
			name:      "negative line-count delta matches deletion-only facts",
			patch:     deletionOnlyPatch,
			mutate:    func(input *CorrelationInput) { input.HeadFile.LineCount = KnownObservation[int64](37) },
			wantClass: EvidenceChangeElsewhere, wantVerification: PatchLineReconstructionVerified, wantFileKnown: true, wantFileChanged: true,
		},
		{
			name:      "zero line-count delta matches replacement facts",
			patch:     replacementPatch,
			mutate:    func(input *CorrelationInput) {},
			wantClass: EvidenceRangeOverlap, wantVerification: PatchLineReconstructionVerified, wantFileKnown: true, wantFileChanged: true,
		},
		{
			name:  "large coordinates and line counts do not overflow",
			patch: largePatch,
			mutate: func(input *CorrelationInput) {
				input.Anchor.Range = KnownObservation(LineRange{Start: maximumInt - 10, End: maximumInt - 5})
				input.OriginalFile.LineCount = KnownObservation(maximumLineCount)
				input.HeadFile.LineCount = KnownObservation(maximumLineCount)
			},
			wantClass: EvidenceChangeElsewhere, wantVerification: PatchLineReconstructionVerified, wantFileKnown: true, wantFileChanged: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			input.Patch = test.patch
			test.mutate(&input)

			got := Correlate(input)
			if got.Classification() != test.wantClass {
				t.Fatalf("classification = %q, want %q (patch %v, reasons %v)", got.Classification(), test.wantClass, got.PatchVerification(), got.Reasons())
			}
			if got.PatchVerification() != test.wantVerification {
				t.Fatalf("patch verification = %v, want %v", got.PatchVerification(), test.wantVerification)
			}
			if got.FileChanged().Known() != test.wantFileKnown {
				t.Fatalf("file_changed known = %t, want %t", got.FileChanged().Known(), test.wantFileKnown)
			}
			if test.wantFileKnown && got.FileChanged().Value != test.wantFileChanged {
				t.Fatalf("file_changed = %t, want %t", got.FileChanged().Value, test.wantFileChanged)
			}
			if test.wantReason != ReasonNone && !containsCorrelationReason(got.Reasons(), test.wantReason) {
				t.Fatalf("reasons = %v, want %q", got.Reasons(), test.wantReason)
			}
			if test.wantClass == EvidenceUnknown {
				assertUnknownRanges(t, got)
			} else if got.RangeCoverage() != CoverageComplete {
				t.Fatalf("range coverage = %v, want complete", got.RangeCoverage())
			}
		})
	}
}

func TestCorrelateFileLevelResultsRemainReportCompatible(t *testing.T) {
	verifiedRangePatch := mustCorrelationPatch(t, PatchLineReconstructionVerified, []LineRange{{Start: 23, End: 27}}, nil)
	unavailablePatch, _ := NewPatchResult(PatchUnavailable, nil, ReasonPatchMissing)
	notApplicableRemoval, _ := NewPatchResult(PatchNotApplicable, nil, ReasonFileRemoved)
	notApplicableRename, _ := NewPatchResult(PatchNotApplicable, nil, ReasonUnsupportedRename)
	destination, err := NewRepoPath("src/renamed.go")
	if err != nil {
		t.Fatal(err)
	}
	conflictingDestination, err := NewRepoPath("src/other.go")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name             string
		patch            PatchResult
		mutate           func(*CorrelationInput)
		wantClass        EvidenceClassification
		wantVerification PatchVerification
		wantReason       Reason
		wantFileKnown    bool
		wantFileChanged  bool
	}{
		{
			name:  "independent removal survives an invalid verified range patch",
			patch: verifiedRangePatch,
			mutate: func(input *CorrelationInput) {
				setHeadPathAbsent(input)
				input.ComparisonFile = FileComparisonObservation{Status: KnownObservation(ComparisonFileChangeRemoved), OriginalPath: input.Anchor.Path}
			},
			wantClass: EvidenceFileRemoved, wantVerification: PatchFailed, wantReason: ReasonIdentityConflict, wantFileKnown: true, wantFileChanged: true,
		},
		{
			name:  "untrusted anchor identity cannot assert removal",
			patch: notApplicableRemoval,
			mutate: func(input *CorrelationInput) {
				setHeadPathAbsent(input)
				input.ComparisonFile = FileComparisonObservation{Status: KnownObservation(ComparisonFileChangeRemoved), OriginalPath: input.Anchor.Path}
				input.Anchor.IdentityTrusted = false
			},
			wantClass: EvidenceUnknown, wantVerification: PatchNotApplicable, wantReason: ReasonIdentityConflict,
		},
		{
			name:  "same-path equality conflicts with an absent head endpoint",
			patch: notApplicableRemoval,
			mutate: func(input *CorrelationInput) {
				setHeadPathAbsent(input)
				input.ComparisonFile = FileComparisonObservation{Status: KnownObservation(ComparisonFileChangeRemoved), OriginalPath: input.Anchor.Path}
				input.FileContentEqual = KnownObservation(true)
			},
			wantClass: EvidenceUnknown, wantVerification: PatchNotApplicable, wantReason: ReasonIdentityConflict,
		},
		{
			name:  "out-of-file anchor range does not erase independently confirmed removal",
			patch: notApplicableRemoval,
			mutate: func(input *CorrelationInput) {
				setHeadPathAbsent(input)
				input.ComparisonFile = FileComparisonObservation{Status: KnownObservation(ComparisonFileChangeRemoved), OriginalPath: input.Anchor.Path}
				input.Anchor.Range = KnownObservation(LineRange{Start: 40, End: 41})
			},
			wantClass: EvidenceFileRemoved, wantVerification: PatchNotApplicable, wantReason: ReasonInvalidAnchorRange, wantFileKnown: true, wantFileChanged: true,
		},
		{
			name:  "conflicting rename destination does not assert file change",
			patch: notApplicableRename,
			mutate: func(input *CorrelationInput) {
				setHeadPathAbsent(input)
				input.ComparisonFile = FileComparisonObservation{Status: KnownObservation(ComparisonFileChangeRenamed), OriginalPath: input.Anchor.Path, DestinationPath: KnownObservation(destination)}
				input.DestinationFile = ImmutableFileObservation{Commit: input.Relationship.HeadCommit, Path: KnownObservation(conflictingDestination), Identity: EndpointIdentityRegularFile, Text: EndpointTextUnsupported, Blob: input.OriginalFile.Blob}
			},
			wantClass: EvidenceUnknown, wantVerification: PatchNotApplicable, wantReason: ReasonIdentityConflict,
		},
		{
			name:  "unknown removal with unavailable head identity has no file assertion",
			patch: verifiedRangePatch,
			mutate: func(input *CorrelationInput) {
				input.HeadFile.Identity = EndpointIdentityUnknown
				input.ComparisonFile = FileComparisonObservation{Status: KnownObservation(ComparisonFileChangeRemoved), OriginalPath: input.Anchor.Path}
			},
			wantClass: EvidenceUnknown, wantVerification: PatchUnavailable, wantReason: ReasonBaselineUnavailable,
		},
		{
			name:  "conflicting removal metadata preserves known same-path content change",
			patch: unavailablePatch,
			mutate: func(input *CorrelationInput) {
				input.ComparisonFile = FileComparisonObservation{Status: KnownObservation(ComparisonFileChangeRemoved), OriginalPath: input.Anchor.Path}
			},
			wantClass: EvidenceUnknown, wantVerification: PatchUnavailable, wantReason: ReasonIdentityConflict, wantFileKnown: true, wantFileChanged: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			input := correlationFixture(t)
			input.Patch = test.patch
			test.mutate(&input)

			got := Correlate(input)
			if got.Classification() != test.wantClass {
				t.Fatalf("classification = %q, want %q (file_changed %v, patch %v, reasons %v)", got.Classification(), test.wantClass, got.FileChanged(), got.PatchVerification(), got.Reasons())
			}
			if got.PatchVerification() != test.wantVerification {
				t.Fatalf("patch verification = %v, want %v", got.PatchVerification(), test.wantVerification)
			}
			if got.FileChanged().Known() != test.wantFileKnown {
				t.Fatalf("file_changed known = %t, want %t", got.FileChanged().Known(), test.wantFileKnown)
			}
			if test.wantFileKnown && got.FileChanged().Value != test.wantFileChanged {
				t.Fatalf("file_changed = %t, want %t", got.FileChanged().Value, test.wantFileChanged)
			}
			if !containsCorrelationReason(got.Reasons(), test.wantReason) {
				t.Fatalf("reasons = %v, want %q", got.Reasons(), test.wantReason)
			}
			if test.wantClass == EvidenceUnknown || test.wantClass == EvidenceFileRemoved {
				assertUnknownRanges(t, got)
			}
			if (test.wantClass == EvidenceFileRemoved || test.wantClass == EvidenceFileRenamed) && got.RangeCoverage() != CoveragePartial {
				t.Fatalf("range coverage = %v, want partial", got.RangeCoverage())
			}
		})
	}
}
