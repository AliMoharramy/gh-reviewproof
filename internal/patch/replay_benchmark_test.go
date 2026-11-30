package patch_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
)

func BenchmarkVerifyReplay(b *testing.B) {
	representativeAdds, representativeDeletes := knownTotals(3, 2)
	representative := replayInput(
		"one\ntwo\nthree\nfour\n",
		"zero\none\nTWO\nthree\nfour!\n",
		"@@ -0,0 +1 @@\n+zero\n@@ -2 +3 @@\n-two\n+TWO\n@@ -4 +5 @@\n-four\n+four!\n",
		representativeAdds,
		representativeDeletes,
	)

	nearLimitInput := nearLimitReplayInput()
	denseInput := denseOperationReplayInput(1000)
	groupInput := manyEditGroupsReplayInput(1000)

	benchmarks := []struct {
		name  string
		input patch.VerificationInput
	}{
		{name: "representative", input: representative},
		{name: "near-limit-endpoints", input: nearLimitInput},
		{name: "dense-short-operations", input: denseInput},
		{name: "many-edit-groups", input: groupInput},
	}
	for _, benchmark := range benchmarks {
		b.Run(benchmark.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for index := 0; index < b.N; index++ {
				result, diagnostic := patch.Verify(context.Background(), benchmark.input)
				if diagnostic != nil || !result.HasVerifiedFacts() {
					b.Fatalf("Verify() = %v, %v", result.Verification(), diagnostic)
				}
			}
		})
	}
}

func nearLimitReplayInput() patch.VerificationInput {
	lineLength := patch.MaxEndpointBytes/2 - 1
	shared := strings.Repeat("s", lineLength)
	oldLine := strings.Repeat("o", lineLength)
	headLine := strings.Repeat("h", lineLength)
	old := shared + "\n" + oldLine + "\n"
	head := shared + "\n" + headLine + "\n"
	serialized := "@@ -1,2 +1,2 @@\n " + shared + "\n-" + oldLine + "\n+" + headLine + "\n"
	adds, deletes := knownTotals(1, 1)
	return replayInput(old, head, serialized, adds, deletes)
}

func denseOperationReplayInput(lineCount int) patch.VerificationInput {
	oldLines := numberedLines("old", lineCount)
	headLines := numberedLines("head", lineCount)
	serialized := wholeFilePatch(oldLines, headLines, true, true)
	adds, deletes := knownTotals(int64(lineCount), int64(lineCount))
	return replayInput(string(syntheticFile(oldLines, true)), string(syntheticFile(headLines, true)), serialized, adds, deletes)
}

func manyEditGroupsReplayInput(groupCount int) patch.VerificationInput {
	oldLines := numberedLines("anchor", groupCount)
	headLines := make([]string, 0, groupCount*2)
	var serialized strings.Builder
	fmt.Fprintf(&serialized, "@@ -1,%d +1,%d @@\n", groupCount, groupCount*2)
	for index, line := range oldLines {
		headLines = append(headLines, line)
		fmt.Fprintf(&serialized, " %s\n+insert-%d\n", line, index+1)
		headLines = append(headLines, fmt.Sprintf("insert-%d", index+1))
	}
	adds, deletes := knownTotals(int64(groupCount), 0)
	return replayInput(string(syntheticFile(oldLines, true)), string(syntheticFile(headLines, true)), serialized.String(), adds, deletes)
}
