package domain

import (
	"math"
	"strings"
	"testing"
)

func TestParseSHA(t *testing.T) {
	t.Parallel()

	validLower := strings.Repeat("a", 40)
	validUpper := strings.Repeat("A", 40)
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "full lowercase SHA", input: validLower, want: validLower},
		{name: "uppercase canonicalized", input: validUpper, want: validLower},
		{name: "empty", input: "", wantErr: true},
		{name: "abbreviated", input: strings.Repeat("a", 39), wantErr: true},
		{name: "too long", input: strings.Repeat("a", 41), wantErr: true},
		{name: "invalid hexadecimal", input: strings.Repeat("a", 39) + "g", wantErr: true},
		{name: "mutable reference", input: "HEAD", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ParseSHA(test.input)
			if (err != nil) != test.wantErr {
				t.Fatalf("ParseSHA() error = %v, wantErr %t", err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			if got.String() != test.want {
				t.Errorf("ParseSHA() = %q, want %q", got.String(), test.want)
			}
			if !got.Valid() {
				t.Error("parsed SHA is not valid")
			}
		})
	}

	if (SHA{}).Valid() {
		t.Fatal("zero SHA must represent a missing identity")
	}
}

func TestNewTarget(t *testing.T) {
	t.Parallel()

	maxOwner := "a" + strings.Repeat("b", 37) + "9"
	maxRepository := strings.Repeat("r", 100)
	tests := []struct {
		name       string
		owner      string
		repository string
		number     int64
		wantErr    bool
	}{
		{name: "minimum PR number", owner: "Owner-1", repository: "Repo_1", number: 1},
		{name: "maximum PR number", owner: "owner", repository: "repo", number: math.MaxInt32},
		{name: "maximum component lengths", owner: maxOwner, repository: maxRepository, number: 1},
		{name: "empty owner", owner: "", repository: "repo", number: 1, wantErr: true},
		{name: "owner cannot start with hyphen", owner: "-owner", repository: "repo", number: 1, wantErr: true},
		{name: "owner cannot end with hyphen", owner: "owner-", repository: "repo", number: 1, wantErr: true},
		{name: "owner too long", owner: maxOwner + "a", repository: "repo", number: 1, wantErr: true},
		{name: "non-ASCII owner", owner: "øwner", repository: "repo", number: 1, wantErr: true},
		{name: "empty repository", owner: "owner", repository: "", number: 1, wantErr: true},
		{name: "dot repository", owner: "owner", repository: ".", number: 1, wantErr: true},
		{name: "dot-dot repository", owner: "owner", repository: "..", number: 1, wantErr: true},
		{name: "repository too long", owner: "owner", repository: maxRepository + "r", number: 1, wantErr: true},
		{name: "invalid repository punctuation", owner: "owner", repository: "bad/name", number: 1, wantErr: true},
		{name: "zero PR number", owner: "owner", repository: "repo", number: 0, wantErr: true},
		{name: "negative PR number", owner: "owner", repository: "repo", number: -1, wantErr: true},
		{name: "PR number over GraphQL Int maximum", owner: "owner", repository: "repo", number: int64(math.MaxInt32) + 1, wantErr: true},
		{name: "PR number overflow", owner: "owner", repository: "repo", number: math.MaxInt64, wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := NewTarget(test.owner, test.repository, test.number)
			if (err != nil) != test.wantErr {
				t.Fatalf("NewTarget() error = %v, wantErr %t", err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			if got.Owner() != test.owner || got.Repository() != test.repository || got.PRNumber() != int32(test.number) {
				t.Errorf("NewTarget() lost supplied values: owner=%q repository=%q PR=%d", got.Owner(), got.Repository(), got.PRNumber())
			}
		})
	}
}

func TestTargetRepositoryIdentityIsCaseInsensitiveAndPreservesCasing(t *testing.T) {
	t.Parallel()

	first, err := NewTarget("Owner", "Repo_Name", 7)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewTarget("oWnEr", "rEpo_nAme", 99)
	if err != nil {
		t.Fatal(err)
	}
	different, err := NewTarget("Owner", "different", 7)
	if err != nil {
		t.Fatal(err)
	}
	if !first.SameRepository(second) {
		t.Error("repository identity should ignore ASCII casing and PR number")
	}
	if first.SameRepository(different) {
		t.Error("different repositories must not compare equal")
	}
	if first.Owner() != "Owner" || first.Repository() != "Repo_Name" {
		t.Errorf("supplied casing was not preserved: %q/%q", first.Owner(), first.Repository())
	}
}

func TestNewRepoPath(t *testing.T) {
	t.Parallel()

	valid := []string{
		"src/internal/domain/types.go",
		"docs/مستندات/設計.md",
		"folder/name with spaces.txt",
		`windows\looking\name`,
	}
	for _, input := range valid {
		t.Run("valid "+input, func(t *testing.T) {
			got, err := NewRepoPath(input)
			if err != nil {
				t.Fatalf("NewRepoPath(%q) error = %v", input, err)
			}
			if got.String() != input {
				t.Errorf("NewRepoPath() = %q, want exact original %q", got.String(), input)
			}
		})
	}

	invalid := []struct {
		name  string
		input string
	}{
		{name: "empty", input: ""},
		{name: "leading slash", input: "/rooted/file"},
		{name: "empty middle segment", input: "a//b"},
		{name: "trailing slash", input: "a/"},
		{name: "dot segment", input: "a/./b"},
		{name: "dot-dot segment", input: "a/../b"},
		{name: "NUL", input: "a/\x00b"},
		{name: "control", input: "a/\x1fb"},
		{name: "invalid UTF-8", input: string([]byte{'a', '/', 0xff})},
	}
	for _, test := range invalid {
		t.Run("invalid "+test.name, func(t *testing.T) {
			if got, err := NewRepoPath(test.input); err == nil {
				t.Errorf("NewRepoPath(%q) = %q, want error", test.input, got.String())
			}
		})
	}
	if (RepoPath{}).Valid() {
		t.Fatal("zero RepoPath must represent a missing path")
	}
}

func TestLineRangeValidation(t *testing.T) {
	t.Parallel()

	maxInt := int(^uint(0) >> 1)
	tests := []struct {
		name       string
		rangeValue LineRange
		valid      bool
	}{
		{name: "single line", rangeValue: LineRange{Start: 12, End: 12}, valid: true},
		{name: "multiline inclusive", rangeValue: LineRange{Start: 12, End: 19}, valid: true},
		{name: "maximum line value", rangeValue: LineRange{Start: maxInt, End: maxInt}, valid: true},
		{name: "zero start", rangeValue: LineRange{Start: 0, End: 1}},
		{name: "zero end", rangeValue: LineRange{Start: 1, End: 0}},
		{name: "negative start", rangeValue: LineRange{Start: -1, End: 1}},
		{name: "negative end", rangeValue: LineRange{Start: 1, End: -1}},
		{name: "reversed", rangeValue: LineRange{Start: 3, End: 2}},
		{name: "missing", rangeValue: LineRange{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.rangeValue.Valid(); got != test.valid {
				t.Errorf("LineRange.Valid() = %t, want %t", got, test.valid)
			}
			_, err := NewLineRange(test.rangeValue.Start, test.rangeValue.End)
			if (err == nil) != test.valid {
				t.Errorf("NewLineRange() error = %v, want valid %t", err, test.valid)
			}
		})
	}
	if got, err := NewSingleLineRange(12); err != nil || got != (LineRange{Start: 12, End: 12}) {
		t.Errorf("NewSingleLineRange(12) = (%+v, %v), want inclusive [12,12]", got, err)
	}
	if _, err := NewSingleLineRange(0); err == nil {
		t.Error("NewSingleLineRange(0) must reject a non-positive line")
	}
}

func TestAnchorEligibility(t *testing.T) {
	t.Parallel()

	originalSHA := mustSHA(t, strings.Repeat("a", 40))
	commentSHA := mustSHA(t, strings.Repeat("b", 40))
	path := mustRepoPath(t, "src/feature.go")
	valid := Anchor{
		OriginalCommit: originalSHA,
		CommentCommit:  commentSHA,
		Path:           path,
		Side:           SideRight,
		StartSide:      SideRight,
		Subject:        SubjectLine,
		OriginalRange:  LineRange{Start: 7, End: 10},
	}
	tests := []struct {
		name         string
		anchor       Anchor
		wantEligible bool
		wantReasons  []Reason
	}{
		{name: "RIGHT inline range", anchor: valid, wantEligible: true},
		{name: "LEFT anchor", anchor: withAnchor(valid, func(a *Anchor) { a.Side = SideLeft }), wantReasons: []Reason{ReasonUnsupportedAnchorSide}},
		{name: "mixed sides", anchor: withAnchor(valid, func(a *Anchor) { a.StartSide = SideLeft }), wantReasons: []Reason{ReasonUnsupportedAnchorSide}},
		{name: "unknown side", anchor: withAnchor(valid, func(a *Anchor) { a.Side = SideUnknown }), wantReasons: []Reason{ReasonUnsupportedAnchorSide}},
		{name: "file subject", anchor: withAnchor(valid, func(a *Anchor) { a.Subject = SubjectFile }), wantReasons: []Reason{ReasonUnsupportedSubject}},
		{name: "missing subject", anchor: withAnchor(valid, func(a *Anchor) { a.Subject = SubjectUnknown }), wantReasons: []Reason{ReasonUnsupportedSubject}},
		{name: "missing original SHA", anchor: withAnchor(valid, func(a *Anchor) { a.OriginalCommit = SHA{} }), wantReasons: []Reason{ReasonMissingOriginalCommit}},
		{name: "missing path", anchor: withAnchor(valid, func(a *Anchor) { a.Path = RepoPath{} }), wantReasons: []Reason{ReasonInvalidResponse}},
		{name: "missing range", anchor: withAnchor(valid, func(a *Anchor) { a.OriginalRange = LineRange{} }), wantReasons: []Reason{ReasonInvalidAnchorRange}},
		{name: "invalid range", anchor: withAnchor(valid, func(a *Anchor) { a.OriginalRange = LineRange{Start: 10, End: 9} }), wantReasons: []Reason{ReasonInvalidAnchorRange}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := EvaluateAnchorEligibility(test.anchor)
			if got.Eligible != test.wantEligible {
				t.Fatalf("eligibility = %t, want %t; reasons=%v", got.Eligible, test.wantEligible, got.Reasons)
			}
			if !sameReasons(got.Reasons, test.wantReasons) {
				t.Errorf("reasons = %v, want %v", got.Reasons, test.wantReasons)
			}
		})
	}

	missingOriginal := withAnchor(valid, func(a *Anchor) { a.OriginalCommit = SHA{} })
	if missingOriginal.CommentCommit.String() != commentSHA.String() {
		t.Fatal("comment SHA was changed while constructing missing-original case")
	}
	if got := EvaluateAnchorEligibility(missingOriginal); got.Eligible || !containsReason(got.Reasons, ReasonMissingOriginalCommit) {
		t.Errorf("missing original commit was repaired or accepted: %+v", got)
	}
	if missingOriginal.OriginalCommit.Valid() {
		t.Fatal("missing original commit was replaced by another identity")
	}
}

func TestAnchorEligibilityIsDeterministic(t *testing.T) {
	t.Parallel()

	anchor := Anchor{OriginalRange: LineRange{Start: 4, End: 3}}
	first := EvaluateAnchorEligibility(anchor)
	second := EvaluateAnchorEligibility(anchor)
	if first.Eligible != second.Eligible || !sameReasons(first.Reasons, second.Reasons) {
		t.Fatalf("identical anchor facts produced different eligibility: first=%+v second=%+v", first, second)
	}
}

func TestNormalizeKnownSingleLineRightAnchor(t *testing.T) {
	t.Parallel()

	originalSHA := mustSHA(t, strings.Repeat("a", 40))
	path := mustRepoPath(t, "src/feature.go")
	rangeValue, err := NewSingleLineRange(12)
	if err != nil {
		t.Fatal(err)
	}
	anchor := Anchor{
		OriginalCommit: originalSHA,
		Path:           path,
		Side:           SideRight,
		StartSide:      SideUnknown,
		Subject:        SubjectLine,
		OriginalRange:  rangeValue,
	}

	got := NormalizeKnownSingleLineRightAnchor(anchor)
	if got.StartSide != SideRight || got.OriginalRange != (LineRange{Start: 12, End: 12}) {
		t.Fatalf("normalized anchor = %+v, want RIGHT single line [12,12]", got)
	}
	if eligibility := EvaluateAnchorEligibility(got); !eligibility.Eligible {
		t.Errorf("explicitly normalized single-line RIGHT anchor is ineligible: %+v", eligibility)
	}
	if anchor.StartSide != SideUnknown {
		t.Error("normalization mutated its input anchor")
	}
}

func TestNormalizeKnownSingleLineRightAnchorPreservesUncertainFacts(t *testing.T) {
	t.Parallel()

	originalSHA := mustSHA(t, strings.Repeat("a", 40))
	path := mustRepoPath(t, "src/feature.go")
	tests := []struct {
		name            string
		anchor          Anchor
		wantStartSide   Side
		wantReason      Reason
		wantOriginalSHA bool
	}{
		{
			name:            "ambiguous missing range",
			anchor:          Anchor{OriginalCommit: originalSHA, Path: path, Side: SideRight, Subject: SubjectLine},
			wantStartSide:   SideUnknown,
			wantReason:      ReasonInvalidAnchorRange,
			wantOriginalSHA: true,
		},
		{
			name:            "incomplete line range",
			anchor:          Anchor{OriginalCommit: originalSHA, Path: path, Side: SideRight, Subject: SubjectLine, OriginalRange: LineRange{Start: 12}},
			wantStartSide:   SideUnknown,
			wantReason:      ReasonInvalidAnchorRange,
			wantOriginalSHA: true,
		},
		{
			name:            "multiline with unknown start side",
			anchor:          Anchor{OriginalCommit: originalSHA, Path: path, Side: SideRight, Subject: SubjectLine, OriginalRange: LineRange{Start: 12, End: 13}},
			wantStartSide:   SideUnknown,
			wantReason:      ReasonUnsupportedAnchorSide,
			wantOriginalSHA: true,
		},
		{
			name:            "explicit mixed side",
			anchor:          Anchor{OriginalCommit: originalSHA, Path: path, Side: SideRight, StartSide: SideLeft, Subject: SubjectLine, OriginalRange: LineRange{Start: 12, End: 12}},
			wantStartSide:   SideLeft,
			wantReason:      ReasonUnsupportedAnchorSide,
			wantOriginalSHA: true,
		},
		{
			name:            "invalid explicit start side",
			anchor:          Anchor{OriginalCommit: originalSHA, Path: path, Side: SideRight, StartSide: Side(255), Subject: SubjectLine, OriginalRange: LineRange{Start: 12, End: 12}},
			wantStartSide:   Side(255),
			wantReason:      ReasonUnsupportedAnchorSide,
			wantOriginalSHA: true,
		},
		{
			name:          "missing original SHA stays missing",
			anchor:        Anchor{Path: path, Side: SideRight, Subject: SubjectLine, OriginalRange: LineRange{Start: 12, End: 12}},
			wantStartSide: SideRight,
			wantReason:    ReasonMissingOriginalCommit,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := NormalizeKnownSingleLineRightAnchor(test.anchor)
			if got.StartSide != test.wantStartSide {
				t.Errorf("start side = %v, want %v", got.StartSide, test.wantStartSide)
			}
			if got.OriginalCommit.Valid() != test.wantOriginalSHA {
				t.Errorf("original SHA valid = %t, want %t", got.OriginalCommit.Valid(), test.wantOriginalSHA)
			}
			eligibility := EvaluateAnchorEligibility(got)
			if eligibility.Eligible || !containsReason(eligibility.Reasons, test.wantReason) {
				t.Errorf("eligibility = %+v, want unsupported with reason %q", eligibility, test.wantReason)
			}
		})
	}
}

func TestNullablePlatformObservations(t *testing.T) {
	t.Parallel()

	var zero PlatformState
	for name, observation := range map[string]BoolObservation{
		"resolved":     zero.Resolved,
		"outdated":     zero.Outdated,
		"author reply": zero.AuthorReplyObserved,
	} {
		if _, known := observation.Value(); known {
			t.Errorf("zero-value %s observation must be unknown", name)
		}
	}

	state := PlatformState{
		Resolved:            KnownBool(true),
		Outdated:            KnownBool(false),
		AuthorReplyObserved: UnknownBool(),
	}
	if value, known := state.Resolved.Value(); !known || !value {
		t.Errorf("resolved = (%t,%t), want (true,true)", value, known)
	}
	if value, known := state.Outdated.Value(); !known || value {
		t.Errorf("outdated = (%t,%t), want (false,true)", value, known)
	}
	if _, known := state.AuthorReplyObserved.Value(); known {
		t.Error("unknown author reply observation became known")
	}
}

func TestCoverageStateZeroValueIsUnknown(t *testing.T) {
	t.Parallel()

	var zero CoverageState
	if zero != CoverageUnknown || zero.String() != "unknown" {
		t.Errorf("zero coverage = (%d,%q), want unknown", zero, zero.String())
	}
	if CoverageComplete.String() != "complete" || CoveragePartial.String() != "partial" {
		t.Error("coverage values do not match the schema vocabulary")
	}
	if CoverageState(255).Valid() {
		t.Error("unknown coverage enum value must not be valid")
	}
	if PatchUnknown.String() != "" {
		t.Error("unknown patch state must not expose a wire value that the schema does not define")
	}
}

func TestVerifiedPatchFacts(t *testing.T) {
	t.Parallel()

	patch, err := NewVerifiedPatch(PatchLineReconstructionVerified,
		[]LineRange{{Start: 2, End: 4}, {Start: 7, End: 7}},
		[]int{0, 5},
	)
	if err != nil {
		t.Fatal(err)
	}
	result, err := NewPatchResult(PatchLineReconstructionVerified, &patch, ReasonNone)
	if err != nil {
		t.Fatal(err)
	}
	if result.Verification() != PatchLineReconstructionVerified || !result.HasVerifiedFacts() {
		t.Fatalf("verified result lost its verification state or facts: %+v", result)
	}
	gotRanges, ok := result.RemovedOldLineIntervals()
	if !ok || len(gotRanges) != 2 || gotRanges[0] != (LineRange{Start: 2, End: 4}) || gotRanges[1] != (LineRange{Start: 7, End: 7}) {
		t.Errorf("removed intervals = %v, known=%t", gotRanges, ok)
	}
	gotBoundaries, ok := result.PureInsertionBoundaries()
	if !ok || len(gotBoundaries) != 2 || gotBoundaries[0] != 0 || gotBoundaries[1] != 5 {
		t.Errorf("insertion boundaries = %v, known=%t", gotBoundaries, ok)
	}

	gotRanges[0].Start = 99
	gotBoundaries[0] = 99
	if ranges, _ := result.RemovedOldLineIntervals(); ranges[0].Start != 2 {
		t.Error("mutating returned interval slice changed trusted patch facts")
	}
	if boundaries, _ := result.PureInsertionBoundaries(); boundaries[0] != 0 {
		t.Error("mutating returned boundary slice changed trusted patch facts")
	}
}

func TestVerifiedEmptyPatchFactsAreNotUnknown(t *testing.T) {
	t.Parallel()

	patch, err := NewVerifiedPatch(PatchLineReconstructionVerified, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := NewPatchResult(PatchLineReconstructionVerified, &patch, ReasonNone)
	if err != nil {
		t.Fatal(err)
	}
	var unknown PatchResult
	if !verified.HasVerifiedFacts() || unknown.HasVerifiedFacts() {
		t.Fatal("known-empty patch facts must remain distinct from unknown facts")
	}
	if ranges, known := verified.RemovedOldLineIntervals(); !known || ranges == nil || len(ranges) != 0 {
		t.Errorf("verified empty intervals = %v, known=%t", ranges, known)
	}
	if ranges, known := unknown.RemovedOldLineIntervals(); known || ranges != nil {
		t.Errorf("unknown intervals = %v, known=%t", ranges, known)
	}
	if boundaries, known := verified.PureInsertionBoundaries(); !known || boundaries == nil || len(boundaries) != 0 {
		t.Errorf("verified empty insertion boundaries = %v, known=%t", boundaries, known)
	}
	if boundaries, known := unknown.PureInsertionBoundaries(); known || boundaries != nil {
		t.Errorf("unknown insertion boundaries = %v, known=%t", boundaries, known)
	}
}

func TestVerifiedPatchCopiesInputSlices(t *testing.T) {
	t.Parallel()

	removed := []LineRange{{Start: 2, End: 4}}
	boundaries := []int{0, 5}
	patch, err := NewVerifiedPatch(PatchLineReconstructionVerified, removed, boundaries)
	if err != nil {
		t.Fatal(err)
	}
	removed[0] = LineRange{Start: 100, End: 100}
	boundaries[0] = 100

	gotRanges := patch.RemovedOldLineIntervals()
	if len(gotRanges) != 1 || gotRanges[0] != (LineRange{Start: 2, End: 4}) {
		t.Errorf("stored intervals changed with caller input: %v", gotRanges)
	}
	gotBoundaries := patch.PureInsertionBoundaries()
	if len(gotBoundaries) != 2 || gotBoundaries[0] != 0 || gotBoundaries[1] != 5 {
		t.Errorf("stored insertion boundaries changed with caller input: %v", gotBoundaries)
	}
}

func TestIdenticalBytesPatchFactsAreKnownEmpty(t *testing.T) {
	t.Parallel()

	patch, err := NewVerifiedPatch(PatchIdenticalBytesVerified, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := NewPatchResult(PatchIdenticalBytesVerified, &patch, ReasonNone)
	if err != nil {
		t.Fatal(err)
	}
	if !result.HasVerifiedFacts() || result.Verification() != PatchIdenticalBytesVerified {
		t.Fatal("identical-byte verification did not produce trusted empty facts")
	}
}

func TestVerifiedPatchRejectsMalformedCollections(t *testing.T) {
	t.Parallel()

	maxInt := int(^uint(0) >> 1)
	tests := []struct {
		name         string
		verification PatchVerification
		removed      []LineRange
		insertions   []int
		wantErr      bool
	}{
		{name: "zero boundary accepted", verification: PatchLineReconstructionVerified, insertions: []int{0}},
		{name: "empty intervals accept sorted boundaries", verification: PatchLineReconstructionVerified, insertions: []int{0, 2}},
		{name: "empty boundaries accept intervals", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 4}}},
		{name: "boundaries outside deleted interval", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 4}}, insertions: []int{0, 5}},
		{name: "independent facts across multiple intervals", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 4}, {Start: 8, End: 9}}, insertions: []int{0, 5, 6, 10}},
		{name: "maximum values without overflow", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: maxInt, End: maxInt}}, insertions: []int{maxInt - 2}},
		{name: "maximum boundary conflicts with maximum deletion", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: maxInt, End: maxInt}}, insertions: []int{maxInt}, wantErr: true},
		{name: "zero line", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 0, End: 1}}, wantErr: true},
		{name: "reversed interval", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 3, End: 2}}, wantErr: true},
		{name: "overlapping intervals", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 5}, {Start: 5, End: 8}}, wantErr: true},
		{name: "adjacent intervals must be coalesced", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 5}, {Start: 6, End: 8}}, wantErr: true},
		{name: "unsorted intervals", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 8, End: 9}, {Start: 2, End: 3}}, wantErr: true},
		{name: "boundary conflicts at removed start minus one", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 4}}, insertions: []int{1}, wantErr: true},
		{name: "boundary conflicts inside removed interval", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 4}}, insertions: []int{2}, wantErr: true},
		{name: "boundary conflicts at removed interval end", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 4}}, insertions: []int{4}, wantErr: true},
		{name: "boundary zero conflicts with first-line deletion", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 1, End: 1}}, insertions: []int{0}, wantErr: true},
		{name: "conflict in a later interval", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 4}, {Start: 8, End: 9}}, insertions: []int{0, 5, 7, 10}, wantErr: true},
		{name: "later conflicting boundary", verification: PatchLineReconstructionVerified, removed: []LineRange{{Start: 2, End: 4}, {Start: 8, End: 9}}, insertions: []int{0, 5, 8, 10}, wantErr: true},
		{name: "negative boundary", verification: PatchLineReconstructionVerified, insertions: []int{-1}, wantErr: true},
		{name: "duplicate boundaries", verification: PatchLineReconstructionVerified, insertions: []int{0, 0}, wantErr: true},
		{name: "unsorted boundaries", verification: PatchLineReconstructionVerified, insertions: []int{5, 0}, wantErr: true},
		{name: "identical bytes cannot contain changes", verification: PatchIdenticalBytesVerified, removed: []LineRange{{Start: 1, End: 1}}, wantErr: true},
		{name: "failed is not a verified patch", verification: PatchFailed, wantErr: true},
		{name: "unavailable is not a verified patch", verification: PatchUnavailable, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewVerifiedPatch(test.verification, test.removed, test.insertions)
			if (err != nil) != test.wantErr {
				t.Errorf("NewVerifiedPatch() error = %v, wantErr %t", err, test.wantErr)
			}
		})
	}
}

func TestPatchResultRejectsInconsistentVerificationStates(t *testing.T) {
	t.Parallel()

	verified, err := NewVerifiedPatch(PatchLineReconstructionVerified, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	wrongKind, err := NewVerifiedPatch(PatchIdenticalBytesVerified, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name         string
		verification PatchVerification
		facts        *VerifiedPatch
		reason       Reason
		wantErr      bool
	}{
		{name: "verified requires facts", verification: PatchLineReconstructionVerified, wantErr: true},
		{name: "verified state must match facts", verification: PatchLineReconstructionVerified, facts: &wrongKind, wantErr: true},
		{name: "verified forbids failure reason", verification: PatchLineReconstructionVerified, facts: &verified, reason: ReasonPatchMissing, wantErr: true},
		{name: "unknown cannot be constructed as a result", verification: PatchUnknown, wantErr: true},
		{name: "failed cannot expose facts", verification: PatchFailed, facts: &verified, reason: ReasonPatchMismatch, wantErr: true},
		{name: "unavailable needs reason", verification: PatchUnavailable, wantErr: true},
		{name: "failure reason must use schema vocabulary", verification: PatchFailed, reason: Reason("made_up_reason"), wantErr: true},
		{name: "failed has no verified facts", verification: PatchFailed, reason: ReasonPatchMismatch},
		{name: "unavailable has no verified facts", verification: PatchUnavailable, reason: ReasonPatchMissing},
		{name: "not applicable has typed reason", verification: PatchNotApplicable, reason: ReasonUnsupportedSubject},
		{name: "not applicable requires reason", verification: PatchNotApplicable, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := NewPatchResult(test.verification, test.facts, test.reason)
			if (err != nil) != test.wantErr {
				t.Fatalf("NewPatchResult() error = %v, wantErr %t", err, test.wantErr)
			}
			if test.wantErr {
				return
			}
			if got.HasVerifiedFacts() {
				t.Error("failed, unavailable, or not-applicable result exposed verified facts")
			}
			if got.Verification() != test.verification {
				t.Errorf("verification = %q, want %q", got.Verification(), test.verification)
			}
			if reason, ok := got.Reason(); !ok || reason != test.reason {
				t.Errorf("reason = (%q,%t), want (%q,true)", reason, ok, test.reason)
			}
		})
	}
}

func TestPatchResultRejectsContradictoryVerifiedPatchFacts(t *testing.T) {
	t.Parallel()

	contradictory := VerifiedPatch{
		verification:       PatchLineReconstructionVerified,
		removedOldLines:    []LineRange{{Start: 2, End: 4}},
		pureInsertionLines: []int{2},
	}
	if _, err := NewPatchResult(PatchLineReconstructionVerified, &contradictory, ReasonNone); err == nil {
		t.Error("PatchResult accepted internally inconsistent trusted facts")
	}
	result := PatchResult{verification: PatchLineReconstructionVerified, facts: contradictory, hasFacts: true}
	if result.HasVerifiedFacts() {
		t.Error("malformed VerifiedPatch was reported as trusted facts")
	}
}

func TestDomainReasonVocabularyUsesSchemaCodes(t *testing.T) {
	t.Parallel()

	reasons := []Reason{
		ReasonMissingOriginalCommit,
		ReasonUnsupportedAnchorSide,
		ReasonUnsupportedSubject,
		ReasonInvalidAnchorRange,
		ReasonIdentityConflict,
		ReasonBaselineUnavailable,
		ReasonPatchMissing,
		ReasonPatchMismatch,
		ReasonUnsupportedFileType,
		ReasonBinaryOrUnsupportedEncoding,
		ReasonInvalidResponse,
	}
	for _, reason := range reasons {
		if !reason.Valid() || strings.Contains(reason.String(), " ") {
			t.Errorf("invalid domain reason code %q", reason)
		}
	}
	if Reason("unsupported_patch_state").Valid() {
		t.Error("domain must not invent public reason codes")
	}
}

func TestMalformedAnchorAndPatchInputsDoNotPanic(t *testing.T) {
	t.Parallel()

	for _, anchor := range []Anchor{
		{},
		{Side: Side(255), StartSide: Side(254), Subject: SubjectType(255), OriginalRange: LineRange{Start: math.MinInt, End: math.MaxInt}},
		{Side: SideRight, StartSide: SideRight, Subject: SubjectLine, OriginalRange: LineRange{Start: math.MaxInt, End: math.MinInt}},
	} {
		_ = EvaluateAnchorEligibility(anchor)
	}
	for _, intervals := range [][]LineRange{
		{{Start: math.MinInt, End: math.MaxInt}},
		{{Start: math.MaxInt, End: math.MaxInt}, {Start: 1, End: 1}},
	} {
		_, _ = NewVerifiedPatch(PatchLineReconstructionVerified, intervals, []int{math.MaxInt, 0})
	}
}

func mustSHA(t *testing.T, value string) SHA {
	t.Helper()
	got, err := ParseSHA(value)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func mustRepoPath(t *testing.T, value string) RepoPath {
	t.Helper()
	got, err := NewRepoPath(value)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func withAnchor(anchor Anchor, mutate func(*Anchor)) Anchor {
	mutate(&anchor)
	return anchor
}

func sameReasons(got, want []Reason) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func containsReason(reasons []Reason, want Reason) bool {
	for _, reason := range reasons {
		if reason == want {
			return true
		}
	}
	return false
}
