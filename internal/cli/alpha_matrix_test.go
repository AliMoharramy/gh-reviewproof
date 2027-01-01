package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
	"github.com/AliMoharramy/gh-reviewproof/internal/report"
)

// The expected results below are fixed independently of the engine output.
// Columns represent four replacements, then insertions after 0..4 old lines.
// O = overlap, A = adjacent insertion, E = elsewhere, U = unavailable.
func TestAlphaStructuralMatrix(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	const path = "src/counter.go"
	const before = "a\nb\nc\nd\n"
	classes := map[byte]report.Classification{
		'O': report.ClassificationRangeOverlap,
		'A': report.ClassificationAdjacentInsert,
		'E': report.ClassificationChangeElsewhere,
		'U': report.ClassificationUnknown,
	}
	rows := []struct {
		start, end int64
		want       string
	}{
		{1, 1, "OEEEAAEEE"},
		{4, 4, "EEEOEEEAA"},
		{2, 3, "EOOEEAAAE"},
		{1, 4, "OOOOAAAAA"},
		{3, 3, "EEOEEEAAE"},
	}
	for _, row := range rows {
		for column := 0; column < 10; column++ {
			t.Run(fmt.Sprintf("lines_%d_%d_edit_%d", row.start, row.end, column), func(t *testing.T) {
				var fixture *syntheticEvidenceFixture
				var expected byte
				switch {
				case column < 4:
					line := column + 1
					offset := column * 2
					after := before[:offset] + "x" + before[offset+1:]
					patch := fmt.Sprintf("@@ -%d +%d @@\n-%c\n+x\n", line, line, before[offset])
					fixture = newSyntheticModifiedEvidence(t, original, head, path, row.start, row.end, []byte(before), []byte(after), patch, 1, 1)
					expected = row.want[column]
				case column < 9:
					gap := column - 4
					after := before[:gap*2] + "x\n" + before[gap*2:]
					patch := fmt.Sprintf("@@ -%d,0 +%d @@\n+x\n", gap, gap+1)
					fixture = newSyntheticModifiedEvidence(t, original, head, path, row.start, row.end, []byte(before), []byte(after), patch, 1, 0)
					expected = row.want[column]
				default:
					fixture = newSyntheticComparisonFailureEvidence(t, original, head, path, row.start, row.end, ports.ComparisonFailureUnsupportedAPIVersion)
					expected = 'U'
				}
				rt, counters := syntheticInspectRuntime(t)
				counters.rows = []syntheticReviewRow{structuralReviewRow("42", domain.KnownObservation(false), fixture)}
				stdout, stderr, code := runStructuralCLI(t, rt, formatJSON)
				status := report.ReportComplete
				if expected == 'U' {
					status = report.ReportPartial
				}
				value, err := report.Decode([]byte(stdout))
				if err != nil || stderr != "" || code != statusExitCode(status) || len(value.Records) != 1 || value.Validate() != nil {
					t.Fatalf("invalid result or unexpected exit %d: %v", code, err)
				}
				r := value.Records[0]
				if r.CommentID != report.Some("42") || r.Anchor.Path != report.Some(path) ||
					r.Anchor.Start != report.Some(row.start) || r.Anchor.End != report.Some(row.end) ||
					r.Anchor.OriginalCommitSHA != report.Some(original.String()) || r.Provenance.HeadSHA != head.String() ||
					r.SemanticVerification != "unknown" || !r.RequiresHumanReview || r.Evidence.Classification != classes[expected] {
					t.Fatalf("unexpected identity or evidence, got %s want %s", r.Evidence.Classification, classes[expected])
				}
				if expected == 'U' {
					if r.Evidence.DirectOverlap.Known || r.Evidence.AdjacentInsertion.Known || r.Evidence.FileChanged.Known {
						t.Fatal("unavailable evidence became definitive")
					}
				} else if r.Evidence.DirectOverlap != report.Some(expected == 'O') || r.Evidence.AdjacentInsertion != report.Some(expected == 'A') {
					t.Fatal("structural flags disagree with fixed expectation")
				}
			})
		}
	}
}
