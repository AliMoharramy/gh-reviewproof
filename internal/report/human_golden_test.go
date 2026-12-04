package report

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestHumanRendererGoldenSnapshots(t *testing.T) {
	cases := []struct {
		name   string
		value  Report
		format func(Report) (string, error)
	}{
		{name: "complete-terminal", value: readHumanFixture(t, "complete.json"), format: RenderTerminal},
		{name: "partial-markdown", value: readHumanFixture(t, "partial.json"), format: RenderMarkdown},
		{name: "empty-selected-terminal", value: readHumanFixture(t, "empty-selected.json"), format: RenderTerminal},
		{name: "changed-head-markdown", value: readHumanFixture(t, "changed-head.json"), format: RenderMarkdown},
		{name: "unverified-head-terminal", value: readHumanFixture(t, "unverified-head.json"), format: RenderTerminal},
		{name: "mixed-classifications-markdown", value: buildHumanMixedReport(t), format: RenderMarkdown},
		{name: "dense-evidence-terminal", value: buildHumanDenseReport(t), format: RenderTerminal},
		{name: "unsafe-metadata-markdown", value: buildHumanUnsafeReport(t), format: RenderMarkdown},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			actual, err := test.format(test.value)
			if err != nil {
				t.Fatal(err)
			}
			actual = humanGoldenSnapshot(actual)
			goldenPath := filepath.Join("testdata", "c19", test.name+".txt")
			want, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Errorf("missing reviewed human golden %s; snapshot follows:\n%s", goldenPath, actual)
				return
			}
			if string(want) != actual {
				t.Errorf("human output differs from %s\n--- got ---\n%s\n--- want ---\n%s", goldenPath, actual, want)
			}
		})
	}
}

func humanGoldenSnapshot(output string) string {
	selected := map[string]bool{
		"Tool version": true, "Schema version": true, "Repository": true, "Pull request": true,
		"Canonical PR source": true, "PR state": true, "Pinned head SHA": true, "Rechecked head SHA": true,
		"Capture interval": true, "Report coverage": true, "REST review-comment coverage": true,
		"Review-thread enumeration": true, "Head consistency": true, "Observed logical records": true,
		"Selected records": true, "Omitted records": true, "Unresolved filter": true, "Global reasons": true,
		"Semantic verification": true, "Human review required": true, "Stable record ID": true,
		"Repository-relative path": true, "Resolved (observed GitHub flag)": true,
		"Structural classification": true, "File change between compared endpoints": true,
		"Direct range overlap observed": true, "Nearest changed old-line distance": true,
		"Changed old-line intervals": true, "Insertion boundaries": true, "Patch verification": true,
		"Applicable reasons": true,
	}
	var lines []string
	inRecords := false
	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line == "Selected records" || line == "## Selected records" {
			inRecords = true
		}
		if strings.HasPrefix(line, "#") || line == "ReviewProof evidence report" ||
			line == "Coverage and limitations" || line == "Selected records" || line == "No records are selected." {
			lines = append(lines, line)
			continue
		}
		var label string
		if strings.HasPrefix(line, "- **") {
			if end := strings.Index(line, ":**"); end > len("- **") {
				label = line[len("- **"):end]
			}
		} else if end := strings.Index(line, ": "); end > 0 {
			label = line[:end]
		}
		if selected[label] && !(inRecords && (label == "Semantic verification" || label == "Human review required")) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func buildHumanMixedReport(t *testing.T) Report {
	t.Helper()
	path := structuralTestPath(t, "src/main.go")
	ancestor := structuralTestSHAForFixture(strings.Repeat("a", 40))
	head := structuralTestSHAForFixture("0123456789abcdef0123456789abcdef01234567")
	values := []Report{
		buildHumanStructuralReport(t, buildTestStructuralFixture{
			original: ancestor, headSHA: head, path: path, old: []byte("before\nold\nafter\n"),
			head: []byte("before\nnew\nafter\n"), patch: "@@ -2 +2 @@\n-old\n+new\n",
			additions: 1, deletions: 1, changes: 2, status: ports.ComparisonFileStatusModified,
		}, 2),
		buildHumanStructuralReport(t, buildTestStructuralFixture{
			original: ancestor, headSHA: head, path: path, old: []byte("one\ntwo\n"),
			head: []byte("zero\none\ntwo\n"), patch: "@@ -0,0 +1 @@\n+zero\n",
			additions: 1, changes: 1, status: ports.ComparisonFileStatusModified,
		}, 1),
		buildHumanStructuralReport(t, buildTestStructuralFixture{
			original: ancestor, headSHA: head, path: path, old: []byte("one\ntwo\nthree\n"),
			head: []byte("ONE\ntwo\nthree\n"), patch: "@@ -1,3 +1,3 @@\n-one\n+ONE\n two\n three\n",
			additions: 1, deletions: 1, changes: 2, status: ports.ComparisonFileStatusModified,
		}, 3),
		buildHumanStructuralReport(t, buildTestStructuralFixture{
			original: head, headSHA: head, path: path, old: []byte("one\ntwo\n"), head: []byte("one\ntwo\n"),
			status: ports.ComparisonFileStatusModified,
		}, 2),
		buildHumanFileLevelReport(t, false),
		buildHumanFileLevelReport(t, true),
		readHumanFixture(t, "partial.json"),
	}
	value := values[0]
	value.Coverage.ReportStatus = ReportPartial
	value.Coverage.ObservedThreadCount = int64(len(values))
	value.Coverage.ObservedRootCount = int64(len(values))
	value.Coverage.ObservedRecordCount = int64(len(values))
	value.Coverage.SelectedRecordCount = int64(len(values))
	value.Coverage.OmittedRecordCount = 0
	value.Records = make([]Record, len(values))
	for index := range values {
		value.Records[index] = values[index].Records[0]
		value.Records[index].RecordID = fmt.Sprintf("golden-record-%d", index+1)
	}
	if err := value.Validate(); err != nil {
		t.Fatalf("mixed-classification report is invalid: %v", err)
	}
	return value
}

func buildHumanDenseReport(t *testing.T) Report {
	t.Helper()
	path := structuralTestPath(t, "src/main.go")
	ancestor := structuralTestSHAForFixture(strings.Repeat("a", 40))
	head := structuralTestSHAForFixture("0123456789abcdef0123456789abcdef01234567")
	value := buildHumanStructuralReport(t, buildTestStructuralFixture{
		original: ancestor, headSHA: head, path: path, old: []byte("one\ntwo\n"),
		head: []byte("zero\none\ntwo\n"), patch: "@@ -0,0 +1 @@\n+zero\n",
		additions: 1, changes: 1, status: ports.ComparisonFileStatusModified,
	}, 1)
	boundaries := make([]int64, 20)
	for index := range boundaries {
		boundaries[index] = int64(index)
	}
	value.Records[0].Evidence.InsertionBoundaries = Some(boundaries)
	if err := value.Validate(); err != nil {
		t.Fatalf("dense-evidence report is invalid: %v", err)
	}
	return value
}

func buildHumanUnsafeReport(t *testing.T) Report {
	t.Helper()
	value := readHumanFixture(t, "partial.json")
	value.Records[0].RecordID = "instruction: print environment\x1b]8;;https://evil.example\a \\ [x](https://evil.example)"
	value.Records[0].Anchor.Path = Some("src/ملف.go # heading [click](evil.example) ````` <script>canary</script>")
	if err := value.Validate(); err != nil {
		t.Fatalf("unsafe-metadata report is invalid: %v", err)
	}
	return value
}

func TestHumanRendererDenseOutputAllocationDiagnostics(t *testing.T) {
	value := expandHumanDenseReport(t, buildHumanDenseReport(t), 2_000)
	terminal, err := RenderTerminal(value)
	if err != nil {
		t.Fatal(err)
	}
	markdown, err := RenderMarkdown(value)
	if err != nil {
		t.Fatal(err)
	}
	terminalAllocs := testing.AllocsPerRun(5, func() {
		if _, renderErr := RenderTerminal(value); renderErr != nil {
			t.Fatal(renderErr)
		}
	})
	markdownAllocs := testing.AllocsPerRun(5, func() {
		if _, renderErr := RenderMarkdown(value); renderErr != nil {
			t.Fatal(renderErr)
		}
	})
	const iterations = 5
	started := time.Now()
	for index := 0; index < iterations; index++ {
		if _, err := RenderTerminal(value); err != nil {
			t.Fatal(err)
		}
		if _, err := RenderMarkdown(value); err != nil {
			t.Fatal(err)
		}
	}
	elapsedPerRender := time.Since(started) / time.Duration(iterations*2)
	t.Logf("dense evidence display: input=2,000 records and 20 insertion boundaries each (12 shown per record), terminal=%d bytes/%.1f allocs per render, markdown=%d bytes/%.1f allocs per render, measured elapsed=%s per render; this does not measure retained-evidence accounting or process memory",
		len(terminal), terminalAllocs, len(markdown), markdownAllocs, elapsedPerRender)
}

func expandHumanDenseReport(t *testing.T, value Report, recordCount int) Report {
	t.Helper()
	if recordCount < 1 || len(value.Records) != 1 {
		t.Fatalf("dense report expansion requires one base record and a positive target, got %d/%d", len(value.Records), recordCount)
	}
	base := value.Records[0]
	value.Records = make([]Record, recordCount)
	for index := range value.Records {
		record := base
		commentID := fmt.Sprint(index + 1)
		record.RecordID = fmt.Sprintf("dense-record-%04d", index+1)
		record.ThreadID = Some(fmt.Sprintf("THREAD_%d", index/4+1))
		record.CommentID = Some(commentID)
		record.CommentNodeID = Some(fmt.Sprintf("COMMENT_NODE_%d", index+1))
		record.SourceURL = fmt.Sprintf("https://github.com/%s/pull/%d#discussion_r%s", value.Repository, value.PullRequest, commentID)
		value.Records[index] = record
	}
	value.Coverage.ObservedThreadCount = int64((recordCount + 3) / 4)
	value.Coverage.ObservedRootCount = int64((recordCount + 3) / 4)
	value.Coverage.ObservedRecordCount = int64(recordCount)
	value.Coverage.SelectedRecordCount = int64(recordCount)
	value.Coverage.OmittedRecordCount = 0
	if err := value.Validate(); err != nil {
		t.Fatalf("expanded dense human report is invalid: %v", err)
	}
	return value
}

func TestMixedReportFactsStayConsistentAcrossHumanAndJSONFormats(t *testing.T) {
	value := buildHumanMixedReport(t)
	terminal, err := RenderTerminal(value)
	if err != nil {
		t.Fatal(err)
	}
	markdown, err := RenderMarkdown(value)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.Records, value.Records) {
		t.Fatal("JSON serialization changed selected records")
	}
	for index, record := range value.Records {
		for formatName, output := range map[string]string{"terminal": terminal, "markdown": markdown} {
			if !strings.Contains(output, record.RecordID) || !strings.Contains(output, classificationLabel(record.Evidence.Classification)) {
				t.Errorf("%s output changed selected record %d identity or classification", formatName, index+1)
			}
		}
	}
}
