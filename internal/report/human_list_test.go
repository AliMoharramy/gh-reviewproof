package report

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestBoundedHumanListsPreserveAccurateOmissionCounts(t *testing.T) {
	largeIntervals := make([]LineInterval, 12)
	for index := range largeIntervals {
		line := int64(1_000_000_000_000_000_000 + index*2)
		largeIntervals[index] = LineInterval{line, line}
	}
	intervals := intervalList(Some(largeIntervals))
	assertBoundedListSuffix(t, intervals, 12, "intervals", strings.Count(intervals, "["))
	if strings.Contains(intervals, "[1000000000000000000–1000000000000000000") &&
		!strings.Contains(intervals, "showing") {
		t.Fatalf("large interval list was shortened without omission metadata: %q", intervals)
	}

	largeBoundaries := make([]int64, 20)
	for index := range largeBoundaries {
		largeBoundaries[index] = int64(3_000_000_000_000_000_000 + index)
	}
	boundaries := integerList(Some(largeBoundaries))
	shownBoundaries := strings.Count(boundaries, ", ") + 1
	assertBoundedListSuffix(t, boundaries, 20, "boundaries", shownBoundaries)

	reasons := make([]Reason, 30)
	for index := range reasons {
		reasons[index] = ReasonMissingOriginalCommit
	}
	assertBoundedListSuffix(t, reasonList(reasons), 30, "reasons", listShown(reasonList(reasons)))

	sources := make([]Source, 30)
	for index := range sources {
		sources[index] = SourceRESTGitBlob
	}
	assertBoundedListSuffix(t, sourceList(sources), 30, "sources", listShown(sourceList(sources)))

	warnings := make([]Warning, 30)
	for index := range warnings {
		warnings[index] = WarningComparisonTruncated
	}
	assertBoundedListSuffix(t, warningList(warnings), 30, "warnings", listShown(warningList(warnings)))
}

func TestBoundedHumanListItemAndByteLimitBoundaries(t *testing.T) {
	exact := strings.Repeat("x", maxHumanFieldBytes)
	if got := boundedHumanList(1, "items", func(int) string { return exact }); len(got) != maxHumanFieldBytes || got != exact {
		t.Fatalf("exact byte-boundary list = %d bytes, want %d and intact", len(got), maxHumanFieldBytes)
	}

	tooLarge := strings.Repeat("x", maxHumanFieldBytes+1)
	got := boundedHumanList(1, "items", func(int) string { return tooLarge })
	assertBoundedListSuffix(t, got, 1, "items", 0)

	values := []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve", "thirteen"}
	got = boundedHumanList(len(values), "items", func(index int) string { return values[index] })
	if !strings.HasSuffix(got, "; showing 12 of 13 items; 1 omitted") || listShown(got) != 12 {
		t.Fatalf("item-limit list = %q; want twelve displayed items and an accurate suffix", got)
	}
}

func TestHumanListsDistinguishKnownEmptyAndUnknown(t *testing.T) {
	if got := intervalList(Null[[]LineInterval]()); got != "Unknown" {
		t.Fatalf("unknown intervals = %q, want Unknown", got)
	}
	if got := intervalList(Some([]LineInterval{})); got != "None observed (0 intervals)" {
		t.Fatalf("known-empty intervals = %q", got)
	}
	if got := integerList(Null[[]int64]()); got != "Unknown" {
		t.Fatalf("unknown insertion boundaries = %q, want Unknown", got)
	}
	if got := integerList(Some([]int64{})); got != "None observed (0 boundaries)" {
		t.Fatalf("known-empty insertion boundaries = %q", got)
	}
}

func TestSanitizerDistinguishesLiteralEscapeTextFromEscapedCharacters(t *testing.T) {
	literalControl := SanitizeTerminalText(`\u{1B}`, maxHumanFieldBytes)
	actualControl := SanitizeTerminalText("\x1b", maxHumanFieldBytes)
	if literalControl == actualControl || literalControl != `\\u{1B}` || actualControl != `\u{1B}` {
		t.Fatalf("literal and actual control renderings are ambiguous: literal=%q actual=%q", literalControl, actualControl)
	}

	literalByte := SanitizeTerminalText(`\xFF`, maxHumanFieldBytes)
	actualByte := SanitizeTerminalText(string([]byte{0xff}), maxHumanFieldBytes)
	if literalByte == actualByte || literalByte != `\\xFF` || actualByte != `\xFF` {
		t.Fatalf("literal and invalid-byte renderings are ambiguous: literal=%q actual=%q", literalByte, actualByte)
	}
}

func TestHumanRendererBoundsLargeIntervalAndBoundaryListsWithoutLosingCounts(t *testing.T) {
	path := structuralTestPath(t, "src/main.go")
	ancestor := structuralTestSHAForFixture(strings.Repeat("a", 40))
	value := buildHumanStructuralReport(t, buildTestStructuralFixture{
		original: ancestor, path: path, old: []byte("before\nold\nafter\n"),
		head: []byte("before\nnew\nafter\n"), patch: "@@ -2 +2 @@\n-old\n+new\n",
		additions: 1, deletions: 1, changes: 2, status: ports.ComparisonFileStatusModified,
	}, 2)
	const firstLine int64 = 1_000_000_000_000_000_000
	intervals := make([]LineInterval, 12)
	for index := range intervals {
		line := firstLine + int64(index*2)
		intervals[index] = LineInterval{line, line}
	}
	boundaries := make([]int64, 20)
	for index := range boundaries {
		boundaries[index] = 3_000_000_000_000_000_000 + int64(index)
	}
	record := &value.Records[0]
	record.Evidence.Classification = ClassificationChangeElsewhere
	record.Evidence.FileChanged = Some(true)
	record.Evidence.DirectOverlap = Some(false)
	record.Evidence.NearestChangedOldLineDistance = Some[int64](firstLine - record.Anchor.End.Value)
	record.Evidence.NearestChangedOldLines = Some([]LineInterval{intervals[0]})
	record.Evidence.ChangedOldRanges = Some(intervals)
	record.Evidence.InsertionBoundaries = Some(boundaries)
	record.Evidence.AdjacentInsertion = Some(false)
	if err := value.Validate(); err != nil {
		t.Fatalf("dense structural list fixture is invalid: %v", err)
	}

	for name, render := range map[string]func(Report) (string, error){"terminal": RenderTerminal, "markdown": RenderMarkdown} {
		rendered, err := render(value)
		if err != nil {
			t.Fatalf("%s render failed: %v", name, err)
		}
		for _, check := range []struct {
			label    string
			total    int
			itemName string
		}{
			{label: "Changed old-line intervals", total: len(intervals), itemName: "intervals"},
			{label: "Insertion boundaries", total: len(boundaries), itemName: "boundaries"},
		} {
			got := humanListFieldValue(t, rendered, name, check.label)
			shown := listShown(got)
			assertBoundedListSuffix(t, got, check.total, check.itemName, shown)
			if len(got) > maxHumanFieldBytes {
				t.Errorf("%s %q field is %d bytes, want <= %d", name, check.label, len(got), maxHumanFieldBytes)
			}
		}
		gotIntervals := humanListFieldValue(t, rendered, name, "Changed old-line intervals")
		if !strings.Contains(gotIntervals, fmt.Sprint(firstLine)) || strings.Contains(gotIntervals, fmt.Sprint(intervals[len(intervals)-1][0])) {
			t.Errorf("%s interval abbreviation did not keep a whole prefix: %q", name, gotIntervals)
		}
	}
}

func TestHumanRendererBoundsLongReasonsAndKeepsJSONMetadataUnchanged(t *testing.T) {
	value := buildHumanUnsafeReport(t)
	value.Coverage.Reasons = []Reason{
		ReasonMissingOriginalCommit, ReasonUnsupportedAnchorSide, ReasonUnsupportedSubject, ReasonInvalidAnchorRange,
		ReasonDivergedHistory, ReasonBaselineUnavailable, ReasonPatchMissing, ReasonPatchMismatch,
		ReasonPermissionDenied, ReasonRateLimited, ReasonUnmatchedComment, ReasonIdentityConflict,
		ReasonBinaryOrUnsupportedEncoding, ReasonNotFoundOrHidden, ReasonLimitExceeded,
		ReasonInvalidResponse, ReasonTransientFailure, ReasonAPIVersionUnsupported,
		ReasonUnsupportedRename, ReasonUnsupportedFileType, ReasonFileRemoved,
	}
	sort.Slice(value.Coverage.Reasons, func(left, right int) bool { return value.Coverage.Reasons[left] < value.Coverage.Reasons[right] })
	record := &value.Records[0]
	record.Provenance.Sources = []Source{
		SourceRESTPR, SourceRESTComments, SourceGraphQLThreads, SourceRESTCompare,
		SourceRESTContents, SourceRESTGitTree, SourceRESTGitBlob, SourceRESTGitCommit,
	}
	sort.Slice(record.Provenance.Sources, func(left, right int) bool { return record.Provenance.Sources[left] < record.Provenance.Sources[right] })
	if err := value.Validate(); err != nil {
		t.Fatalf("long-list report fixture is invalid: %v", err)
	}
	before, err := Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	for name, render := range map[string]func(Report) (string, error){"terminal": RenderTerminal, "markdown": RenderMarkdown} {
		rendered, err := render(value)
		if err != nil {
			t.Fatalf("%s render failed: %v", name, err)
		}
		reasons := humanListFieldValue(t, rendered, name, "Global reasons")
		assertBoundedListSuffix(t, reasons, len(value.Coverage.Reasons), "reasons", listShown(reasons))
		sources := humanListFieldValue(t, rendered, name, "Source endpoint identities")
		if len(sources) > maxHumanFieldBytes || strings.Contains(sources, "showing") || strings.Count(sources, ", ")+1 != len(record.Provenance.Sources) {
			t.Errorf("%s full unique source list was changed or omitted: %q", name, sources)
		}
	}
	after, err := Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("human rendering changed the JSON DTO bytes")
	}
	decoded, err := Decode(after)
	if err != nil || decoded.Records[0].RecordID != value.Records[0].RecordID {
		t.Fatalf("strict JSON decode changed hostile original metadata: err=%v id=%q", err, decoded.Records[0].RecordID)
	}
}

func TestHumanNullableStringDistinguishesLiteralUnknownFromUnavailable(t *testing.T) {
	value := buildHumanUnsafeReport(t)
	value.Records[0].ThreadID = Some("Unknown")
	value.Records[0].CommentNodeID = Null[string]()
	if err := value.Validate(); err != nil {
		t.Fatalf("Unknown metadata fixture is invalid: %v", err)
	}

	for name, render := range map[string]func(Report) (string, error){"terminal": RenderTerminal, "markdown": RenderMarkdown} {
		rendered, err := render(value)
		if err != nil {
			t.Fatalf("%s render failed: %v", name, err)
		}
		literal := humanListFieldValue(t, rendered, name, "Thread identity")
		unavailable := humanListFieldValue(t, rendered, name, "Comment node identity")
		if literal != `"Unknown"` || unavailable != "Unknown" {
			t.Errorf("%s conflated literal metadata and an unavailable observation: literal=%q unavailable=%q", name, literal, unavailable)
		}
	}
}

func humanListFieldValue(t *testing.T, rendered, format, label string) string {
	t.Helper()
	prefix := label + ": "
	if format == "markdown" {
		prefix = "- **" + label + ":** "
	}
	var values []string
	for _, line := range strings.Split(rendered, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			value := strings.TrimPrefix(line, prefix)
			if format == "markdown" {
				first, last := strings.Index(value, "`"), strings.LastIndex(value, "`")
				if first < 0 || last <= first {
					t.Fatalf("Markdown list field %q is not a literal code span: %q", label, value)
				}
				value = value[first+1 : last]
			}
			values = append(values, value)
		}
	}
	if len(values) != 1 {
		t.Fatalf("rendered %s has %d values for list field %q", format, len(values), label)
	}
	return values[0]
}

func assertBoundedListSuffix(t *testing.T, got string, total int, itemName string, shown int) {
	t.Helper()
	if len(got) > maxHumanFieldBytes {
		t.Fatalf("list is %d bytes, want <= %d: %q", len(got), maxHumanFieldBytes, got)
	}
	prefix := "; "
	if shown == 0 {
		prefix = ""
	}
	if shown < 0 || shown > total || !strings.HasSuffix(got,
		fmt.Sprintf("%sshowing %d of %d %s; %d omitted", prefix, shown, total, itemName, total-shown)) {
		t.Fatalf("list suffix does not describe the displayed elements: total=%d shown=%d got=%q", total, shown, got)
	}
}

func listShown(value string) int {
	if marker := strings.Index(value, "; showing "); marker >= 0 {
		value = value[:marker]
	}
	if value == "" {
		return 0
	}
	return strings.Count(value, ", ") + 1
}
