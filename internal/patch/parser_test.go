package patch_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
)

type wantedRange struct {
	start    uint64
	count    uint64
	explicit bool
}

type wantedOperation struct {
	kind    patch.OperationKind
	payload string
	oldEOF  bool
	newEOF  bool
}

type wantedHunk struct {
	old        wantedRange
	new        wantedRange
	operations []wantedOperation
}

func TestParseValidHunks(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
		want  []wantedHunk
	}{
		{
			name:  "single hunk with default counts",
			input: []byte("@@ -1 +1 @@\n line\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 1},
				new: wantedRange{start: 1, count: 1},
				operations: []wantedOperation{
					{kind: patch.OperationContext, payload: "line"},
				},
			}},
		},
		{
			name:  "explicit counts",
			input: []byte("@@ -1,2 +1,3 @@\n same\n-old\n+new\n+extra"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 2, explicit: true},
				new: wantedRange{start: 1, count: 3, explicit: true},
				operations: []wantedOperation{
					{kind: patch.OperationContext, payload: "same"},
					{kind: patch.OperationRemoval, payload: "old"},
					{kind: patch.OperationAddition, payload: "new"},
					{kind: patch.OperationAddition, payload: "extra"},
				},
			}},
		},
		{
			name:  "context-only hunk",
			input: []byte("@@ -3,2 +3,2 @@\n first\n second\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 3, count: 2, explicit: true},
				new: wantedRange{start: 3, count: 2, explicit: true},
				operations: []wantedOperation{
					{kind: patch.OperationContext, payload: "first"},
					{kind: patch.OperationContext, payload: "second"},
				},
			}},
		},
		{
			name:  "replacement",
			input: []byte("@@ -4 +4 @@\n-old\n+new\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 4, count: 1},
				new: wantedRange{start: 4, count: 1},
				operations: []wantedOperation{
					{kind: patch.OperationRemoval, payload: "old"},
					{kind: patch.OperationAddition, payload: "new"},
				},
			}},
		},
		{
			name:  "insertion at beginning",
			input: []byte("@@ -0,0 +1 @@\n+first\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 0, count: 0, explicit: true},
				new: wantedRange{start: 1, count: 1},
				operations: []wantedOperation{
					{kind: patch.OperationAddition, payload: "first"},
				},
			}},
		},
		{
			name:  "insertion between lines",
			input: []byte("@@ -2,0 +3,1 @@\n+middle"),
			want: []wantedHunk{{
				old: wantedRange{start: 2, count: 0, explicit: true},
				new: wantedRange{start: 3, count: 1, explicit: true},
				operations: []wantedOperation{
					{kind: patch.OperationAddition, payload: "middle"},
				},
			}},
		},
		{
			name:  "insertion at end",
			input: []byte("@@ -5,0 +6,1 @@\n+last\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 5, count: 0, explicit: true},
				new: wantedRange{start: 6, count: 1, explicit: true},
				operations: []wantedOperation{
					{kind: patch.OperationAddition, payload: "last"},
				},
			}},
		},
		{
			name:  "deletion with zero new count",
			input: []byte("@@ -1,1 +0,0 @@\n-gone\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 1, explicit: true},
				new: wantedRange{start: 0, count: 0, explicit: true},
				operations: []wantedOperation{
					{kind: patch.OperationRemoval, payload: "gone"},
				},
			}},
		},
		{
			name:  "multiple ordered non-overlapping hunks",
			input: []byte("@@ -1 +1 @@\n-one\n+ONE\n@@ -5 +5 @@ later section\n-five\n+FIVE"),
			want: []wantedHunk{
				{
					old: wantedRange{start: 1, count: 1},
					new: wantedRange{start: 1, count: 1},
					operations: []wantedOperation{
						{kind: patch.OperationRemoval, payload: "one"},
						{kind: patch.OperationAddition, payload: "ONE"},
					},
				},
				{
					old: wantedRange{start: 5, count: 1},
					new: wantedRange{start: 5, count: 1},
					operations: []wantedOperation{
						{kind: patch.OperationRemoval, payload: "five"},
						{kind: patch.OperationAddition, payload: "FIVE"},
					},
				},
			},
		},
		{
			name:  "adjacent hunks",
			input: []byte("@@ -1 +1 @@\n-a\n+A\n@@ -2 +2 @@\n-b\n+B"),
			want: []wantedHunk{
				{
					old: wantedRange{start: 1, count: 1},
					new: wantedRange{start: 1, count: 1},
					operations: []wantedOperation{
						{kind: patch.OperationRemoval, payload: "a"},
						{kind: patch.OperationAddition, payload: "A"},
					},
				},
				{
					old: wantedRange{start: 2, count: 1},
					new: wantedRange{start: 2, count: 1},
					operations: []wantedOperation{
						{kind: patch.OperationRemoval, payload: "b"},
						{kind: patch.OperationAddition, payload: "B"},
					},
				},
			},
		},
		{
			name:  "empty context payload",
			input: []byte("@@ -1 +1 @@\n \n"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 1},
				new: wantedRange{start: 1, count: 1},
				operations: []wantedOperation{
					{kind: patch.OperationContext, payload: ""},
				},
			}},
		},
		{
			name:  "empty added payload",
			input: []byte("@@ -0,0 +1 @@\n+\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 0, count: 0, explicit: true},
				new: wantedRange{start: 1, count: 1},
				operations: []wantedOperation{
					{kind: patch.OperationAddition, payload: ""},
				},
			}},
		},
		{
			name:  "empty removed payload",
			input: []byte("@@ -1 +0,0 @@\n-\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 1},
				new: wantedRange{start: 0, count: 0, explicit: true},
				operations: []wantedOperation{
					{kind: patch.OperationRemoval, payload: ""},
				},
			}},
		},
		{
			name:  "significant whitespace and tabs",
			input: []byte("@@ -1,2 +1,2 @@\n  leading and trailing  \n-\told \t\n+\tnew \t"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 2, explicit: true},
				new: wantedRange{start: 1, count: 2, explicit: true},
				operations: []wantedOperation{
					{kind: patch.OperationContext, payload: " leading and trailing  "},
					{kind: patch.OperationRemoval, payload: "\told \t"},
					{kind: patch.OperationAddition, payload: "\tnew \t"},
				},
			}},
		},
		{
			name:  "unicode payload",
			input: []byte("@@ -1 +1 @@\n-旧い\n+Καλημέρα 🌿"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 1},
				new: wantedRange{start: 1, count: 1},
				operations: []wantedOperation{
					{kind: patch.OperationRemoval, payload: "旧い"},
					{kind: patch.OperationAddition, payload: "Καλημέρα 🌿"},
				},
			}},
		},
		{
			name:  "payload may begin with patch punctuation",
			input: []byte("@@ -1,2 +1,2 @@\n @@context\n--minus\n++plus\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 2, explicit: true},
				new: wantedRange{start: 1, count: 2, explicit: true},
				operations: []wantedOperation{
					{kind: patch.OperationContext, payload: "@@context"},
					{kind: patch.OperationRemoval, payload: "-minus"},
					{kind: patch.OperationAddition, payload: "+plus"},
				},
			}},
		},
		{
			name:  "body content may resemble file headers",
			input: []byte("@@ -1 +1 @@\n--- a.go\n+++ b.go\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 1},
				new: wantedRange{start: 1, count: 1},
				operations: []wantedOperation{
					{kind: patch.OperationRemoval, payload: "-- a.go"},
					{kind: patch.OperationAddition, payload: "++ b.go"},
				},
			}},
		},
		{
			name:  "optional section heading is metadata",
			input: []byte("@@ -1 +1 @@ func main() { inert section }\n line"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 1},
				new: wantedRange{start: 1, count: 1},
				operations: []wantedOperation{
					{kind: patch.OperationContext, payload: "line"},
				},
			}},
		},
		{
			name:  "final serialization LF does not change parsed operations",
			input: []byte("@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n\\ No newline at end of file"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 1},
				new: wantedRange{start: 1, count: 1},
				operations: []wantedOperation{
					{kind: patch.OperationRemoval, payload: "old", oldEOF: true},
					{kind: patch.OperationAddition, payload: "new", newEOF: true},
				},
			}},
		},
		{
			name:  "opposite-side operation after EOF observation",
			input: []byte("@@ -1,1 +1,1 @@\n-old\n\\ No newline at end of file\n+new\n"),
			want: []wantedHunk{{
				old: wantedRange{start: 1, count: 1, explicit: true},
				new: wantedRange{start: 1, count: 1, explicit: true},
				operations: []wantedOperation{
					{kind: patch.OperationRemoval, payload: "old", oldEOF: true},
					{kind: patch.OperationAddition, payload: "new"},
				},
			}},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertParsed(t, test.input, test.want)
		})
	}
}

func TestParseEOFMarkers(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []wantedOperation
	}{
		{
			name:  "removal marks old side",
			input: "@@ -1 +0,0 @@\n-old\n\\ No newline at end of file",
			want:  []wantedOperation{{kind: patch.OperationRemoval, payload: "old", oldEOF: true}},
		},
		{
			name:  "addition marks new side",
			input: "@@ -0,0 +1 @@\n+new\n\\ No newline at end of file",
			want:  []wantedOperation{{kind: patch.OperationAddition, payload: "new", newEOF: true}},
		},
		{
			name:  "context marks both sides",
			input: "@@ -1 +1 @@\n line\n\\ No newline at end of file",
			want:  []wantedOperation{{kind: patch.OperationContext, payload: "line", oldEOF: true, newEOF: true}},
		},
		{
			name:  "replacement marks old and new independently",
			input: "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n\\ No newline at end of file",
			want: []wantedOperation{
				{kind: patch.OperationRemoval, payload: "old", oldEOF: true},
				{kind: patch.OperationAddition, payload: "new", newEOF: true},
			},
		},
		{
			name:  "old EOF does not reject later new-side addition",
			input: "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new",
			want: []wantedOperation{
				{kind: patch.OperationRemoval, payload: "old", oldEOF: true},
				{kind: patch.OperationAddition, payload: "new"},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := patch.Parse(context.Background(), []byte(test.input))
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if got == nil || got.HunkCount() != 1 {
				t.Fatalf("Parse() returned an invalid patch: %#v", got)
			}
			hunk, ok := got.HunkAt(0)
			if !ok {
				t.Fatal("HunkAt(0) returned false")
			}
			assertOperations(t, hunk, test.want)
		})
	}

	withFinalLF := "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n\\ No newline at end of file\n"
	withoutFinalLF := strings.TrimSuffix(withFinalLF, "\n")
	first, err := patch.Parse(context.Background(), []byte(withFinalLF))
	if err != nil {
		t.Fatalf("Parse(with final serialization LF) error = %v", err)
	}
	second, err := patch.Parse(context.Background(), []byte(withoutFinalLF))
	if err != nil {
		t.Fatalf("Parse(without final serialization LF) error = %v", err)
	}
	firstHunk, _ := first.HunkAt(0)
	secondHunk, _ := second.HunkAt(0)
	if firstHunk.OperationCount() != secondHunk.OperationCount() {
		t.Fatal("serialization terminator changed the number of body operations")
	}
	assertOperations(t, firstHunk, []wantedOperation{
		{kind: patch.OperationRemoval, payload: "old", oldEOF: true},
		{kind: patch.OperationAddition, payload: "new", newEOF: true},
	})
	assertOperations(t, secondHunk, []wantedOperation{
		{kind: patch.OperationRemoval, payload: "old", oldEOF: true},
		{kind: patch.OperationAddition, payload: "new", newEOF: true},
	})
}

func TestParseRequiresEqualUntouchedCoordinateGaps(t *testing.T) {
	valid := []struct {
		name  string
		input []byte
		want  []wantedHunk
	}{
		{
			name:  "matching nonzero leading boundaries",
			input: []byte("@@ -4 +4 @@\n-old\n+new\n"),
			want: []wantedHunk{{
				old:        wantedRange{start: 4, count: 1},
				new:        wantedRange{start: 4, count: 1},
				operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "old"}, {kind: patch.OperationAddition, payload: "new"}},
			}},
		},
		{
			name: "position shift after insertion",
			input: []byte("@@ -0,0 +1 @@\n+first\n" +
				"@@ -2 +3 @@\n-old\n+new\n"),
			want: []wantedHunk{
				{
					old:        wantedRange{start: 0, count: 0, explicit: true},
					new:        wantedRange{start: 1, count: 1},
					operations: []wantedOperation{{kind: patch.OperationAddition, payload: "first"}},
				},
				{
					old:        wantedRange{start: 2, count: 1},
					new:        wantedRange{start: 3, count: 1},
					operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "old"}, {kind: patch.OperationAddition, payload: "new"}},
				},
			},
		},
		{
			name: "position shift after deletion",
			input: []byte("@@ -1 +0,0 @@\n-gone\n" +
				"@@ -3 +2 @@\n-old\n+new\n"),
			want: []wantedHunk{
				{
					old:        wantedRange{start: 1, count: 1},
					new:        wantedRange{start: 0, count: 0, explicit: true},
					operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "gone"}},
				},
				{
					old:        wantedRange{start: 3, count: 1},
					new:        wantedRange{start: 2, count: 1},
					operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "old"}, {kind: patch.OperationAddition, payload: "new"}},
				},
			},
		},
		{
			name: "positive cumulative edit displacement",
			input: []byte("@@ -0,0 +1 @@\n+first\n" +
				"@@ -2,0 +4,1 @@\n+middle\n" +
				"@@ -4 +6 @@\n-old\n+new\n"),
			want: []wantedHunk{
				{
					old:        wantedRange{start: 0, count: 0, explicit: true},
					new:        wantedRange{start: 1, count: 1},
					operations: []wantedOperation{{kind: patch.OperationAddition, payload: "first"}},
				},
				{
					old:        wantedRange{start: 2, count: 0, explicit: true},
					new:        wantedRange{start: 4, count: 1, explicit: true},
					operations: []wantedOperation{{kind: patch.OperationAddition, payload: "middle"}},
				},
				{
					old:        wantedRange{start: 4, count: 1},
					new:        wantedRange{start: 6, count: 1},
					operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "old"}, {kind: patch.OperationAddition, payload: "new"}},
				},
			},
		},
		{
			name: "negative cumulative edit displacement",
			input: []byte("@@ -1 +0,0 @@\n-one\n" +
				"@@ -3 +1,0 @@\n-two\n" +
				"@@ -5 +3 @@\n-old\n+new\n"),
			want: []wantedHunk{
				{
					old:        wantedRange{start: 1, count: 1},
					new:        wantedRange{start: 0, count: 0, explicit: true},
					operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "one"}},
				},
				{
					old:        wantedRange{start: 3, count: 1},
					new:        wantedRange{start: 1, count: 0, explicit: true},
					operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "two"}},
				},
				{
					old:        wantedRange{start: 5, count: 1},
					new:        wantedRange{start: 3, count: 1},
					operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "old"}, {kind: patch.OperationAddition, payload: "new"}},
				},
			},
		},
		{
			name: "multiple insertion hunks at one old boundary",
			input: []byte("@@ -2,0 +3,1 @@\n+first\n" +
				"@@ -2,0 +4,1 @@\n+second\n"),
			want: []wantedHunk{
				{
					old:        wantedRange{start: 2, count: 0, explicit: true},
					new:        wantedRange{start: 3, count: 1, explicit: true},
					operations: []wantedOperation{{kind: patch.OperationAddition, payload: "first"}},
				},
				{
					old:        wantedRange{start: 2, count: 0, explicit: true},
					new:        wantedRange{start: 4, count: 1, explicit: true},
					operations: []wantedOperation{{kind: patch.OperationAddition, payload: "second"}},
				},
			},
		},
		{
			name:  "adjacent hunks",
			input: []byte("@@ -1 +1 @@\n-a\n+A\n@@ -2 +2 @@\n-b\n+B"),
			want: []wantedHunk{
				{old: wantedRange{start: 1, count: 1}, new: wantedRange{start: 1, count: 1}, operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "a"}, {kind: patch.OperationAddition, payload: "A"}}},
				{old: wantedRange{start: 2, count: 1}, new: wantedRange{start: 2, count: 1}, operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "b"}, {kind: patch.OperationAddition, payload: "B"}}},
			},
		},
		{
			name:  "equal leading boundaries at uint64 limit",
			input: []byte("@@ -18446744073709551615 +18446744073709551615 @@\n-old\n+new\n"),
			want: []wantedHunk{{
				old:        wantedRange{start: ^uint64(0), count: 1},
				new:        wantedRange{start: ^uint64(0), count: 1},
				operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "old"}, {kind: patch.OperationAddition, payload: "new"}},
			}},
		},
		{
			name: "EOF-marked replacement split across hunks",
			input: []byte("@@ -1 +0,0 @@\n-old\n\\ No newline at end of file\n" +
				"@@ -1,0 +1 @@\n+new\n\\ No newline at end of file\n"),
			want: []wantedHunk{
				{
					old:        wantedRange{start: 1, count: 1},
					new:        wantedRange{start: 0, count: 0, explicit: true},
					operations: []wantedOperation{{kind: patch.OperationRemoval, payload: "old", oldEOF: true}},
				},
				{
					old:        wantedRange{start: 1, count: 0, explicit: true},
					new:        wantedRange{start: 1, count: 1},
					operations: []wantedOperation{{kind: patch.OperationAddition, payload: "new", newEOF: true}},
				},
			},
		},
	}
	for _, test := range valid {
		t.Run(test.name, func(t *testing.T) {
			assertParsed(t, test.input, test.want)
		})
	}

	invalid := []struct {
		name  string
		input string
	}{
		{name: "unexplained positive new-side first-hunk offset", input: "@@ -1 +2 @@\n-old\n+new\n"},
		{name: "unexplained positive old-side first-hunk offset", input: "@@ -2 +1 @@\n-old\n+new\n"},
		{name: "unequal untouched spans between hunks", input: "@@ -1 +1 @@\n-a\n+A\n@@ -5 +6 @@\n-b\n+B\n"},
		{name: "unequal leading gap near uint64 limit", input: "@@ -18446744073709551615 +18446744073709551614 @@\n-old\n+new\n"},
	}
	for _, test := range invalid {
		t.Run(test.name, func(t *testing.T) {
			assertFailure(t, []byte(test.input), patch.FailureMalformed)
		})
	}
}

func TestParseRejectsInvalidHeadersAndCoordinates(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "missing opening delimiter", input: "@ -1 +1 @@\n-a\n+A\n"},
		{name: "missing closing delimiter", input: "@@ -1 +1\n-a\n+A\n"},
		{name: "missing old range prefix", input: "@@ 1 +1 @@\n-a\n+A\n"},
		{name: "missing new range prefix", input: "@@ -1 1 @@\n-a\n+A\n"},
		{name: "missing old coordinate", input: "@@ - +1 @@\n-a\n+A\n"},
		{name: "missing new coordinate", input: "@@ -1 + @@\n-a\n+A\n"},
		{name: "missing explicit old count", input: "@@ -1, +1 @@\n-a\n+A\n"},
		{name: "missing explicit new count", input: "@@ -1 +1, @@\n-a\n+A\n"},
		{name: "non-decimal old coordinate", input: "@@ -1x +1 @@\n-a\n+A\n"},
		{name: "non-decimal count", input: "@@ -1,2x +1 @@\n-a\n+A\n"},
		{name: "negative old coordinate", input: "@@ --1 +1 @@\n-a\n+A\n"},
		{name: "negative new coordinate", input: "@@ -1 +-1 @@\n-a\n+A\n"},
		{name: "unexpected sign", input: "@@ -+1 +1 @@\n-a\n+A\n"},
		{name: "nonempty old range starts at zero", input: "@@ -0,1 +1 @@\n-a\n+A\n"},
		{name: "nonempty new range starts at zero", input: "@@ -1 +0,1 @@\n-a\n+A\n"},
		{name: "old coordinate overflows uint64", input: "@@ -18446744073709551616 +1 @@\n-a\n+A\n"},
		{name: "new count overflows uint64", input: "@@ -1 +1,18446744073709551616 @@\n-a\n+A\n"},
		{name: "old exclusive end overflows", input: "@@ -18446744073709551615,2 +1 @@\n-a\n+A\n"},
		{name: "new exclusive end overflows", input: "@@ -1 +18446744073709551615,2 @@\n-a\n+A\n"},
		{name: "old ranges overlap", input: "@@ -1,2 +1,2 @@\n a\n b\n@@ -2 +3 @@\n c\n"},
		{name: "new ranges overlap", input: "@@ -1 +1,2 @@\n a\n+b\n@@ -2 +2 @@\n b\n"},
		{name: "old ranges regress", input: "@@ -3 +3 @@\n a\n@@ -1 +4 @@\n b\n"},
		{name: "new ranges regress", input: "@@ -1 +3 @@\n a\n@@ -2 +1 @@\n b\n"},
		{name: "both sides have zero count", input: "@@ -0,0 +0,0 @@\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertFailure(t, []byte(test.input), patch.FailureMalformed)
		})
	}
}

func TestParseAllowsOnlyOppositeSideOperationsAfterEOF(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
		want  []wantedHunk
	}{
		{
			name: "new-side insertion after old EOF",
			input: []byte("@@ -1 +0,0 @@\n-old\n\\ No newline at end of file\n" +
				"@@ -1,0 +1 @@\n+new\n"),
			want: []wantedHunk{
				{
					old: wantedRange{start: 1, count: 1},
					new: wantedRange{start: 0, count: 0, explicit: true},
					operations: []wantedOperation{
						{kind: patch.OperationRemoval, payload: "old", oldEOF: true},
					},
				},
				{
					old: wantedRange{start: 1, count: 0, explicit: true},
					new: wantedRange{start: 1, count: 1},
					operations: []wantedOperation{
						{kind: patch.OperationAddition, payload: "new"},
					},
				},
			},
		},
		{
			name: "old-side deletion after new EOF",
			input: []byte("@@ -0,0 +1 @@\n+new\n\\ No newline at end of file\n" +
				"@@ -1 +1,0 @@\n-old\n"),
			want: []wantedHunk{
				{
					old: wantedRange{start: 0, count: 0, explicit: true},
					new: wantedRange{start: 1, count: 1},
					operations: []wantedOperation{
						{kind: patch.OperationAddition, payload: "new", newEOF: true},
					},
				},
				{
					old: wantedRange{start: 1, count: 1},
					new: wantedRange{start: 1, count: 0, explicit: true},
					operations: []wantedOperation{
						{kind: patch.OperationRemoval, payload: "old"},
					},
				},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertParsed(t, test.input, test.want)
		})
	}
}

func TestParseRejectsMalformedBodiesAndUnsupportedFormats(t *testing.T) {
	tests := []struct {
		name string
		text string
		kind patch.FailureKind
	}{
		{name: "under-consumed counts", text: "@@ -1,2 +1,2 @@\n-old\n+new\n", kind: patch.FailureMalformed},
		{name: "over-consumed counts", text: "@@ -1 +1 @@\n-old\n+new\n+extra\n", kind: patch.FailureMalformed},
		{name: "missing body", text: "@@ -1 +1 @@\n", kind: patch.FailureMalformed},
		{name: "unexpected operation prefix", text: "@@ -1 +1 @@\nxline\n", kind: patch.FailureMalformed},
		{name: "missing context prefix", text: "@@ -1 +1 @@\nline\n", kind: patch.FailureMalformed},
		{name: "premature next hunk header", text: "@@ -1,2 +1,2 @@\n@@ -3 +3 @@\n line\n", kind: patch.FailureMalformed},
		{name: "bare blank trailing record", text: "@@ -1 +1 @@\n line\n\n", kind: patch.FailureMalformed},
		{name: "truncated final hunk", text: "@@ -1,2 +1,2 @@\n line", kind: patch.FailureMalformed},
		{name: "malformed trailing input after valid hunk", text: "@@ -1 +1 @@\n line\nprose\n", kind: patch.FailureUnsupported},
		{name: "prose before hunk", text: "changed file follows\n@@ -1 +1 @@\n line\n", kind: patch.FailureUnsupported},
		{name: "full multi-file envelope", text: "diff --git a/a.go b/a.go\nindex 123..456 100644\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n", kind: patch.FailureUnsupported},
		{name: "file headers after hunk", text: "@@ -1 +1 @@\n-old\n+new\n--- a/a.go\n+++ b/a.go\n", kind: patch.FailureUnsupported},
		{name: "combined merge diff", text: "@@@ -1,1 -1,1 +1,1 @@@\n line\n", kind: patch.FailureUnsupported},
		{name: "binary patch", text: "GIT binary patch\nliteral 12\n", kind: patch.FailureUnsupported},
		{name: "unexpected metadata", text: "index 123..456 100644\n@@ -1 +1 @@\n-old\n+new\n", kind: patch.FailureUnsupported},
		{name: "malformed hunk header after valid hunk", text: "@@ -1 +1 @@\n line\n@@ -2 +2\n line\n", kind: patch.FailureMalformed},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertFailure(t, []byte(test.text), test.kind)
		})
	}
}

func TestParseRejectsInvalidEOFMarkers(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "marker without preceding operation", input: "@@ -1 +1 @@\n\\ No newline at end of file\n line\n"},
		{name: "duplicate marker", input: "@@ -1 +0,0 @@\n-old\n\\ No newline at end of file\n\\ No newline at end of file\n"},
		{name: "malformed marker", input: "@@ -1 +0,0 @@\n-old\n\\ No newline at end of file \n"},
		{name: "empty added line cannot be unterminated", input: "@@ -0,0 +1 @@\n+\n\\ No newline at end of file"},
		{name: "empty removed line cannot be unterminated", input: "@@ -1 +0,0 @@\n-\n\\ No newline at end of file"},
		{name: "empty context line cannot be unterminated", input: "@@ -1 +1 @@\n \n\\ No newline at end of file"},
		{name: "same-side operation after EOF in hunk", input: "@@ -1,2 +0,0 @@\n-first\n\\ No newline at end of file\n-second\n"},
		{name: "later hunk consumes old EOF side", input: "@@ -1 +0,0 @@\n-first\n\\ No newline at end of file\n@@ -2 +0,0 @@\n-second\n"},
		{name: "later hunk moves beyond old EOF boundary", input: "@@ -1 +0,0 @@\n-first\n\\ No newline at end of file\n@@ -3,0 +1 @@\n+later\n"},
		{name: "marker after hunk boundary", input: "@@ -1 +1 @@\n line\n@@ -2 +2 @@\n\\ No newline at end of file\n line\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assertFailure(t, []byte(test.input), patch.FailureMalformed)
		})
	}
}

func TestParseDistinguishesMissingEmptyAndUnsupportedEncoding(t *testing.T) {
	assertFailure(t, nil, patch.FailureMissing)
	assertFailure(t, make([]byte, 0), patch.FailureEmpty)
	assertFailure(t, []byte("@@ -1 +1 @@\n-\xff\n+\xfe\n"), patch.FailureUnsupported)
	assertFailure(t, []byte("@@ -1 +1 @@\n-a\x00b\n+c\n"), patch.FailureUnsupported)
	assertFailure(t, []byte("@@ -1 +1 @@\r\n-a\r\n+A\r\n"), patch.FailureUnsupported)
	assertFailure(t, []byte("@@ -1 +1 @@\n-a\rb\n+A\n"), patch.FailureUnsupported)
}

func TestParseBoundsInputAndLongNumericHeaders(t *testing.T) {
	header := []byte("@@ -0,0 +1 @@\n+")
	for _, size := range []int{patch.MaxPatchBytes - 1, patch.MaxPatchBytes} {
		input := make([]byte, len(header), size)
		copy(input, header)
		input = append(input, bytes.Repeat([]byte("x"), size-len(header))...)
		got, err := patch.Parse(context.Background(), input)
		if err != nil {
			t.Fatalf("Parse(%d bytes) error = %v", size, err)
		}
		if got == nil || got.HunkCount() != 1 {
			t.Fatalf("Parse(%d bytes) returned invalid syntax", size)
		}
	}

	tooLarge := append(append([]byte(nil), header...), bytes.Repeat([]byte("x"), patch.MaxPatchBytes-len(header)+1)...)
	assertFailure(t, tooLarge, patch.FailureResourceLimit)

	longNumber := "@@ -" + strings.Repeat("9", 4096) + " +1 @@\n-old\n+new\n"
	assertFailure(t, []byte(longNumber), patch.FailureMalformed)
	assertFailure(t, []byte("@@ -1,18446744073709551615 +1 @@\n+new\n"), patch.FailureMalformed)
}

func TestParseAcceptsManySmallHunks(t *testing.T) {
	var input strings.Builder
	const hunkCount = 2048
	for line := 1; line <= hunkCount; line++ {
		fmt.Fprintf(&input, "@@ -%d +%d @@\n line\n", line, line)
	}
	got, err := patch.Parse(context.Background(), []byte(input.String()))
	if err != nil {
		t.Fatalf("Parse(many small hunks) error = %v", err)
	}
	if got.HunkCount() != hunkCount {
		t.Fatalf("HunkCount() = %d, want %d", got.HunkCount(), hunkCount)
	}
}

func TestParseSupportsLongSourceLines(t *testing.T) {
	payload := strings.Repeat("x", 128*1024)
	input := []byte("@@ -0,0 +1 @@\n+" + payload)
	got, err := patch.Parse(context.Background(), input)
	if err != nil {
		t.Fatalf("Parse(long line) error = %v", err)
	}
	hunk, _ := got.HunkAt(0)
	op, ok := hunk.OperationAt(0)
	if !ok {
		t.Fatal("OperationAt(0) returned false")
	}
	value, ok := op.Payload()
	if !ok || value != payload {
		t.Fatalf("Payload() length = %d, available = %v", len(value), ok)
	}
}

func TestParseChecksCancellationAndDeadline(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	assertFailureWithContext(t, canceled, []byte("@@ -1 +1 @@\n line\n"), patch.FailureCanceled)

	deadline, stopDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stopDeadline()
	assertFailureWithContext(t, deadline, []byte("@@ -1 +1 @@\n line\n"), patch.FailureDeadline)

	assertFailureWithContext(t, nil, []byte("x"), patch.FailureInvalidContext)

	during := &cancelAfterChecks{cancelAt: 5}
	assertFailureWithContext(t, during, []byte("@@ -1 +1 @@\n line\n"), patch.FailureCanceled)
}

type cancelAfterChecks struct {
	checks   int
	cancelAt int
}

func (c *cancelAfterChecks) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *cancelAfterChecks) Done() <-chan struct{}       { return nil }
func (c *cancelAfterChecks) Value(any) any               { return nil }
func (c *cancelAfterChecks) Err() error {
	c.checks++
	if c.checks >= c.cancelAt {
		return context.Canceled
	}
	return nil
}

func TestParseOwnsInputAndRedactsDiagnostics(t *testing.T) {
	input := []byte("@@ -1 +0,0 @@\n-secret source marker\n")
	got, err := patch.Parse(context.Background(), input)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	for i := range input {
		input[i] = 'x'
	}
	hunk, ok := got.HunkAt(0)
	if !ok {
		t.Fatal("HunkAt(0) returned false after caller input mutation")
	}
	op, ok := hunk.OperationAt(0)
	if !ok {
		t.Fatal("OperationAt(0) returned false after caller input mutation")
	}
	payload, ok := op.Payload()
	if !ok || payload != "secret source marker" {
		t.Fatalf("owned payload = %q, available = %v", payload, ok)
	}
	for label, value := range map[string]string{
		"patch":     fmt.Sprintf("%v", got),
		"patch Go":  fmt.Sprintf("%#v", got),
		"hunk":      fmt.Sprintf("%+v", hunk),
		"operation": fmt.Sprintf("%#v", op),
	} {
		if strings.Contains(value, "secret source marker") {
			t.Errorf("%s diagnostic leaked payload: %q", label, value)
		}
	}

	assertFailure(t, []byte("@@ -1 +1 @@\n-SECRET_RAW_PATCH_TEXT\n"), patch.FailureMalformed)
}

func TestParseFormatsPointersAndValuesWithoutRawSource(t *testing.T) {
	const canary = "C13R_PRIVATE_DIAGNOSTIC_CANARY_7F31"
	parsed, err := patch.Parse(context.Background(), []byte("@@ -1 +0,0 @@\n-"+canary+"\n"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if parsed == nil {
		t.Fatal("Parse() returned nil syntax")
	}
	hunk, ok := parsed.HunkAt(0)
	if !ok {
		t.Fatal("HunkAt(0) returned false")
	}
	operation, ok := hunk.OperationAt(0)
	if !ok {
		t.Fatal("OperationAt(0) returned false")
	}
	if payload, available := operation.Payload(); !available || payload != canary {
		t.Fatalf("Payload() = (%q, %v), want exact canary", payload, available)
	}

	_, failure := patch.Parse(context.Background(), []byte("@@ -1 +1 @@\n-"+canary+"\n"))
	var parseErr *patch.ParseError
	if !errors.As(failure, &parseErr) {
		t.Fatalf("Parse() failure type = %T, want *ParseError", failure)
	}
	parsedCopy := *parsed
	hunkCopy := hunk
	operationCopy := operation
	parseErrCopy := *parseErr
	values := []struct {
		name  string
		value any
	}{
		{name: "parsed pointer", value: parsed},
		{name: "parsed value", value: *parsed},
		{name: "copied parsed value", value: parsedCopy},
		{name: "copied parsed pointer", value: &parsedCopy},
		{name: "hunk value", value: hunk},
		{name: "hunk pointer", value: &hunkCopy},
		{name: "operation value", value: operation},
		{name: "operation pointer", value: &operationCopy},
		{name: "parse error pointer", value: parseErr},
		{name: "parse error value", value: parseErrCopy},
		{name: "parse error as error", value: failure},
	}
	formats := []string{"%v", "%+v", "%#v", "%s"}
	for _, test := range values {
		for _, format := range formats {
			t.Run(test.name+"/"+format, func(t *testing.T) {
				output := fmt.Sprintf(format, test.value)
				if strings.Contains(output, canary) {
					t.Fatalf("%s formatting leaked source canary: %q", format, output)
				}
			})
		}
	}

	var nilParsed *patch.ParsedPatch
	var nilParseErr *patch.ParseError
	zeroParsed := patch.ParsedPatch{}
	zeroHunk := patch.Hunk{}
	zeroOperation := patch.LineOperation{}
	zeroParseErr := patch.ParseError{}
	safeValues := []struct {
		name  string
		value any
	}{
		{name: "nil parsed pointer", value: nilParsed},
		{name: "zero parsed value", value: zeroParsed},
		{name: "nil hunk pointer", value: (*patch.Hunk)(nil)},
		{name: "zero hunk value", value: zeroHunk},
		{name: "nil operation pointer", value: (*patch.LineOperation)(nil)},
		{name: "zero operation value", value: zeroOperation},
		{name: "nil parse error pointer", value: nilParseErr},
		{name: "zero parse error pointer", value: &zeroParseErr},
		{name: "zero parse error value", value: zeroParseErr},
	}
	for _, test := range safeValues {
		for _, format := range formats {
			t.Run("safe/"+test.name+"/"+format, func(t *testing.T) {
				output := fmt.Sprintf(format, test.value)
				if strings.Contains(output, canary) {
					t.Fatalf("%s formatting leaked source canary: %q", format, output)
				}
			})
		}
	}
}

func TestParseIsDeterministic(t *testing.T) {
	input := []byte("@@ -1,2 +1,3 @@ heading\n same\n-old\n+new\n+extra\n@@ -8 +9 @@\n-tail\n+tail2")
	first := parseSummary(t, input)
	for i := 0; i < 20; i++ {
		if got := parseSummary(t, input); got != first {
			t.Fatalf("Parse() result changed on repeat %d:\nfirst %q\ngot   %q", i, first, got)
		}
	}
}

func TestHunkAndOperationAccessorsAreSafe(t *testing.T) {
	got, err := patch.Parse(context.Background(), []byte("@@ -1 +1 @@\n \n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.HunkAt(-1); ok {
		t.Fatal("HunkAt(-1) returned true")
	}
	if _, ok := got.HunkAt(1); ok {
		t.Fatal("HunkAt(1) returned true")
	}
	hunk, _ := got.HunkAt(0)
	if _, ok := hunk.OperationAt(-1); ok {
		t.Fatal("OperationAt(-1) returned true")
	}
	if _, ok := hunk.OperationAt(1); ok {
		t.Fatal("OperationAt(1) returned true")
	}
	op, ok := hunk.OperationAt(0)
	if !ok {
		t.Fatal("OperationAt(0) returned false")
	}
	payload, available := op.Payload()
	if !available || payload != "" {
		t.Fatalf("empty operation payload = %q, available = %v", payload, available)
	}
	if !op.Valid() || op.Kind() != patch.OperationContext {
		t.Fatal("empty payload erased the valid operation")
	}
}

func BenchmarkParsePatch(b *testing.B) {
	representative := []byte("@@ -5,3 +5,4 @@ func example()\n context\n-old\n+new\n+inserted\n tail\n")
	nearLimitHeader := []byte("@@ -0,0 +1 @@\n+")
	nearLimit := append(append([]byte(nil), nearLimitHeader...), bytes.Repeat([]byte("x"), patch.MaxPatchBytes-len(nearLimitHeader))...)
	const shortAddition = "+x\n"
	manyShortCount := (patch.MaxPatchBytes - 64) / len(shortAddition)
	manyShortHeader := []byte(fmt.Sprintf("@@ -0,0 +1,%d @@\n", manyShortCount))
	manyShortOperations := append(
		append([]byte(nil), manyShortHeader...),
		bytes.Repeat([]byte(shortAddition), manyShortCount)...,
	)
	for _, test := range []struct {
		name  string
		input []byte
	}{
		{name: "representative", input: representative},
		{name: "near_limit", input: nearLimit},
		{name: "near_limit_many_short_operations", input: manyShortOperations},
	} {
		b.Run(test.name, func(b *testing.B) {
			b.SetBytes(int64(len(test.input)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, err := patch.Parse(context.Background(), test.input); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func assertParsed(t *testing.T, input []byte, want []wantedHunk) {
	t.Helper()
	got, err := patch.Parse(context.Background(), input)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if got == nil {
		t.Fatal("Parse() returned a nil patch without an error")
	}
	if got.HunkCount() != len(want) {
		t.Fatalf("HunkCount() = %d, want %d", got.HunkCount(), len(want))
	}
	for i, expected := range want {
		hunk, ok := got.HunkAt(i)
		if !ok {
			t.Fatalf("HunkAt(%d) returned false", i)
		}
		assertRange(t, fmt.Sprintf("hunk %d old", i), hunk.OldRange(), expected.old)
		assertRange(t, fmt.Sprintf("hunk %d new", i), hunk.NewRange(), expected.new)
		assertOperations(t, hunk, expected.operations)
	}
}

func assertRange(t *testing.T, label string, got patch.Range, want wantedRange) {
	t.Helper()
	if got.Start() != want.start || got.Count() != want.count || got.CountExplicit() != want.explicit {
		t.Errorf("%s range = (%d,%d,explicit=%v), want (%d,%d,explicit=%v)",
			label, got.Start(), got.Count(), got.CountExplicit(), want.start, want.count, want.explicit)
	}
}

func assertOperations(t *testing.T, hunk patch.Hunk, want []wantedOperation) {
	t.Helper()
	if hunk.OperationCount() != len(want) {
		t.Fatalf("OperationCount() = %d, want %d", hunk.OperationCount(), len(want))
	}
	for i, expected := range want {
		got, ok := hunk.OperationAt(i)
		if !ok {
			t.Fatalf("OperationAt(%d) returned false", i)
		}
		payload, available := got.Payload()
		if !available || got.Kind() != expected.kind || payload != expected.payload ||
			got.MarksOldEOF() != expected.oldEOF || got.MarksNewEOF() != expected.newEOF {
			t.Errorf("operation %d = (kind=%v,payload=%q,available=%v,oldEOF=%v,newEOF=%v), want (%v,%q,true,%v,%v)",
				i, got.Kind(), payload, available, got.MarksOldEOF(), got.MarksNewEOF(),
				expected.kind, expected.payload, expected.oldEOF, expected.newEOF)
		}
	}
}

func assertFailure(t *testing.T, input []byte, want patch.FailureKind) {
	t.Helper()
	assertFailureWithContext(t, context.Background(), input, want)
}

func assertFailureWithContext(t *testing.T, ctx context.Context, input []byte, want patch.FailureKind) {
	t.Helper()
	got, err := patch.Parse(ctx, input)
	if got != nil {
		t.Fatalf("Parse() returned partial syntax on failure: %#v", got)
	}
	if err == nil {
		t.Fatal("Parse() error = nil")
	}
	var parseErr *patch.ParseError
	if !errors.As(err, &parseErr) {
		t.Fatalf("Parse() error type = %T, want *patch.ParseError", err)
	}
	if parseErr.Kind() != want {
		t.Fatalf("Parse() failure kind = %q, want %q (error %q)", parseErr.Kind(), want, err.Error())
	}
	if strings.Contains(err.Error(), "SECRET_RAW_PATCH_TEXT") {
		t.Fatalf("diagnostic leaked raw input: %q", err.Error())
	}
	if fmt.Sprintf("%#v", err) != err.Error() {
		t.Fatalf("formatted error is not sanitized: %q", fmt.Sprintf("%#v", err))
	}
}

func parseSummary(t *testing.T, input []byte) string {
	t.Helper()
	got, err := patch.Parse(context.Background(), input)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	return summarizeParsed(t, got)
}

func summarizeParsed(t *testing.T, got *patch.ParsedPatch) string {
	t.Helper()
	var summary strings.Builder
	for i := 0; i < got.HunkCount(); i++ {
		hunk, _ := got.HunkAt(i)
		oldRange, newRange := hunk.OldRange(), hunk.NewRange()
		fmt.Fprintf(&summary, "h[%d]=%d,%d/%v:%d,%d/%v;", i,
			oldRange.Start(), oldRange.Count(), oldRange.CountExplicit(),
			newRange.Start(), newRange.Count(), newRange.CountExplicit())
		for j := 0; j < hunk.OperationCount(); j++ {
			op, _ := hunk.OperationAt(j)
			payload, _ := op.Payload()
			fmt.Fprintf(&summary, "%d:%q:%v:%v;", op.Kind(), payload, op.MarksOldEOF(), op.MarksNewEOF())
		}
	}
	return summary.String()
}
