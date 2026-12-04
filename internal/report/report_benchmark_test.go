package report

import (
	"fmt"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

func BenchmarkAssignRecordIDsDense(b *testing.B) {
	report := benchmarkDenseReport(b, 128)
	records := builtRecordsForBenchmark(report.Records)
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		if err := assignRecordIDs(records); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkBuildDenseFinalizedRecords(b *testing.B) {
	rows := make([]buildTestRow, 128)
	for index := range rows {
		rows[index] = buildTestRow{
			commentID: fmt.Sprint(index + 1), resolved: domain.KnownObservation(false), line: int64(index + 1),
		}
	}
	finalized := buildTestFinalizedResult(b, rows)
	defer finalized.Release()
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		if _, err := Build(finalized, "0.1.0-benchmark", false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSortBuiltRecordsDense(b *testing.B) {
	report := benchmarkDenseReport(b, 128)
	records := builtRecordsForBenchmark(report.Records)
	for left, right := 0, len(records)-1; left < right; left, right = left+1, right-1 {
		records[left], records[right] = records[right], records[left]
	}
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		sortBuiltRecords(records)
	}
}

func BenchmarkMarshalDenseReport(b *testing.B) {
	report := benchmarkDenseReport(b, 128)
	b.ReportAllocs()
	b.ResetTimer()
	for index := 0; index < b.N; index++ {
		if _, err := Marshal(report); err != nil {
			b.Fatal(err)
		}
	}
}

func benchmarkDenseReport(b *testing.B, count int) Report {
	b.Helper()
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		b.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		b.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	finalized := buildTestFinalizedResult(b, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, evidence: fixture,
	}})
	defer finalized.Release()
	value, err := Build(finalized, "0.1.0-benchmark", false)
	if err != nil {
		b.Fatal(err)
	}
	base := value.Records[0]
	ranges := make([]LineInterval, 128)
	ranges[0] = LineInterval{2, 2}
	for index := 1; index < len(ranges); index++ {
		start := int64(index*2 + 2)
		ranges[index] = LineInterval{start, start}
	}
	boundaries := make([]int64, 128)
	for index := range boundaries {
		boundaries[index] = int64(1000 + index)
	}
	nearest := []LineInterval{{2, 2}}
	value.Records = make([]Record, count)
	for index := range value.Records {
		record := base
		numericID := fmt.Sprint(index + 1)
		record.RecordID = fmt.Sprintf("rp1-%064x", index+1)
		record.ThreadID = Some("THREAD_" + numericID)
		record.CommentID = Some(numericID)
		record.CommentNodeID = Some("COMMENT_NODE_" + numericID)
		record.SourceURL = "https://github.com/owner/repo/pull/17#discussion_r" + numericID
		record.Evidence.NearestChangedOldLineDistance = Some(int64(0))
		record.Evidence.NearestChangedOldLines = Some(nearest)
		record.Evidence.ChangedOldRanges = Some(ranges)
		record.Evidence.InsertionBoundaries = Some(boundaries)
		value.Records[index] = record
	}
	value.Coverage.ObservedThreadCount = int64(count)
	value.Coverage.ObservedRootCount = int64(count)
	value.Coverage.ObservedRecordCount = int64(count)
	value.Coverage.SelectedRecordCount = int64(count)
	value.Coverage.OmittedRecordCount = 0
	if err := value.Validate(); err != nil {
		b.Fatalf("invalid dense benchmark report: %v", err)
	}
	return value
}

func builtRecordsForBenchmark(records []Record) []builtRecord {
	result := make([]builtRecord, len(records))
	for index, record := range records {
		result[index] = builtRecord{
			record: record, pathKnown: record.Anchor.Path.Known, path: record.Anchor.Path.Value,
			startKnown: record.Anchor.Start.Known, start: record.Anchor.Start.Value,
			commentKnown: record.CommentID.Known, commentID: record.CommentID.Value,
			graphKnown: record.CommentNodeID.Known, graphID: record.CommentNodeID.Value,
		}
	}
	return result
}
