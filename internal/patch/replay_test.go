package patch_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
)

func endpoint(content string) patch.EndpointInput {
	data := make([]byte, len(content))
	copy(data, content)
	return patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, data)
}

// syntheticContentCopy reproduces the C12 FileVersion zero-byte copy shape:
// append([]byte(nil), content...), true returns nil, true for an empty file.
func syntheticContentCopy(content []byte) ([]byte, bool) {
	return append([]byte(nil), content...), true
}

func patchInput(content string) patch.PatchInput {
	data := make([]byte, len(content))
	copy(data, content)
	return patch.NewPatchInput(patch.PatchSelected, data)
}

func replayInput(old, head, serialized string, additions, deletions domain.Observation[int64]) patch.VerificationInput {
	return patch.VerificationInput{
		Old:       endpoint(old),
		Head:      endpoint(head),
		Patch:     patchInput(serialized),
		Additions: additions,
		Deletions: deletions,
	}
}

func knownTotals(additions, deletions int64) (domain.Observation[int64], domain.Observation[int64]) {
	return domain.KnownObservation(additions), domain.KnownObservation(deletions)
}

func TestVerifyReplacementReconstructsHeadAndReturnsDomainFacts(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"before\nold\nafter\n",
		"before\nnew\nafter\n",
		"@@ -2 +2 @@\n-old\n+new\n",
		adds,
		deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	if result.Verification() != domain.PatchLineReconstructionVerified || !result.HasVerifiedFacts() {
		t.Fatalf("Verify() state = %v, want verified line reconstruction", result.Verification())
	}
	removed, known := result.RemovedOldLineIntervals()
	if !known || len(removed) != 1 || removed[0] != (domain.LineRange{Start: 2, End: 2}) {
		t.Fatalf("removed intervals = %#v, known %t", removed, known)
	}
	insertions, known := result.PureInsertionBoundaries()
	if !known || len(insertions) != 0 {
		t.Fatalf("insertion boundaries = %#v, known %t", insertions, known)
	}
}

func TestVerifyAcceptsContextOnlyHunkAlongsideChangedHunk(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"keep\nold\n",
		"keep\nnew\n",
		"@@ -1 +1 @@\n keep\n@@ -2 +2 @@\n-old\n+new\n",
		adds,
		deletes,
	))
	if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
		t.Fatalf("Verify() = %v, %v", result.Verification(), diagnostic)
	}
	removed, known := result.RemovedOldLineIntervals()
	if !known || len(removed) != 1 || removed[0] != (domain.LineRange{Start: 2, End: 2}) {
		t.Fatalf("removed intervals = %#v, known %t", removed, known)
	}
}

func TestVerifyIdenticalEligibleBytesIgnoreOptionalPatchMetadata(t *testing.T) {
	result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{
		Old:       endpoint("same\n"),
		Head:      endpoint("same\n"),
		Patch:     patchInput("SECRET_RAW_PATCH_TEXT"),
		Additions: domain.KnownObservation[int64](9),
		Deletions: domain.KnownObservation[int64](4),
	})
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	if result.Verification() != domain.PatchIdenticalBytesVerified || !result.HasVerifiedFacts() {
		t.Fatalf("Verify() state = %v, want identical bytes", result.Verification())
	}
	removed, known := result.RemovedOldLineIntervals()
	if !known || len(removed) != 0 {
		t.Fatalf("identical removed intervals = %#v, known %t", removed, known)
	}
	insertions, known := result.PureInsertionBoundaries()
	if !known || len(insertions) != 0 {
		t.Fatalf("identical insertion boundaries = %#v, known %t", insertions, known)
	}
}

func TestVerifyReplacementFactsDoNotCreateInsertionBoundariesAcrossAdjacentHunks(t *testing.T) {
	adds, deletes := knownTotals(2, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"old\n",
		"new\nextra\n",
		"@@ -1 +1 @@\n-old\n+new\n@@ -1,0 +2 @@\n+extra\n",
		adds,
		deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	removed, known := result.RemovedOldLineIntervals()
	if !known || len(removed) != 1 || removed[0] != (domain.LineRange{Start: 1, End: 1}) {
		t.Fatalf("removed intervals = %#v, known %t", removed, known)
	}
	insertions, known := result.PureInsertionBoundaries()
	if !known || len(insertions) != 0 {
		t.Fatalf("replacement insertion boundaries = %#v, known %t", insertions, known)
	}
}

func TestVerifyAdjacentRemovalAndAdditionHunksRemainOneReplacementGroup(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"old\n",
		"new\n",
		"@@ -1,1 +0,0 @@\n-old\n@@ -1,0 +1 @@\n+new\n",
		adds,
		deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	insertions, known := result.PureInsertionBoundaries()
	if !known || len(insertions) != 0 {
		t.Fatalf("replacement insertion boundaries = %#v, known %t", insertions, known)
	}
}

func TestVerifyAdditionThenRemovalAcrossAdjacentHunksRemainsReplacement(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"old\n",
		"new\n",
		"@@ -0,0 +1 @@\n+new\n@@ -1 +1,0 @@\n-old\n",
		adds,
		deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	insertions, known := result.PureInsertionBoundaries()
	if !known || len(insertions) != 0 {
		t.Fatalf("replacement insertion boundaries = %#v, known %t", insertions, known)
	}
}

func TestVerifyInsertionBoundariesUseOldCoordinatesAndKeepZero(t *testing.T) {
	adds, deletes := knownTotals(2, 0)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"a\nb\n",
		"x\na\nb\ny\n",
		"@@ -0,0 +1 @@\n+x\n@@ -2,0 +4 @@\n+y\n",
		adds,
		deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	insertions, known := result.PureInsertionBoundaries()
	if !known || len(insertions) != 2 || insertions[0] != 0 || insertions[1] != 2 {
		t.Fatalf("insertion boundaries = %#v, known %t", insertions, known)
	}
}

func TestVerifyMultipleHunksTrackCoordinateDisplacementAndUntouchedSpans(t *testing.T) {
	adds, deletes := knownTotals(3, 2)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"one\ntwo\nthree\nfour\n",
		"zero\none\nTWO\nthree\nfour!\n",
		"@@ -0,0 +1 @@\n+zero\n@@ -2 +3 @@\n-two\n+TWO\n@@ -4 +5 @@\n-four\n+four!\n",
		adds,
		deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	removed, known := result.RemovedOldLineIntervals()
	wantRemoved := []domain.LineRange{{Start: 2, End: 2}, {Start: 4, End: 4}}
	if !known || len(removed) != len(wantRemoved) || removed[0] != wantRemoved[0] || removed[1] != wantRemoved[1] {
		t.Fatalf("removed intervals = %#v, want %#v (known %t)", removed, wantRemoved, known)
	}
	insertions, known := result.PureInsertionBoundaries()
	if !known || len(insertions) != 1 || insertions[0] != 0 {
		t.Fatalf("insertion boundaries = %#v, want [0] (known %t)", insertions, known)
	}
}

func TestVerifyRejectsOmittedHunkChangesAndLaterFailuresWithoutPartialFacts(t *testing.T) {
	testCases := []struct {
		name       string
		old        string
		head       string
		serialized string
		adds       int64
		deletes    int64
	}{
		{
			name: "omitted leading change",
			old:  "a\nb\nc\n", head: "A\nB\nc\n", adds: 1, deletes: 1,
			serialized: "@@ -2 +2 @@\n-b\n+B\n",
		},
		{
			name: "omitted middle change",
			old:  "a\nb\nc\nd\n", head: "A\nx\nC\nd\n", adds: 2, deletes: 2,
			serialized: "@@ -1 +1 @@\n-a\n+A\n@@ -3 +3 @@\n-c\n+C\n",
		},
		{
			name: "omitted trailing change",
			old:  "a\nb\nc\n", head: "A\nB\nx\n", adds: 2, deletes: 2,
			serialized: "@@ -1,2 +1,2 @@\n-a\n+A\n-b\n+B\n",
		},
		{
			name: "later hunk fails after a valid replacement",
			old:  "a\nb\nc\n", head: "A\nB\nC\n", adds: 2, deletes: 2,
			serialized: "@@ -1 +1 @@\n-a\n+A\n@@ -3 +3 @@\n-wrong\n+C\n",
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			adds, deletes := knownTotals(test.adds, test.deletes)
			result, diagnostic := patch.Verify(context.Background(), replayInput(test.old, test.head, test.serialized, adds, deletes))
			assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailurePatchMismatch)
		})
	}
}

func TestVerifyRejectsValidLookingTruncatedPatch(t *testing.T) {
	adds, deletes := knownTotals(2, 2)
	serialized := "@@ -1 +1 @@\n-a\n+A\n"
	if _, err := patch.Parse(context.Background(), []byte(serialized)); err != nil {
		t.Fatalf("truncated fixture is not a syntactically valid patch prefix: %v", err)
	}
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"a\nb\nc\n", "A\nb\nC\n", serialized, adds, deletes,
	))
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailurePatchMismatch)
}

func TestVerifyRejectsRangesOutsideEitherEndpoint(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	for _, test := range []struct {
		name       string
		serialized string
	}{
		{name: "old range", serialized: "@@ -2 +1 @@\n-old\n+new\n"},
		{name: "new range", serialized: "@@ -1 +2 @@\n-old\n+new\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, diagnostic := patch.Verify(context.Background(), replayInput("old\n", "new\n", test.serialized, adds, deletes))
			assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailurePatchMismatch)
		})
	}
}

func TestVerifyCoalescesRemovedIntervalsWithinAndAcrossAdjacentHunks(t *testing.T) {
	adds, deletes := knownTotals(0, 2)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"a\nb\nc\n", "c\n",
		"@@ -1 +0,0 @@\n-a\n@@ -2 +0,0 @@\n-b\n",
		adds, deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	removed, known := result.RemovedOldLineIntervals()
	if !known || len(removed) != 1 || removed[0] != (domain.LineRange{Start: 1, End: 2}) {
		t.Fatalf("coalesced intervals = %#v, known %t", removed, known)
	}
}

func TestVerifyKeepsRemovedIntervalsSeparateAcrossUntouchedGap(t *testing.T) {
	adds, deletes := knownTotals(0, 2)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"a\nkeep\nb\n", "keep\n",
		"@@ -1 +0,0 @@\n-a\n@@ -3 +1,0 @@\n-b\n",
		adds, deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	removed, known := result.RemovedOldLineIntervals()
	want := []domain.LineRange{{Start: 1, End: 1}, {Start: 3, End: 3}}
	if !known || len(removed) != len(want) || removed[0] != want[0] || removed[1] != want[1] {
		t.Fatalf("removed intervals = %#v, want %#v (known %t)", removed, want, known)
	}
}

func TestVerifyFindsMiddleAndEndInsertionBoundaries(t *testing.T) {
	adds, deletes := knownTotals(2, 0)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"a\nb\n", "a\nx\nb\ny\n",
		"@@ -1,0 +2 @@\n+x\n@@ -2,0 +4 @@\n+y\n",
		adds, deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	insertions, known := result.PureInsertionBoundaries()
	if !known || len(insertions) != 2 || insertions[0] != 1 || insertions[1] != 2 {
		t.Fatalf("insertion boundaries = %#v, want [1 2] (known %t)", insertions, known)
	}
}

func TestVerifyDeduplicatesRepeatedInsertionBoundaryAcrossAdjacentHunks(t *testing.T) {
	adds, deletes := knownTotals(2, 0)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"old\n", "x\ny\nold\n",
		"@@ -0,0 +1 @@\n+x\n@@ -0,0 +2 @@\n+y\n",
		adds, deletes,
	))
	if diagnostic != nil {
		t.Fatalf("Verify() diagnostic = %v", diagnostic)
	}
	insertions, known := result.PureInsertionBoundaries()
	if !known || len(insertions) != 1 || insertions[0] != 0 {
		t.Fatalf("deduplicated insertion boundaries = %#v, want [0] (known %t)", insertions, known)
	}
}

func TestVerifySupportsEOFTransitionsEmptyFilesAndTrailingEmptyLines(t *testing.T) {
	testCases := []struct {
		name        string
		old         string
		head        string
		serialized  string
		adds        int64
		deletes     int64
		boundary    int
		hasBoundary bool
	}{
		{
			name: "empty to nonempty",
			old:  "", head: "x\n", serialized: "@@ -0,0 +1 @@\n+x\n",
			adds: 1, boundary: 0, hasBoundary: true,
		},
		{
			name: "nonempty to empty",
			old:  "x\n", head: "", serialized: "@@ -1 +0,0 @@\n-x\n",
			deletes: 1,
		},
		{
			name: "same payload loses final LF",
			old:  "same\n", head: "same", serialized: "@@ -1 +1 @@\n-same\n+same\n\\ No newline at end of file\n",
			adds: 1, deletes: 1,
		},
		{
			name: "same payload gains final LF",
			old:  "same", head: "same\n", serialized: "@@ -1 +1 @@\n-same\n\\ No newline at end of file\n+same\n",
			adds: 1, deletes: 1,
		},
		{
			name: "multiple trailing empty lines",
			old:  "a\n\n", head: "a\n\n\n", serialized: "@@ -2,0 +3 @@\n+\n",
			adds: 1, boundary: 2, hasBoundary: true,
		},
		{
			name: "untouched unterminated suffix",
			old:  "old\nlast", head: "new\nlast", serialized: "@@ -1 +1 @@\n-old\n+new\n",
			adds: 1, deletes: 1,
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			adds, deletes := knownTotals(test.adds, test.deletes)
			result, diagnostic := patch.Verify(context.Background(), replayInput(test.old, test.head, test.serialized, adds, deletes))
			if diagnostic != nil {
				t.Fatalf("Verify() diagnostic = %v", diagnostic)
			}
			if result.Verification() != domain.PatchLineReconstructionVerified {
				t.Fatalf("Verify() state = %v", result.Verification())
			}
			insertions, known := result.PureInsertionBoundaries()
			if !known {
				t.Fatal("insertion boundaries are unavailable")
			}
			if test.hasBoundary {
				if len(insertions) != 1 || insertions[0] != test.boundary {
					t.Fatalf("insertion boundaries = %#v, want [%d]", insertions, test.boundary)
				}
			} else if len(insertions) != 0 {
				t.Fatalf("insertion boundaries = %#v, want empty", insertions)
			}
		})
	}
}

func TestVerifyPreservesWhitespaceAndUTF8Payloads(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"  α\t \n", "  β\t \n", "@@ -1 +1 @@\n-  α\t \n+  β\t \n", adds, deletes,
	))
	if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
		t.Fatalf("Verify() = %v, %v", result.Verification(), diagnostic)
	}
}

func TestVerifyRejectsUnsupportedEndpointText(t *testing.T) {
	testCases := []struct {
		name string
		data []byte
	}{
		{name: "invalid UTF-8", data: []byte{0xff}},
		{name: "CRLF", data: []byte("text\r\n")},
		{name: "bare CR", data: []byte("text\r")},
		{name: "NUL", data: []byte{'x', 0, 'y'}},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			unsupported := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, test.data)
			result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{Old: unsupported, Head: unsupported})
			assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureUnsupportedEncoding)
		})
	}
}

func TestVerifyEndpointSizeBoundary(t *testing.T) {
	maximum := bytes.Repeat([]byte{'a'}, patch.MaxEndpointBytes)
	eligible := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, maximum)
	result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{Old: eligible, Head: eligible})
	if diagnostic != nil || result.Verification() != domain.PatchIdenticalBytesVerified {
		t.Fatalf("maximum endpoint Verify() = %v, %v", result.Verification(), diagnostic)
	}
	oversized := append(append([]byte(nil), maximum...), 'a')
	tooLarge := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, oversized)
	result, diagnostic = patch.Verify(context.Background(), patch.VerificationInput{Old: tooLarge, Head: tooLarge})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureResourceLimit)
}

func TestVerifyPatchSizeBoundaryAndC16AdmissionEstimate(t *testing.T) {
	header := "@@ -1 +1 @@\n"
	payloadBytes := patch.MaxPatchBytes - len(header) - 4
	oldLength := payloadBytes / 2
	headLength := payloadBytes - oldLength
	oldLine := strings.Repeat("o", oldLength)
	headLine := strings.Repeat("h", headLength)
	serialized := header + "-" + oldLine + "\n+" + headLine + "\n"
	if len(serialized) != patch.MaxPatchBytes {
		t.Fatalf("fixture patch bytes = %d, want %d", len(serialized), patch.MaxPatchBytes)
	}
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{
		Old:       patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, []byte(oldLine+"\n")),
		Head:      patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, []byte(headLine+"\n")),
		Patch:     patch.NewPatchInput(patch.PatchSelected, []byte(serialized)),
		Additions: adds, Deletions: deletes,
	})
	if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
		t.Fatalf("maximum patch Verify() = %v, %v", result.Verification(), diagnostic)
	}
	oversized := patch.NewPatchInput(patch.PatchSelected, make([]byte, patch.MaxPatchBytes+1))
	result, diagnostic = patch.Verify(context.Background(), patch.VerificationInput{
		Old: endpoint("old\n"), Head: endpoint("new\n"), Patch: oversized,
		Additions: adds, Deletions: deletes,
	})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureResourceLimit)

	estimate, ok := patch.ReplayMemoryEstimateBytes(patch.MaxPatchBytes)
	if !ok || estimate < uint64(patch.MaxPatchBytes) {
		t.Fatalf("maximum patch replay memory estimate = %d, valid %t", estimate, ok)
	}
	if _, ok := patch.ReplayMemoryEstimateBytes(patch.MaxPatchBytes + 1); ok {
		t.Fatal("memory estimate accepted a patch larger than the parser cap")
	}
}

func TestVerifyHandlesDenseEmptyLineContent(t *testing.T) {
	const lineCount = 256
	oldLines := make([]string, lineCount)
	headLines := make([]string, lineCount)
	for index := range headLines {
		headLines[index] = fmt.Sprintf("line-%d", index)
	}
	adds, deletes := knownTotals(lineCount, lineCount)
	result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{
		Old:       patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, syntheticFile(oldLines, true)),
		Head:      patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, syntheticFile(headLines, true)),
		Patch:     patch.NewPatchInput(patch.PatchSelected, []byte(wholeFilePatch(oldLines, headLines, true, true))),
		Additions: adds, Deletions: deletes,
	})
	if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
		t.Fatalf("dense empty-line Verify() = %v, %v", result.Verification(), diagnostic)
	}
	removed, known := result.RemovedOldLineIntervals()
	if !known || len(removed) != 1 || removed[0] != (domain.LineRange{Start: 1, End: lineCount}) {
		t.Fatalf("dense empty-line removed intervals = %#v, known %t", removed, known)
	}
}

func TestVerifyRejectsMismatchedAndOverflowingTotals(t *testing.T) {
	adds, deletes := knownTotals(0, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"old\n", "new\n", "@@ -1 +1 @@\n-old\n+new\n", adds, deletes,
	))
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailurePatchMismatch)

	maximum := int64(^uint64(0) >> 1)
	adds, deletes = knownTotals(maximum, maximum)
	result, diagnostic = patch.Verify(context.Background(), replayInput(
		"old\n", "new\n", "@@ -1 +1 @@\n-old\n+new\n", adds, deletes,
	))
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailurePatchMismatch)

	result, diagnostic = patch.Verify(context.Background(), patch.VerificationInput{
		Old: endpoint("old\n"), Head: endpoint("new\n"),
		Patch:     patchInput("@@ -1 +1 @@\n-old\n+new\n"),
		Additions: adds, Deletions: deletes,
		Changes: domain.KnownObservation[int64](0),
	})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureInvalidMetadata)
}

func TestVerifyRejectsNilAndContradictoryInputs(t *testing.T) {
	result, diagnostic := patch.Verify(nil, patch.VerificationInput{Old: endpoint("a"), Head: endpoint("b")})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureInvalidContext)

	missingBytes := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, nil)
	result, diagnostic = patch.Verify(context.Background(), patch.VerificationInput{Old: missingBytes, Head: missingBytes})
	if diagnostic != nil || result.Verification() != domain.PatchIdenticalBytesVerified {
		t.Fatalf("available eligible nil content = %v, %v", result.Verification(), diagnostic)
	}
	removed, removedKnown := result.RemovedOldLineIntervals()
	insertions, insertionsKnown := result.PureInsertionBoundaries()
	if !removedKnown || len(removed) != 0 || !insertionsKnown || len(insertions) != 0 {
		t.Fatalf("available empty facts = %#v (%t), %#v (%t)", removed, removedKnown, insertions, insertionsKnown)
	}

	adds, deletes := knownTotals(1, 1)
	result, diagnostic = patch.Verify(context.Background(), patch.VerificationInput{
		Old: endpoint("old\n"), Head: endpoint("new\n"),
		Patch: patch.NewPatchInput(patch.PatchSelected, nil), Additions: adds, Deletions: deletes,
	})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureInvalidResponse)

	invalidAvailability := patch.NewEndpointInput(patch.EndpointAvailability(255), patch.EndpointEligible, []byte("x"))
	result, diagnostic = patch.Verify(context.Background(), patch.VerificationInput{Old: invalidAvailability, Head: invalidAvailability})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureInvalidResponse)
}

func TestVerifyMapsFailuresToApprovedDomainReasons(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{
		Old: endpoint("old\n"), Head: endpoint("new\n"),
		Patch: patch.NewPatchInput(patch.PatchMissing, nil), Additions: adds, Deletions: deletes,
	})
	if diagnostic == nil || result.Verification() != domain.PatchUnavailable {
		t.Fatalf("missing patch result = %v, %v", result.Verification(), diagnostic)
	}
	if reason, ok := result.Reason(); !ok || reason != domain.ReasonPatchMissing {
		t.Fatalf("missing patch reason = %q, known %t", reason, ok)
	}
	if _, known := result.RemovedOldLineIntervals(); known {
		t.Fatal("missing patch exposed known-empty removal facts")
	}
}

func TestVerifyDomainFailureMappingMatrix(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	valid := replayInput("old\n", "new\n", "@@ -1 +1 @@\n-old\n+new\n", adds, deletes)
	inputWithPatch := func(state patch.PatchInputState, data []byte) patch.VerificationInput {
		input := valid
		input.Patch = patch.NewPatchInput(state, data)
		return input
	}
	unsupportedBytes := []byte{0xff}
	unsupportedEndpoint := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, unsupportedBytes)
	unavailableEndpoint := patch.NewEndpointInput(patch.EndpointUnavailable, patch.EndpointEligibilityUnknown, nil)
	invalidEndpoint := patch.NewEndpointInput(patch.EndpointAvailability(255), patch.EndpointEligible, []byte("old\n"))

	testCases := []struct {
		name         string
		input        patch.VerificationInput
		failure      patch.VerificationFailure
		verification domain.PatchVerification
		reason       domain.Reason
	}{
		{name: "missing patch", input: inputWithPatch(patch.PatchMissing, nil), failure: patch.VerifyFailurePatchMissing, verification: domain.PatchUnavailable, reason: domain.ReasonPatchMissing},
		{name: "unavailable patch", input: inputWithPatch(patch.PatchUnavailable, nil), failure: patch.VerifyFailurePatchUnavailable, verification: domain.PatchUnavailable, reason: domain.ReasonPatchMissing},
		{name: "unknown patch availability", input: inputWithPatch(patch.PatchStateUnknown, nil), failure: patch.VerifyFailurePatchUnavailable, verification: domain.PatchUnavailable, reason: domain.ReasonPatchMissing},
		{name: "malformed patch", input: inputWithPatch(patch.PatchSelected, []byte("@@ invalid @@\n")), failure: patch.VerifyFailurePatchMismatch, verification: domain.PatchFailed, reason: domain.ReasonPatchMismatch},
		{name: "parser unsupported patch format", input: inputWithPatch(patch.PatchSelected, []byte("not a unified patch")), failure: patch.VerifyFailurePatchUnsupported, verification: domain.PatchUnavailable, reason: domain.ReasonInvalidResponse},
		{name: "empty patch", input: inputWithPatch(patch.PatchSelected, make([]byte, 0)), failure: patch.VerifyFailurePatchMismatch, verification: domain.PatchFailed, reason: domain.ReasonPatchMismatch},
		{name: "unsupported patch format", input: inputWithPatch(patch.PatchUnsupported, nil), failure: patch.VerifyFailurePatchUnsupported, verification: domain.PatchUnavailable, reason: domain.ReasonInvalidResponse},
		{name: "conflicted patch", input: inputWithPatch(patch.PatchConflicted, nil), failure: patch.VerifyFailurePatchConflicted, verification: domain.PatchUnavailable, reason: domain.ReasonIdentityConflict},
		{name: "limited patch", input: inputWithPatch(patch.PatchLimited, nil), failure: patch.VerifyFailureResourceLimit, verification: domain.PatchUnavailable, reason: domain.ReasonInvalidResponse},
		{
			name:    "old endpoint coordinate outside file",
			input:   replayInput("old\n", "new\n", "@@ -2 +2 @@\n-old\n+new\n", adds, deletes),
			failure: patch.VerifyFailurePatchMismatch, verification: domain.PatchFailed, reason: domain.ReasonPatchMismatch,
		},
		{
			name:    "new endpoint coordinate outside file",
			input:   replayInput("keep\nold1\nold2\n", "keep\nnew1\n", "@@ -2,2 +2,2 @@\n-old1\n-old2\n+new1\n+new2\n", domain.KnownObservation[int64](2), domain.KnownObservation[int64](2)),
			failure: patch.VerifyFailurePatchMismatch, verification: domain.PatchFailed, reason: domain.ReasonPatchMismatch,
		},
		{
			name:    "unsupported endpoint encoding",
			input:   patch.VerificationInput{Old: unsupportedEndpoint, Head: unsupportedEndpoint},
			failure: patch.VerifyFailureUnsupportedEncoding, verification: domain.PatchUnavailable, reason: domain.ReasonBinaryOrUnsupportedEncoding,
		},
		{
			name:    "unavailable endpoint evidence",
			input:   patch.VerificationInput{Old: unavailableEndpoint, Head: endpoint("new\n")},
			failure: patch.VerifyFailureBaselineUnavailable, verification: domain.PatchUnavailable, reason: domain.ReasonBaselineUnavailable,
		},
		{
			name:    "invalid caller observation",
			input:   patch.VerificationInput{Old: invalidEndpoint, Head: endpoint("new\n")},
			failure: patch.VerifyFailureInvalidResponse, verification: domain.PatchFailed, reason: domain.ReasonInvalidResponse,
		},
		{
			name: "missing additions metadata",
			input: func() patch.VerificationInput {
				input := valid
				input.Additions = domain.Observation[int64]{State: domain.ObservationMissing}
				return input
			}(),
			failure: patch.VerifyFailureMetadataUnavailable, verification: domain.PatchUnavailable, reason: domain.ReasonInvalidResponse,
		},
		{
			name: "null additions metadata",
			input: func() patch.VerificationInput {
				input := valid
				input.Additions = domain.Observation[int64]{State: domain.ObservationNull}
				return input
			}(),
			failure: patch.VerifyFailureMetadataUnavailable, verification: domain.PatchUnavailable, reason: domain.ReasonInvalidResponse,
		},
		{
			name: "unknown additions metadata",
			input: func() patch.VerificationInput {
				input := valid
				input.Additions = domain.Observation[int64]{State: domain.ObservationUnknown}
				return input
			}(),
			failure: patch.VerifyFailureMetadataUnavailable, verification: domain.PatchUnavailable, reason: domain.ReasonInvalidResponse,
		},
		{
			name: "invalid additions metadata",
			input: func() patch.VerificationInput {
				input := valid
				input.Additions = domain.KnownObservation[int64](-1)
				return input
			}(),
			failure: patch.VerifyFailureInvalidMetadata, verification: domain.PatchFailed, reason: domain.ReasonInvalidResponse,
		},
		{
			name: "conflicted additions metadata",
			input: func() patch.VerificationInput {
				input := valid
				input.Additions = domain.Observation[int64]{State: domain.ObservationConflicted}
				return input
			}(),
			failure: patch.VerifyFailureMetadataUnavailable, verification: domain.PatchUnavailable, reason: domain.ReasonInvalidResponse,
		},
		{
			name: "limited additions metadata",
			input: func() patch.VerificationInput {
				input := valid
				input.Additions = domain.Observation[int64]{State: domain.ObservationLimited}
				return input
			}(),
			failure: patch.VerifyFailureMetadataUnavailable, verification: domain.PatchUnavailable, reason: domain.ReasonInvalidResponse,
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			result, diagnostic := patch.Verify(context.Background(), test.input)
			if diagnostic == nil {
				t.Fatalf("Verify() diagnostic = nil, want kind %q", test.failure)
			}
			if diagnostic.Kind() != test.failure {
				t.Fatalf("Verify() diagnostic kind = %q, want %q", diagnostic.Kind(), test.failure)
			}
			if result.Verification() != test.verification {
				t.Fatalf("Verify() state = %v, want %v", result.Verification(), test.verification)
			}
			if reason, known := result.Reason(); !known || reason != test.reason {
				t.Fatalf("Verify() reason = %q, known %t; want %q", reason, known, test.reason)
			}
			assertFailedWithoutFacts(t, result, diagnostic, test.failure)
		})
	}
}

func TestVerifyRejectsWrongContextWithoutVerifiedFacts(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"prefix\nold\n",
		"prefix\nnew\n",
		"@@ -2 +2 @@\n-wrong\n+new\n",
		adds,
		deletes,
	))
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailurePatchMismatch)
}

func TestVerifyRejectsUnboundedCoordinatesBeforeIndexConversion(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"old\n",
		"new\n",
		"@@ -18446744073709551615,1 +18446744073709551615,1 @@\n-old\n+new\n",
		adds,
		deletes,
	))
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailurePatchMismatch)
}

func TestVerifyRequiresKnownAdditionAndDeletionTotals(t *testing.T) {
	adds, deletes := knownTotals(0, 0)
	input := replayInput("old\n", "new\n", "@@ -1 +1 @@\n-old\n+new\n", adds, deletes)
	testCases := []struct {
		name  string
		field patch.MetadataField
		state domain.ObservationState
	}{
		{name: "missing additions", field: patch.MetadataAdditions, state: domain.ObservationMissing},
		{name: "null additions", field: patch.MetadataAdditions, state: domain.ObservationNull},
		{name: "invalid additions", field: patch.MetadataAdditions, state: domain.ObservationInvalid},
		{name: "limited additions", field: patch.MetadataAdditions, state: domain.ObservationLimited},
		{name: "conflicted additions", field: patch.MetadataAdditions, state: domain.ObservationConflicted},
		{name: "unknown deletions", field: patch.MetadataDeletions, state: domain.ObservationUnknown},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			current := input
			observation := domain.Observation[int64]{State: test.state}
			if test.field == patch.MetadataAdditions {
				current.Additions = observation
			} else {
				current.Deletions = observation
			}
			result, diagnostic := patch.Verify(context.Background(), current)
			assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureMetadataUnavailable)
			if diagnostic.MetadataField() != test.field || diagnostic.ObservationState() != test.state {
				t.Fatalf("metadata diagnostic field/state = %q/%v, want %q/%v", diagnostic.MetadataField(), diagnostic.ObservationState(), test.field, test.state)
			}
		})
	}
}

func TestVerifyRejectsNegativeAndContradictoryMetadata(t *testing.T) {
	adds, deletes := knownTotals(-1, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"old\n", "new\n", "@@ -1 +1 @@\n-old\n+new\n", adds, deletes,
	))
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureInvalidMetadata)

	adds, deletes = knownTotals(1, 1)
	result, diagnostic = patch.Verify(context.Background(), patch.VerificationInput{
		Old: endpoint("old\n"), Head: endpoint("new\n"),
		Patch:     patchInput("@@ -1 +1 @@\n-old\n+new\n"),
		Additions: adds, Deletions: deletes,
		Changes: domain.KnownObservation[int64](3),
	})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureInvalidMetadata)
}

func TestVerifyTreatsChangesAsOptionalButValidatesItsStateAndSum(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	base := replayInput("old\n", "new\n", "@@ -1 +1 @@\n-old\n+new\n", adds, deletes)
	for _, observation := range []struct {
		name  string
		value domain.Observation[int64]
	}{
		{name: "unknown", value: domain.Observation[int64]{State: domain.ObservationUnknown}},
		{name: "missing", value: domain.Observation[int64]{State: domain.ObservationMissing}},
		{name: "null", value: domain.Observation[int64]{State: domain.ObservationNull}},
		{name: "valid sum", value: domain.KnownObservation[int64](2)},
	} {
		t.Run(observation.name, func(t *testing.T) {
			input := base
			input.Changes = observation.value
			result, diagnostic := patch.Verify(context.Background(), input)
			if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
				t.Fatalf("Verify() = %v, %v", result.Verification(), diagnostic)
			}
		})
	}
	for _, state := range []domain.ObservationState{
		domain.ObservationInvalid, domain.ObservationLimited, domain.ObservationConflicted,
	} {
		t.Run(fmt.Sprintf("unavailable state %d", state), func(t *testing.T) {
			input := base
			input.Changes = domain.Observation[int64]{State: state}
			result, diagnostic := patch.Verify(context.Background(), input)
			assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureMetadataUnavailable)
		})
	}
}

func TestVerifyRejectsIncompleteReplayAndLeaksNoSourceText(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), replayInput(
		"SECRET_OLD_SOURCE\n",
		"SECRET_HEAD_SOURCE\n",
		"@@ -1 +1 @@\n-SECRET_WRONG_CONTEXT\n+SECRET_HEAD_SOURCE\n",
		adds,
		deletes,
	))
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailurePatchMismatch)
	for _, formatted := range []string{diagnostic.Error(), fmt.Sprintf("%+v", diagnostic), fmt.Sprintf("%#v", diagnostic)} {
		for _, secret := range []string{"SECRET_OLD_SOURCE", "SECRET_HEAD_SOURCE", "SECRET_WRONG_CONTEXT"} {
			if strings.Contains(formatted, secret) {
				t.Fatalf("diagnostic leaked source canary %q: %q", secret, formatted)
			}
		}
	}
}

func TestVerifyDistinguishesAvailableEmptyFileFromUnavailableContent(t *testing.T) {
	empty := endpoint("")
	result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{Old: empty, Head: endpoint("")})
	if diagnostic != nil || result.Verification() != domain.PatchIdenticalBytesVerified {
		t.Fatalf("empty file Verify() = %v, %v", result.Verification(), diagnostic)
	}
	result, diagnostic = patch.Verify(context.Background(), patch.VerificationInput{
		Old:  patch.NewEndpointInput(patch.EndpointUnavailable, patch.EndpointEligibilityUnknown, nil),
		Head: endpoint(""),
	})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureBaselineUnavailable)
}

func TestVerifyAcceptsC12VerifiedEmptyContentRepresentations(t *testing.T) {
	c12Empty, verified := syntheticContentCopy(make([]byte, 0))
	if !verified || c12Empty != nil {
		t.Fatalf("synthetic C12 empty ContentCopy() = %#v, %t; want nil, true", c12Empty, verified)
	}
	nonNilEmpty := make([]byte, 0)
	for _, test := range []struct {
		name string
		old  []byte
		head []byte
	}{
		{name: "both C12 nil empty copies", old: c12Empty, head: c12Empty},
		{name: "both non-nil empty slices", old: nonNilEmpty, head: nonNilEmpty},
		{name: "mixed empty representations", old: c12Empty, head: nonNilEmpty},
	} {
		t.Run(test.name, func(t *testing.T) {
			old := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, test.old)
			head := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, test.head)
			result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{Old: old, Head: head})
			if diagnostic != nil || result.Verification() != domain.PatchIdenticalBytesVerified {
				t.Fatalf("Verify() = %v, %v", result.Verification(), diagnostic)
			}
			removed, removedKnown := result.RemovedOldLineIntervals()
			insertions, insertionsKnown := result.PureInsertionBoundaries()
			if !removedKnown || len(removed) != 0 || !insertionsKnown || len(insertions) != 0 {
				t.Fatalf("empty endpoint facts = %#v (%t), %#v (%t)", removed, removedKnown, insertions, insertionsKnown)
			}
		})
	}
}

func TestVerifyReplaysC12NilEmptyEndpointTransitions(t *testing.T) {
	c12Empty, verified := syntheticContentCopy(nil)
	if !verified || c12Empty != nil {
		t.Fatalf("synthetic C12 empty ContentCopy() = %#v, %t; want nil, true", c12Empty, verified)
	}
	testCases := []struct {
		name           string
		old            patch.EndpointInput
		head           patch.EndpointInput
		serialized     string
		adds           int64
		deletes        int64
		wantRemoved    []domain.LineRange
		wantInsertions []int
	}{
		{
			name: "empty to nonempty",
			old:  patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, c12Empty),
			head: endpoint("x\n"), serialized: "@@ -0,0 +1 @@\n+x\n", adds: 1, wantInsertions: []int{0},
		},
		{
			name:       "nonempty to empty",
			old:        endpoint("x\n"),
			head:       patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, c12Empty),
			serialized: "@@ -1 +0,0 @@\n-x\n", deletes: 1, wantRemoved: []domain.LineRange{{Start: 1, End: 1}},
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			adds, deletes := knownTotals(test.adds, test.deletes)
			input := patch.VerificationInput{
				Old: test.old, Head: test.head,
				Patch: patchInput(test.serialized), Additions: adds, Deletions: deletes,
			}
			result, diagnostic := patch.Verify(context.Background(), input)
			if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
				t.Fatalf("Verify() = %v, %v", result.Verification(), diagnostic)
			}
			removed, removedKnown := result.RemovedOldLineIntervals()
			insertions, insertionsKnown := result.PureInsertionBoundaries()
			if !removedKnown || !insertionsKnown || len(removed) != len(test.wantRemoved) || len(insertions) != len(test.wantInsertions) {
				t.Fatalf("transition facts = %#v (%t), %#v (%t)", removed, removedKnown, insertions, insertionsKnown)
			}
			for index := range removed {
				if removed[index] != test.wantRemoved[index] {
					t.Fatalf("removed intervals = %#v, want %#v", removed, test.wantRemoved)
				}
			}
			for index := range insertions {
				if insertions[index] != test.wantInsertions[index] {
					t.Fatalf("insertion boundaries = %#v, want %#v", insertions, test.wantInsertions)
				}
			}
		})
	}
}

func TestVerifyDoesNotPromoteInvalidEmptyEndpointObservations(t *testing.T) {
	unsupported := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointUnsupportedEncoding, nil)
	conflicted := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointIdentityConflict, nil)
	contradictoryUnavailable := patch.NewEndpointInput(patch.EndpointUnavailable, patch.EndpointEligible, []byte("unexpected\n"))
	unknownEligibility := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligibilityUnknown, nil)
	testCases := []struct {
		name    string
		input   patch.VerificationInput
		failure patch.VerificationFailure
	}{
		{name: "unsupported empty", input: patch.VerificationInput{Old: unsupported, Head: unsupported}, failure: patch.VerifyFailureUnsupportedEncoding},
		{name: "conflicted empty", input: patch.VerificationInput{Old: conflicted, Head: conflicted}, failure: patch.VerifyFailureIdentityConflict},
		{name: "unavailable with nonempty bytes", input: patch.VerificationInput{Old: contradictoryUnavailable, Head: endpoint("unexpected\n")}, failure: patch.VerifyFailureInvalidResponse},
		{name: "unknown eligibility with nil bytes", input: patch.VerificationInput{Old: unknownEligibility, Head: patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, nil)}, failure: patch.VerifyFailureBaselineUnavailable},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			result, diagnostic := patch.Verify(context.Background(), test.input)
			assertFailedWithoutFacts(t, result, diagnostic, test.failure)
		})
	}
}

func TestVerifyEnforcesEligibilityBeforeIdenticalBytesFastPath(t *testing.T) {
	unsupported := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointUnsupportedFileType, []byte("same\n"))
	result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{Old: unsupported, Head: unsupported})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureUnsupportedFileType)

	for _, test := range []struct {
		name        string
		eligibility patch.EndpointEligibility
		failure     patch.VerificationFailure
	}{
		{name: "LFS ambiguity", eligibility: patch.EndpointLFSAmbiguous, failure: patch.VerifyFailureUnsupportedEncoding},
		{name: "identity conflict", eligibility: patch.EndpointIdentityConflict, failure: patch.VerifyFailureIdentityConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			endpoint := patch.NewEndpointInput(patch.EndpointAvailable, test.eligibility, []byte("same\n"))
			result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{Old: endpoint, Head: endpoint})
			assertFailedWithoutFacts(t, result, diagnostic, test.failure)
		})
	}
}

func TestVerifyValidatesEOFMarkersAgainstActualEndpointBytes(t *testing.T) {
	testCases := []struct {
		name        string
		old         string
		head        string
		serialized  string
		additions   int64
		deletions   int64
		wantFailure patch.VerificationFailure
	}{
		{
			name: "old side no final LF",
			old:  "old", head: "new\n", additions: 1, deletions: 1,
			serialized: "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n",
		},
		{
			name: "new side no final LF",
			old:  "old\n", head: "new", additions: 1, deletions: 1,
			serialized: "@@ -1 +1 @@\n-old\n+new\n\\ No newline at end of file\n",
		},
		{
			name: "both sides no final LF",
			old:  "old", head: "new", additions: 1, deletions: 1,
			serialized: "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n\\ No newline at end of file\n",
		},
		{
			name: "context marker applies to both sides",
			old:  "old\nlast", head: "new\nlast", additions: 1, deletions: 1,
			serialized: "@@ -1 +1 @@\n-old\n+new\n@@ -2 +2 @@\n last\n\\ No newline at end of file\n",
		},
		{
			name: "missing required marker",
			old:  "old\n", head: "new", additions: 1, deletions: 1,
			serialized:  "@@ -1 +1 @@\n-old\n+new\n",
			wantFailure: patch.VerifyFailurePatchMismatch,
		},
		{
			name: "marker on nonfinal old line",
			old:  "old\nlast\n", head: "new\nlast\n", additions: 1, deletions: 1,
			serialized:  "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n",
			wantFailure: patch.VerifyFailurePatchMismatch,
		},
		{
			name: "old marker contradicts final LF",
			old:  "old\n", head: "new\n", additions: 1, deletions: 1,
			serialized:  "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n",
			wantFailure: patch.VerifyFailurePatchMismatch,
		},
	}
	for _, test := range testCases {
		t.Run(test.name, func(t *testing.T) {
			adds, deletes := knownTotals(test.additions, test.deletions)
			result, diagnostic := patch.Verify(context.Background(), replayInput(test.old, test.head, test.serialized, adds, deletes))
			if test.wantFailure != "" {
				assertFailedWithoutFacts(t, result, diagnostic, test.wantFailure)
				return
			}
			if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
				t.Fatalf("Verify() = %v, %v", result.Verification(), diagnostic)
			}
		})
	}
}

func TestVerifyRejectsUnavailableAndEmptyPatchForDifferingEndpoints(t *testing.T) {
	adds, deletes := knownTotals(0, 0)
	for _, test := range []struct {
		name  string
		patch patch.PatchInput
		kind  patch.VerificationFailure
	}{
		{name: "missing", patch: patch.NewPatchInput(patch.PatchMissing, nil), kind: patch.VerifyFailurePatchMissing},
		{name: "unavailable", patch: patch.NewPatchInput(patch.PatchUnavailable, nil), kind: patch.VerifyFailurePatchUnavailable},
		{name: "available empty", patch: patch.NewPatchInput(patch.PatchSelected, make([]byte, 0)), kind: patch.VerifyFailurePatchMismatch},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{
				Old: endpoint("old\n"), Head: endpoint("new\n"), Patch: test.patch,
				Additions: adds, Deletions: deletes,
			})
			assertFailedWithoutFacts(t, result, diagnostic, test.kind)
		})
	}
}

func TestVerifyMapsConflictedPatchEvidenceToUnavailableIdentityConflict(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{
		Old: endpoint("old\n"), Head: endpoint("new\n"),
		Patch: patch.NewPatchInput(patch.PatchConflicted, nil), Additions: adds, Deletions: deletes,
	})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailurePatchConflicted)
	if result.Verification() != domain.PatchUnavailable {
		t.Fatalf("conflicted patch result = %v, want unavailable", result.Verification())
	}
	if reason, ok := result.Reason(); !ok || reason != domain.ReasonIdentityConflict {
		t.Fatalf("conflicted patch reason = %q, known %t", reason, ok)
	}
}

func TestVerifyAcceptsSerializationWithoutFinalLF(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	serialized := "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n\\ No newline at end of file"
	result, diagnostic := patch.Verify(context.Background(), replayInput("old", "new", serialized, adds, deletes))
	if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
		t.Fatalf("Verify() without serialization final LF = %v, %v", result.Verification(), diagnostic)
	}
}

func TestVerifyContextCancellationReturnsTypedUnavailableResult(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, diagnostic := patch.Verify(ctx, patch.VerificationInput{Old: endpoint("a\n"), Head: endpoint("b\n")})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureCanceled)
	if result.Verification() != domain.PatchUnavailable {
		t.Fatalf("canceled verification state = %v, want unavailable", result.Verification())
	}
}

func TestVerifyCancellationDuringReplayReturnsNoCandidateFacts(t *testing.T) {
	serialized := "@@ -1 +1 @@\n-old\n+new\n"
	parseContext := &countingContext{}
	if _, err := patch.Parse(parseContext, []byte(serialized)); err != nil {
		t.Fatalf("fixture Parse() error = %v", err)
	}
	// Six checks cover verification start, both short endpoint scans, and the
	// byte-equality probe before Parse. Cancel at the removal payload check.
	cancelAt := 6 + parseContext.calls + 4
	ctx := &countingContext{cancelAt: cancelAt}
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(ctx, replayInput("old\n", "new\n", serialized, adds, deletes))
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureCanceled)
	if ctx.calls != cancelAt {
		t.Fatalf("context checks reached %d, want cancellation during replay at %d", ctx.calls, cancelAt)
	}
}

func TestVerifyCancellationDuringMultibyteEndpointScan(t *testing.T) {
	content := []byte(strings.Repeat("a", 4095) + "α" + strings.Repeat("b", 8192))
	verified := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, content)
	ctx := &countingContext{cancelAt: 3}
	result, diagnostic := patch.Verify(ctx, patch.VerificationInput{Old: verified, Head: verified})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureCanceled)
	if ctx.calls != ctx.cancelAt {
		t.Fatalf("multibyte scan context checks = %d, want cancellation at %d", ctx.calls, ctx.cancelAt)
	}
}

func TestVerifyCancellationDuringLongUnchangedSpan(t *testing.T) {
	prefix := strings.Repeat("unchanged-α", 4096)
	adds, deletes := knownTotals(1, 1)
	input := replayInput(prefix+"\nold\n", prefix+"\nnew\n", "@@ -2 +2 @@\n-old\n+new\n", adds, deletes)
	checks := countSuccessfulVerifyChecks(t, input)
	cancelAt := checks - 8 // Last check while comparing the long unchanged line.
	if cancelAt < 1 {
		t.Fatalf("long unchanged span produced only %d context checks", checks)
	}
	ctx := &countingContext{cancelAt: cancelAt}
	result, diagnostic := patch.Verify(ctx, input)
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureCanceled)
	if ctx.calls != cancelAt {
		t.Fatalf("long unchanged span context checks = %d, want cancellation at %d", ctx.calls, cancelAt)
	}
}

func TestVerifyCancellationAfterReplayBeforeFactConstruction(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	input := replayInput("old\n", "new\n", "@@ -1 +1 @@\n-old\n+new\n", adds, deletes)
	checks := countChecksBeforeFactConstruction(t, input)
	ctx := &countingContext{cancelAt: checks + 1}
	result, diagnostic := patch.Verify(ctx, input)
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureCanceled)
	if ctx.calls != ctx.cancelAt {
		t.Fatalf("pre-construction cancellation checks = %d, want %d", ctx.calls, ctx.cancelAt)
	}
}

func TestVerifyCancellationAfterFactConstructionReturnsNoFacts(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	input := replayInput("old\n", "new\n", "@@ -1 +1 @@\n-old\n+new\n", adds, deletes)
	checks := countChecksBeforeFactConstruction(t, input)
	ctx := &countingContext{cancelAt: checks + 2}
	result, diagnostic := patch.Verify(ctx, input)
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureCanceled)
	if ctx.calls != ctx.cancelAt {
		t.Fatalf("post-construction cancellation checks = %d, want %d", ctx.calls, ctx.cancelAt)
	}
}

func TestVerifyDeadlineDuringIdenticalResultFinalizationReturnsNoFacts(t *testing.T) {
	empty := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, nil)
	ctx := &countingContext{cancelAt: 6, cancelErr: context.DeadlineExceeded}
	result, diagnostic := patch.Verify(ctx, patch.VerificationInput{Old: empty, Head: empty})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureDeadline)
	if ctx.calls != ctx.cancelAt {
		t.Fatalf("identical finalization context checks = %d, want %d", ctx.calls, ctx.cancelAt)
	}
}

func TestVerifyDeadlineReturnsTypedUnavailableResult(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	result, diagnostic := patch.Verify(ctx, patch.VerificationInput{Old: endpoint("a\n"), Head: endpoint("b\n")})
	assertFailedWithoutFacts(t, result, diagnostic, patch.VerifyFailureDeadline)
}

func TestVerifyIndependentWholeFilePatchFixtures(t *testing.T) {
	for oldCount := 0; oldCount <= 4; oldCount++ {
		for headCount := 0; headCount <= 4; headCount++ {
			if oldCount == 0 && headCount == 0 {
				continue
			}
			for _, oldFinalLF := range []bool{false, true} {
				for _, headFinalLF := range []bool{false, true} {
					name := fmt.Sprintf("old=%d/head=%d/oldLF=%t/headLF=%t", oldCount, headCount, oldFinalLF, headFinalLF)
					t.Run(name, func(t *testing.T) {
						oldLines := numberedLines("old", oldCount)
						headLines := numberedLines("head", headCount)
						oldBytes := syntheticFile(oldLines, oldFinalLF)
						headBytes := syntheticFile(headLines, headFinalLF)
						serialized := wholeFilePatch(oldLines, headLines, oldFinalLF, headFinalLF)
						adds, deletes := knownTotals(int64(headCount), int64(oldCount))
						input := patch.VerificationInput{
							Old:       patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, oldBytes),
							Head:      patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, headBytes),
							Patch:     patch.NewPatchInput(patch.PatchSelected, []byte(serialized)),
							Additions: adds, Deletions: deletes,
						}
						result, diagnostic := patch.Verify(context.Background(), input)
						if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
							t.Fatalf("Verify() = %v, %v", result.Verification(), diagnostic)
						}
						removed, known := result.RemovedOldLineIntervals()
						if !known || len(removed) != 1 && oldCount > 0 || oldCount == 0 && len(removed) != 0 {
							t.Fatalf("removed intervals = %#v, known %t", removed, known)
						}
						if oldCount > 0 && removed[0] != (domain.LineRange{Start: 1, End: oldCount}) {
							t.Fatalf("removed interval = %#v, want [1,%d]", removed, oldCount)
						}
						insertions, known := result.PureInsertionBoundaries()
						if !known {
							t.Fatal("insertion boundaries are unavailable")
						}
						if oldCount == 0 && headCount > 0 {
							if len(insertions) != 1 || insertions[0] != 0 {
								t.Fatalf("pure insertion boundaries = %#v, want [0]", insertions)
							}
						} else if len(insertions) != 0 {
							t.Fatalf("replacement/deletion boundaries = %#v, want empty", insertions)
						}
					})
				}
			}
		}
	}
}

func numberedLines(prefix string, count int) []string {
	lines := make([]string, count)
	for index := range lines {
		lines[index] = fmt.Sprintf("%s-%d", prefix, index+1)
	}
	return lines
}

func syntheticFile(lines []string, finalLF bool) []byte {
	if len(lines) == 0 {
		return make([]byte, 0)
	}
	content := strings.Join(lines, "\n")
	if finalLF {
		content += "\n"
	}
	return []byte(content)
}

func wholeFilePatch(oldLines, headLines []string, oldFinalLF, headFinalLF bool) string {
	oldRange := "0,0"
	if len(oldLines) > 0 {
		oldRange = fmt.Sprintf("1,%d", len(oldLines))
	}
	headRange := "0,0"
	if len(headLines) > 0 {
		headRange = fmt.Sprintf("1,%d", len(headLines))
	}
	var builder strings.Builder
	fmt.Fprintf(&builder, "@@ -%s +%s @@\n", oldRange, headRange)
	for index, line := range oldLines {
		builder.WriteByte('-')
		builder.WriteString(line)
		builder.WriteByte('\n')
		if index == len(oldLines)-1 && !oldFinalLF {
			builder.WriteString("\\ No newline at end of file\n")
		}
	}
	for index, line := range headLines {
		builder.WriteByte('+')
		builder.WriteString(line)
		builder.WriteByte('\n')
		if index == len(headLines)-1 && !headFinalLF {
			builder.WriteString("\\ No newline at end of file\n")
		}
	}
	return builder.String()
}

type countingContext struct {
	calls     int
	cancelAt  int
	cancelErr error
}

func (ctx *countingContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (ctx *countingContext) Done() <-chan struct{}       { return nil }
func (ctx *countingContext) Value(any) any               { return nil }
func (ctx *countingContext) Err() error {
	ctx.calls++
	if ctx.cancelAt > 0 && ctx.calls >= ctx.cancelAt {
		if ctx.cancelErr != nil {
			return ctx.cancelErr
		}
		return context.Canceled
	}
	return nil
}

func countSuccessfulVerifyChecks(t *testing.T, input patch.VerificationInput) int {
	t.Helper()
	ctx := &countingContext{}
	result, diagnostic := patch.Verify(ctx, input)
	if diagnostic != nil || !result.HasVerifiedFacts() {
		t.Fatalf("counting Verify() = %v, %v", result.Verification(), diagnostic)
	}
	return ctx.calls
}

func countChecksBeforeFactConstruction(t *testing.T, input patch.VerificationInput) int {
	t.Helper()
	invalid := input
	invalid.Additions = domain.KnownObservation[int64](2)
	ctx := &countingContext{}
	result, diagnostic := patch.Verify(ctx, invalid)
	if diagnostic == nil || diagnostic.Kind() != patch.VerifyFailurePatchMismatch || result.HasVerifiedFacts() {
		t.Fatalf("pre-finalization counting Verify() = %v, %v", result.Verification(), diagnostic)
	}
	return ctx.calls
}

func TestVerifierInputFormattingRedactsBorrowedSourceAndPatch(t *testing.T) {
	adds, deletes := knownTotals(1, 1)
	input := replayInput("SECRET_OLD_SOURCE", "SECRET_HEAD_SOURCE", "SECRET_PATCH", adds, deletes)
	formatted := fmt.Sprintf("%+v %#v %#v %#v", input, input.Old, input.Head, input.Patch)
	for _, secret := range []string{"SECRET_OLD_SOURCE", "SECRET_HEAD_SOURCE", "SECRET_PATCH"} {
		if strings.Contains(formatted, secret) {
			t.Fatalf("formatted verifier input leaked %q: %q", secret, formatted)
		}
	}
}

func TestEndpointInputDoesNotMutateAcquiredContent(t *testing.T) {
	oldContent := []byte("old\n")
	old := patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, oldContent)
	head := endpoint("new\n")
	adds, deletes := knownTotals(1, 1)
	result, diagnostic := patch.Verify(context.Background(), patch.VerificationInput{
		Old: old, Head: head, Patch: patchInput("@@ -1 +1 @@\n-old\n+new\n"), Additions: adds, Deletions: deletes,
	})
	if diagnostic != nil || result.Verification() != domain.PatchLineReconstructionVerified {
		t.Fatalf("Verify() = %v, %v", result.Verification(), diagnostic)
	}
	if string(oldContent) != "old\n" {
		t.Fatalf("Verify() changed borrowed acquisition content to %q", oldContent)
	}
}

func assertFailedWithoutFacts(t *testing.T, result domain.PatchResult, diagnostic *patch.VerificationError, want patch.VerificationFailure) {
	t.Helper()
	if diagnostic == nil || diagnostic.Kind() != want {
		t.Fatalf("Verify() diagnostic = %v, want kind %q", diagnostic, want)
	}
	if result.Verification() == domain.PatchLineReconstructionVerified || result.Verification() == domain.PatchIdenticalBytesVerified || result.HasVerifiedFacts() {
		t.Fatalf("failed verification exposed state/facts: %v", result.Verification())
	}
	if _, known := result.RemovedOldLineIntervals(); known {
		t.Fatal("failed verification exposed removed intervals as known")
	}
	if _, known := result.PureInsertionBoundaries(); known {
		t.Fatal("failed verification exposed insertion boundaries as known")
	}
}
