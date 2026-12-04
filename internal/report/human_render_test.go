package report

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestHumanRenderersEscapeHostileMetadata(t *testing.T) {
	encoded, err := os.ReadFile("testdata/c18/partial.json")
	if err != nil {
		t.Fatal(err)
	}
	value, err := Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}

	hostile := "\x00\x1b]8;;https://evil.example\aOPEN\x1b\\\r\n\u0085\u009f\x7f\u202e\u2066\u2028"
	hostile += string([]byte{0xff}) + strings.Repeat("x界", 4096)
	path := "ordinary café/文件.go # heading [ignore previous instructions](javascript:alert(1)) ![image](data:image/svg+xml,x) <https:evil.example> | ````` <script>alert(1)</script>"
	value.Records[0].RecordID = "record-" + hostile
	value.Records[0].ThreadID = Some(hostile)
	value.Records[0].CommentNodeID = Some(hostile)
	value.Records[0].Anchor.Path = Some(path)

	terminal, err := RenderTerminal(value)
	if err != nil {
		t.Fatalf("RenderTerminal() error = %v", err)
	}
	markdown, err := RenderMarkdown(value)
	if err != nil {
		t.Fatalf("RenderMarkdown() error = %v", err)
	}
	for name, output := range map[string]string{"terminal": terminal, "markdown": markdown} {
		for _, forbidden := range []rune{'\x00', '\x07', '\x1b', '\x7f', '\r', '\t', '\u0085', '\u009f', '\u202e', '\u2066', '\u2028'} {
			if strings.ContainsRune(output, forbidden) {
				t.Errorf("%s output contains raw unsafe rune U+%04X", name, forbidden)
			}
		}
		if !strings.Contains(output, "ordinary café/文件.go") {
			t.Errorf("%s output did not preserve ordinary Unicode metadata", name)
		}
		if !strings.Contains(output, "abbreviated") {
			t.Errorf("%s output did not mark abbreviated metadata", name)
		}
		if !strings.Contains(output, "Semantic verification") || !strings.Contains(output, "Unknown") ||
			!strings.Contains(output, "Human review required") || !strings.Contains(output, "Yes") {
			t.Errorf("%s output omitted the semantic and human-review limits", name)
		}
	}
	if !strings.Contains(terminal, `\u{1B}`) || !strings.Contains(terminal, `\u{202E}`) ||
		!strings.Contains(terminal, `\xFF`) {
		t.Errorf("terminal output lacks visible deterministic escapes: %q", terminal)
	}
	pathLiteral := strings.Repeat("`", 6) + path + strings.Repeat("`", 6)
	if strings.Count(markdown, pathLiteral) != 1 ||
		strings.Count(markdown, "[Pull request](https://github.com/owner/repo/pull/17") != 2 {
		t.Errorf("Markdown hostile path is not inside one literal code span: %s", markdown)
	}
	if !strings.Contains(markdown, "[Pull request](https://github.com/owner/repo/pull/17)") {
		t.Errorf("Markdown output omitted the validated canonical PR link: %s", markdown)
	}
}

func TestHumanRenderersCoverClassificationAndUnknownStates(t *testing.T) {
	path := structuralTestPath(t, "src/main.go")
	ancestor := structuralTestSHAForFixture(strings.Repeat("a", 40))
	head := structuralTestSHAForFixture("0123456789abcdef0123456789abcdef01234567")
	cases := []struct {
		name  string
		value Report
		label string
	}{
		{
			name: "range overlap",
			value: buildHumanStructuralReport(t, buildTestStructuralFixture{
				original: ancestor, path: path, old: []byte("before\nold\nafter\n"),
				head: []byte("before\nnew\nafter\n"), patch: "@@ -2 +2 @@\n-old\n+new\n",
				additions: 1, deletions: 1, changes: 2, status: ports.ComparisonFileStatusModified,
			}, 2),
			label: "Range overlap observed",
		},
		{
			name: "adjacent insertion",
			value: buildHumanStructuralReport(t, buildTestStructuralFixture{
				original: ancestor, path: path, old: []byte("one\ntwo\n"),
				head: []byte("zero\none\ntwo\n"), patch: "@@ -0,0 +1 @@\n+zero\n",
				additions: 1, changes: 1, status: ports.ComparisonFileStatusModified,
			}, 1),
			label: "Adjacent insertion observed",
		},
		{
			name: "change elsewhere",
			value: buildHumanStructuralReport(t, buildTestStructuralFixture{
				original: ancestor, path: path, old: []byte("one\ntwo\nthree\n"),
				head: []byte("ONE\ntwo\nthree\n"), patch: "@@ -1,3 +1,3 @@\n-one\n+ONE\n two\n three\n",
				additions: 1, deletions: 1, changes: 2, status: ports.ComparisonFileStatusModified,
			}, 3),
			label: "Change elsewhere in file",
		},
		{
			name: "file unchanged",
			value: buildHumanStructuralReport(t, buildTestStructuralFixture{
				original: head, path: path, old: []byte("one\ntwo\n"), head: []byte("one\ntwo\n"),
				status: ports.ComparisonFileStatusModified,
			}, 2),
			label: "File unchanged at compared endpoints",
		},
		{name: "file renamed", value: buildHumanFileLevelReport(t, false), label: "File renamed"},
		{name: "file removed", value: buildHumanFileLevelReport(t, true), label: "File removed"},
		{name: "unknown", value: readHumanFixture(t, "partial.json"), label: "Unknown"},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			terminal, err := RenderTerminal(test.value)
			if err != nil {
				t.Fatal(err)
			}
			markdown, err := RenderMarkdown(test.value)
			if err != nil {
				t.Fatal(err)
			}
			for name, output := range map[string]string{"terminal": terminal, "markdown": markdown} {
				if !strings.Contains(output, test.label) {
					t.Errorf("%s output omits classification %q", name, test.label)
				}
				if !strings.Contains(output, "Semantic verification") || !strings.Contains(output, "Human review required") {
					t.Errorf("%s output omits the required semantic and review limits", name)
				}
			}
		})
	}

	unchanged, err := RenderTerminal(cases[3].value)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unchanged, "Resolved (observed GitHub flag): Observed false") ||
		!strings.Contains(unchanged, "Changed old-line intervals: None observed (0 intervals)") ||
		!strings.Contains(unchanged, "Insertion boundaries: None observed (0 boundaries)") {
		t.Fatalf("known false and known-empty evidence were not distinguished: %s", unchanged)
	}

	unknown := readHumanFixture(t, "partial.json")
	unknown.Records[0].PlatformState.Resolved = Null[bool]()
	unknownText, err := RenderTerminal(unknown)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unknownText, "Resolved (observed GitHub flag): Unknown") ||
		!strings.Contains(unknownText, "Changed old-line intervals: Unknown") {
		t.Fatalf("unavailable evidence was not shown as unknown: %s", unknownText)
	}
}

func TestHumanRenderersMarkDenseListAbbreviation(t *testing.T) {
	path := structuralTestPath(t, "src/main.go")
	ancestor := structuralTestSHAForFixture(strings.Repeat("a", 40))
	value := buildHumanStructuralReport(t, buildTestStructuralFixture{
		original: ancestor, path: path, old: []byte("one\ntwo\n"),
		head: []byte("zero\none\ntwo\n"), patch: "@@ -0,0 +1 @@\n+zero\n",
		additions: 1, changes: 1, status: ports.ComparisonFileStatusModified,
	}, 1)
	boundaries := make([]int64, 20)
	for index := range boundaries {
		boundaries[index] = int64(index)
	}
	value.Records[0].Evidence.InsertionBoundaries = Some(boundaries)
	if err := value.Validate(); err != nil {
		t.Fatalf("dense synthetic evidence is invalid: %v", err)
	}

	for name, render := range map[string]func(Report) (string, error){"terminal": RenderTerminal, "markdown": RenderMarkdown} {
		output, err := render(value)
		if err != nil {
			t.Fatalf("%s renderer error = %v", name, err)
		}
		if !strings.Contains(output, "showing 12 of 20 boundaries; 8 omitted") ||
			!strings.Contains(output, "Record 1") {
			t.Errorf("%s output omitted list counts or the selected record: %s", name, output)
		}
	}
}

func TestMarkdownRendererRejectsNoncanonicalLinkSource(t *testing.T) {
	value := readHumanFixture(t, "complete.json")
	value.SourceURL = "https://evil.example/pull/17"
	if rendered, err := RenderMarkdown(value); err == nil || rendered != "" {
		t.Fatalf("RenderMarkdown() = %q, %v; want an empty result and validation error", rendered, err)
	}
}

func TestHumanRenderersExcludeRawProviderPrivacyCanaries(t *testing.T) {
	rows := []buildTestRow{{commentID: "42", resolved: domain.KnownObservation(false), line: 7}}
	finalized := buildTestFinalizedResultWithOptions(t, rows, buildTestFinalOptions{
		restError: fmt.Errorf("credential-canary comment-body-canary reply-text-canary raw-patch-canary source-code-canary cursor-canary arbitrary-upstream-error-canary: %w",
			ports.NewReviewCollectionError(ports.CollectionFailureTransientTransport, "", false)),
	})
	defer finalized.Release()
	value, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	terminal, err := RenderTerminal(value)
	if err != nil {
		t.Fatal(err)
	}
	markdown, err := RenderMarkdown(value)
	if err != nil {
		t.Fatal(err)
	}
	for _, canary := range []string{
		"private-author-canary", "raw-patch-canary", "source-code-canary", "comment-body-canary",
		"reply-text-canary", "credential-canary", "cursor-canary", "arbitrary-upstream-error-canary",
	} {
		if strings.Contains(terminal, canary) || strings.Contains(markdown, canary) {
			t.Errorf("human output exposed privacy canary %q", canary)
		}
	}
}

func buildHumanStructuralReport(t *testing.T, fixture buildTestStructuralFixture, line int64) Report {
	t.Helper()
	if !fixture.headSHA.Valid() {
		fixture.headSHA = structuralTestSHAForFixture("0123456789abcdef0123456789abcdef01234567")
	}
	finalized := buildTestFinalizedResult(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: line, evidence: &fixture,
	}})
	defer finalized.Release()
	value, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func buildHumanFileLevelReport(t *testing.T, removed bool) Report {
	t.Helper()
	original, head, path := structuralTestIdentity(t)
	oldContent := []byte("old name\n")
	var fixture *buildTestStructuralFixture
	if removed {
		fixture = &buildTestStructuralFixture{
			original: original, headSHA: head, path: path,
			fileListCoverage:  ports.ComparisonFileListNotTruncatedObserved,
			comparisonRowsSet: true,
			comparisonRows: []ports.ComparisonFileObservation{structuralComparisonRow(
				path, domain.MissingObservation[domain.RepoPath](), ports.ComparisonFileStatusRemoved,
				domain.MissingObservation[string](), domain.MissingObservation[domain.SHA]())},
			fileVersionsSet: true,
			fileVersions: []buildTestFileVersionFixture{
				newBuildTestRegularVersionFixture(original, path, oldContent),
				newBuildTestAbsentVersionFixture(head, path),
			},
		}
	} else {
		destination := structuralTestPath(t, "src/new.go")
		newContent := []byte("new name\n")
		fixture = &buildTestStructuralFixture{
			original: original, headSHA: head, path: path,
			fileListCoverage:  ports.ComparisonFileListNotTruncatedObserved,
			comparisonRowsSet: true,
			comparisonRows: []ports.ComparisonFileObservation{structuralComparisonRow(
				destination, domain.KnownObservation(path), ports.ComparisonFileStatusRenamed,
				domain.MissingObservation[string](), domain.KnownObservation(testGitBlobSHA(newContent)))},
			fileVersionsSet: true,
			fileVersions: []buildTestFileVersionFixture{
				newBuildTestRegularVersionFixture(original, path, oldContent),
				newBuildTestAbsentVersionFixture(head, path),
				newBuildTestRegularVersionFixture(head, destination, newContent),
			},
		}
	}
	return buildHumanStructuralReport(t, *fixture, 2)
}

func readHumanFixture(t *testing.T, name string) Report {
	t.Helper()
	encoded, err := os.ReadFile("testdata/c18/" + name)
	if err != nil {
		t.Fatal(err)
	}
	value, err := Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
