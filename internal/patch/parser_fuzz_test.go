package patch_test

import (
	"context"
	"errors"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
)

func FuzzParse(f *testing.F) {
	seeds := [][]byte{
		[]byte("@@ -1 +1 @@\n-old\n+new\n"),
		[]byte("@@ -1 +1 @@\n a\n@@ -3 +3 @@\n b\n"),
		[]byte("@@ -0,0 +1 @@\n+first\n"),
		[]byte("@@ -1 +0,0 @@\n-old\n"),
		[]byte("@@ -1 +0,0 @@\n-old\n\\ No newline at end of file\n"),
		[]byte("@@ -broken +1 @@\n-old\n+new\n"),
		[]byte("@@ -1 +2 @@\n-old\n+new\n"),
		[]byte("@@ -1 +1 @@\n-a\n+A\n@@ -5 +6 @@\n-b\n+B\n"),
		[]byte("@@ -18446744073709551616 +1 @@\n-old\n+new\n"),
		[]byte("@@ -1,2 +1,2 @@\n-old\n+new\n"),
		[]byte{0xff, 0xfe},
		[]byte("@@ -1,2 +1,2 @@\n line"),
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > patch.MaxPatchBytes {
			t.Skip()
		}
		first, firstErr := patch.Parse(context.Background(), input)
		second, secondErr := patch.Parse(context.Background(), input)
		if (firstErr == nil) != (secondErr == nil) {
			t.Fatal("identical input produced different parse success states")
		}
		if firstErr != nil {
			if first != nil || second != nil {
				t.Fatal("failed parsing returned a partial syntax result")
			}
			if parseFailureKind(t, firstErr) != parseFailureKind(t, secondErr) ||
				firstErr.Error() != secondErr.Error() {
				t.Fatal("identical input produced different sanitized failures")
			}
			return
		}
		if secondErr != nil || first == nil || second == nil {
			t.Fatal("successful parse returned inconsistent syntax results")
		}
		assertFuzzSyntax(t, first)
		assertFuzzSyntax(t, second)
		if summarizeParsed(t, first) != summarizeParsed(t, second) {
			t.Fatal("identical input produced nondeterministic parsed syntax")
		}
	})
}

func parseFailureKind(t *testing.T, err error) patch.FailureKind {
	t.Helper()
	var parseErr *patch.ParseError
	if !errors.As(err, &parseErr) {
		t.Fatalf("Parse() error type = %T, want *patch.ParseError", err)
	}
	return parseErr.Kind()
}

func assertFuzzSyntax(t *testing.T, parsed *patch.ParsedPatch) {
	t.Helper()
	if parsed.HunkCount() == 0 {
		t.Fatal("successful parse has no hunks")
	}
	var previousOldEnd, previousNewEnd uint64
	var oldEOF, newEOF bool
	var oldEOFBoundary, newEOFBoundary uint64
	for hunkIndex := 0; hunkIndex < parsed.HunkCount(); hunkIndex++ {
		hunk, ok := parsed.HunkAt(hunkIndex)
		if !ok || !hunk.Valid() {
			t.Fatalf("HunkAt(%d) returned invalid syntax", hunkIndex)
		}
		oldRange, newRange := hunk.OldRange(), hunk.NewRange()
		oldBefore, oldBeforeOK := oldRange.BeforeLines()
		oldEnd, oldEndOK := oldRange.EndBoundary()
		newBefore, newBeforeOK := newRange.BeforeLines()
		newEnd, newEndOK := newRange.EndBoundary()
		if !oldBeforeOK || !oldEndOK || !newBeforeOK || !newEndOK ||
			oldRange.Count() == 0 && newRange.Count() == 0 {
			t.Fatalf("hunk %d has invalid coordinate arithmetic", hunkIndex)
		}
		if oldBefore < previousOldEnd || newBefore < previousNewEnd {
			t.Fatalf("hunk %d regresses a validated side range", hunkIndex)
		}
		if oldBefore-previousOldEnd != newBefore-previousNewEnd {
			t.Fatalf("hunk %d has unequal untouched old/new spans", hunkIndex)
		}
		if oldEOF && (oldRange.Count() != 0 || oldBefore != oldEOFBoundary) {
			t.Fatalf("hunk %d contradicts the old EOF observation", hunkIndex)
		}
		if newEOF && (newRange.Count() != 0 || newBefore != newEOFBoundary) {
			t.Fatalf("hunk %d contradicts the new EOF observation", hunkIndex)
		}
		previousOldEnd, previousNewEnd = oldEnd, newEnd
		oldConsumed, newConsumed := uint64(0), uint64(0)
		if hunk.OperationCount() == 0 {
			t.Fatalf("hunk %d has no operations", hunkIndex)
		}
		for operationIndex := 0; operationIndex < hunk.OperationCount(); operationIndex++ {
			operation, ok := hunk.OperationAt(operationIndex)
			if !ok || !operation.Valid() {
				t.Fatalf("hunk %d operation %d is invalid", hunkIndex, operationIndex)
			}
			if _, ok := operation.Payload(); !ok {
				t.Fatalf("hunk %d operation %d has no payload observation", hunkIndex, operationIndex)
			}
			consumesOld, consumesNew := false, false
			switch operation.Kind() {
			case patch.OperationContext:
				consumesOld, consumesNew = true, true
			case patch.OperationRemoval:
				consumesOld = true
			case patch.OperationAddition:
				consumesNew = true
			default:
				t.Fatalf("hunk %d operation %d has an unknown kind", hunkIndex, operationIndex)
			}
			if consumesOld {
				if oldEOF || oldConsumed >= oldRange.Count() {
					t.Fatalf("hunk %d consumes an invalid old-side line", hunkIndex)
				}
				oldConsumed++
			}
			if consumesNew {
				if newEOF || newConsumed >= newRange.Count() {
					t.Fatalf("hunk %d consumes an invalid new-side line", hunkIndex)
				}
				newConsumed++
			}
			if operation.MarksOldEOF() {
				if !consumesOld || oldEOF {
					t.Fatalf("hunk %d has an invalid old-side EOF marker", hunkIndex)
				}
				oldEOF = true
				oldEOFBoundary = oldBefore + oldConsumed
			}
			if operation.MarksNewEOF() {
				if !consumesNew || newEOF {
					t.Fatalf("hunk %d has an invalid new-side EOF marker", hunkIndex)
				}
				newEOF = true
				newEOFBoundary = newBefore + newConsumed
			}
		}
		if oldConsumed != oldRange.Count() || newConsumed != newRange.Count() {
			t.Fatalf("hunk %d consumed (%d,%d), declared (%d,%d)",
				hunkIndex, oldConsumed, newConsumed, oldRange.Count(), newRange.Count())
		}
	}
}
