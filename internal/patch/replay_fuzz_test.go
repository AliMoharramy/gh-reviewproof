package patch_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
)

func FuzzVerifyReplay(f *testing.F) {
	f.Add([]byte("@@ -2 +2 @@\n-old\n+new\n"))
	f.Add([]byte("@@ -2 +2 @@\n-wrong\n+new\n"))
	f.Add([]byte("@@ -2,1 +2,1 @@\n-old\n+new\n"))
	f.Add([]byte("not a unified patch"))
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, serialized []byte) {
		if len(serialized) > patch.MaxPatchBytes {
			t.Skip()
		}
		input := patch.VerificationInput{
			Old:       endpoint("keep\nold\nend\n"),
			Head:      endpoint("keep\nnew\nend\n"),
			Patch:     patch.NewPatchInput(patch.PatchSelected, serialized),
			Additions: domain.KnownObservation[int64](1),
			Deletions: domain.KnownObservation[int64](1),
		}
		first, firstDiagnostic := patch.Verify(context.Background(), input)
		second, secondDiagnostic := patch.Verify(context.Background(), input)
		if first.Verification() != second.Verification() {
			t.Fatalf("nondeterministic verification states: %v and %v", first.Verification(), second.Verification())
		}
		if diagnosticKind(firstDiagnostic) != diagnosticKind(secondDiagnostic) {
			t.Fatalf("nondeterministic diagnostic kinds: %q and %q", diagnosticKind(firstDiagnostic), diagnosticKind(secondDiagnostic))
		}
		if firstDiagnostic != nil {
			assertNoVerifiedFacts(t, first)
			assertNoVerifiedFacts(t, second)
			return
		}
		if first.Verification() != domain.PatchLineReconstructionVerified || !first.HasVerifiedFacts() {
			t.Fatalf("successful fuzz replay state = %v", first.Verification())
		}
		firstRemoved, firstKnown := first.RemovedOldLineIntervals()
		secondRemoved, secondKnown := second.RemovedOldLineIntervals()
		if !firstKnown || !secondKnown || len(firstRemoved) != 1 || firstRemoved[0] != (domain.LineRange{Start: 2, End: 2}) ||
			len(secondRemoved) != 1 || secondRemoved[0] != firstRemoved[0] {
			t.Fatalf("successful replay has unexpected/non-deterministic intervals: %#v and %#v", firstRemoved, secondRemoved)
		}
		firstInsertions, firstKnown := first.PureInsertionBoundaries()
		secondInsertions, secondKnown := second.PureInsertionBoundaries()
		if !firstKnown || !secondKnown || len(firstInsertions) != 0 || len(secondInsertions) != 0 {
			t.Fatalf("replacement produced unexpected insertion facts: %#v and %#v", firstInsertions, secondInsertions)
		}
	})
}

func FuzzVerifyGeneratedWholeFileReplay(f *testing.F) {
	f.Add([]byte{1, 2}, []byte{9}, true, false)
	f.Add([]byte{}, []byte{3, 4}, false, true)
	f.Add([]byte{}, []byte{}, true, true)
	f.Fuzz(func(t *testing.T, oldSeed, headSeed []byte, oldFinalLF, headFinalLF bool) {
		if len(oldSeed) > 8 {
			oldSeed = oldSeed[:8]
		}
		if len(headSeed) > 8 {
			headSeed = headSeed[:8]
		}
		oldLines := generatedLines("old", oldSeed)
		headLines := generatedLines("head", headSeed)
		oldContent := syntheticFile(oldLines, oldFinalLF)
		headContent := syntheticFile(headLines, headFinalLF)
		serialized := wholeFilePatch(oldLines, headLines, oldFinalLF, headFinalLF)
		adds, deletes := knownTotals(int64(len(headLines)), int64(len(oldLines)))
		input := patch.VerificationInput{
			Old:       patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, oldContent),
			Head:      patch.NewEndpointInput(patch.EndpointAvailable, patch.EndpointEligible, headContent),
			Patch:     patch.NewPatchInput(patch.PatchSelected, []byte(serialized)),
			Additions: adds, Deletions: deletes,
		}
		result, diagnostic := patch.Verify(context.Background(), input)
		if diagnostic != nil {
			t.Fatalf("independent whole-file fixture Verify() = %v, %v", result.Verification(), diagnostic)
		}
		removed, removedKnown := result.RemovedOldLineIntervals()
		insertions, insertionsKnown := result.PureInsertionBoundaries()
		if !removedKnown || !insertionsKnown {
			t.Fatal("successful generated fixture has unavailable structural facts")
		}
		if len(oldLines) == 0 && len(headLines) == 0 {
			if result.Verification() != domain.PatchIdenticalBytesVerified || len(removed) != 0 || len(insertions) != 0 {
				t.Fatalf("empty generated fixture facts/state = %v, %#v, %#v", result.Verification(), removed, insertions)
			}
			return
		}
		if result.Verification() != domain.PatchLineReconstructionVerified {
			t.Fatalf("generated fixture state = %v", result.Verification())
		}
		if len(oldLines) == 0 {
			if len(removed) != 0 {
				t.Fatalf("insertion-only fixture removed lines %#v", removed)
			}
		} else if len(removed) != 1 || removed[0] != (domain.LineRange{Start: 1, End: len(oldLines)}) {
			t.Fatalf("generated replacement intervals = %#v", removed)
		}
		if len(oldLines) == 0 && len(headLines) > 0 {
			if len(insertions) != 1 || insertions[0] != 0 {
				t.Fatalf("generated insertion boundaries = %#v, want [0]", insertions)
			}
		} else if len(insertions) != 0 {
			t.Fatalf("generated replacement/deletion boundaries = %#v", insertions)
		}
		for index, interval := range removed {
			if !interval.Valid() || interval.Start < 1 || interval.End > len(oldLines) ||
				index > 0 && (removed[index-1].End >= interval.Start || removed[index-1].End+1 == interval.Start) {
				t.Fatalf("generated removal intervals are not sorted/coalesced/in bounds: %#v", removed)
			}
		}
		for index, boundary := range insertions {
			if boundary < 0 || boundary > len(oldLines) || index > 0 && boundary <= insertions[index-1] {
				t.Fatalf("generated insertion boundaries are not sorted/unique/in bounds: %#v", insertions)
			}
		}
	})
}

func generatedLines(prefix string, seed []byte) []string {
	lines := make([]string, len(seed))
	for index, value := range seed {
		lines[index] = fmt.Sprintf("%s-%d-%02x", prefix, index, value)
	}
	return lines
}

func diagnosticKind(diagnostic *patch.VerificationError) patch.VerificationFailure {
	if diagnostic == nil {
		return ""
	}
	return diagnostic.Kind()
}

func assertNoVerifiedFacts(t *testing.T, result domain.PatchResult) {
	t.Helper()
	if result.HasVerifiedFacts() || result.Verification() == domain.PatchLineReconstructionVerified || result.Verification() == domain.PatchIdenticalBytesVerified {
		t.Fatalf("unsuccessful replay exposed verified state %v", result.Verification())
	}
	if _, known := result.RemovedOldLineIntervals(); known {
		t.Fatal("unsuccessful replay exposed known removal intervals")
	}
	if _, known := result.PureInsertionBoundaries(); known {
		t.Fatal("unsuccessful replay exposed known insertion boundaries")
	}
}
