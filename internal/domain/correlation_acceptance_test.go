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
		{name: "missing original commit", mutate: func(input *CorrelationInput) { input.Anchor.OriginalCommit = MissingObservation[SHA]() }, wantReason: ReasonMissingOriginalCommit, wantFileChanged: true, fileChangeKnown: true},
		{name: "invalid repository path", mutate: func(input *CorrelationInput) { input.Anchor.Path = InvalidObservation[RepoPath]() }, wantReason: ReasonInvalidResponse},
		{name: "reversed range", mutate: func(input *CorrelationInput) { input.Anchor.Range = KnownObservation(LineRange{Start: 25, End: 20}) }, wantReason: ReasonInvalidAnchorRange, wantFileChanged: true, fileChangeKnown: true},
		{name: "zero coordinates", mutate: func(input *CorrelationInput) { input.Anchor.Range = KnownObservation(LineRange{Start: 0, End: 0}) }, wantReason: ReasonInvalidAnchorRange, wantFileChanged: true, fileChangeKnown: true},
		{name: "untrusted reconciled identity", mutate: func(input *CorrelationInput) { input.Anchor.IdentityTrusted = false }, wantReason: ReasonIdentityConflict, wantFileChanged: true, fileChangeKnown: true},
		{name: "contradictory hunk", mutate: func(input *CorrelationInput) { input.Anchor.Hunk = HunkContradictsAnchor }, wantReason: ReasonIdentityConflict, wantFileChanged: true, fileChangeKnown: true},
		{name: "ineligible reconciled anchor", mutate: func(input *CorrelationInput) { input.Anchor.StructuralEligible = false }, wantReason: ReasonBaselineUnavailable, wantFileChanged: true, fileChangeKnown: true},
		{name: "empty original file", mutate: func(input *CorrelationInput) { input.OriginalFile.LineCount = KnownObservation[int64](0) }, wantReason: ReasonInvalidAnchorRange, wantFileChanged: true, fileChangeKnown: true},
		{name: "out of bounds original range", mutate: func(input *CorrelationInput) { input.Anchor.Range = KnownObservation(LineRange{Start: 40, End: 41}) }, wantReason: ReasonInvalidAnchorRange, wantFileChanged: true, fileChangeKnown: true},
		{name: "invalid hunk enum", mutate: func(input *CorrelationInput) { input.Anchor.Hunk = HunkConsistency(255) }, wantReason: ReasonInvalidResponse, wantFileChanged: true, fileChangeKnown: true},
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
