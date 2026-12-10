package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/github"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
	"github.com/AliMoharramy/gh-reviewproof/internal/report"
)

type structuralCLIExpectation struct {
	classification report.Classification
	status         report.ReportStatus
	evidence       report.Evidence
	rangeCoverage  report.CoverageState
	relation       report.Relation
	path           string
	start          int64
	end            int64
	original       domain.SHA
	head           domain.SHA
	oldBlob        report.Nullable[string]
	headBlob       report.Nullable[string]
	reasons        []report.Reason
	showReasons    []string
}

func TestStructuralCLIClassificationMatrixAcrossFormats(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)

	tests := []struct {
		name        string
		fixture     *syntheticEvidenceFixture
		expectation structuralCLIExpectation
	}{
		{
			name: "range overlap",
			fixture: newSyntheticModifiedEvidence(t, original, head, "src/overlap.go", 2, 2,
				[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"), "@@ -2 +2 @@\n-old\n+new\n", 1, 1),
			expectation: structuralCLIExpectation{
				classification: report.ClassificationRangeOverlap, status: report.ReportComplete,
				evidence: report.Evidence{
					Classification: report.ClassificationRangeOverlap, FileChanged: report.Some(true),
					DirectOverlap: report.Some(true), NearestChangedOldLineDistance: report.Some[int64](0),
					NearestChangedOldLines: report.Some([]report.LineInterval{{2, 2}}),
					ChangedOldRanges:       report.Some([]report.LineInterval{{2, 2}}),
					InsertionBoundaries:    report.Some([]int64{}), AdjacentInsertion: report.Some(false),
					PatchVerification: report.PatchLineReconstructionVerified,
				}, rangeCoverage: report.CoverageComplete, relation: report.RelationAncestor,
				path: "src/overlap.go", start: 2, end: 2, original: original, head: head,
				oldBlob:  report.Some(syntheticGitBlobSHA([]byte("before\nold\nafter\n")).String()),
				headBlob: report.Some(syntheticGitBlobSHA([]byte("before\nnew\nafter\n")).String()),
			},
		},
		{
			name: "adjacent insertion",
			fixture: newSyntheticModifiedEvidence(t, original, head, "src/insert.go", 1, 1,
				[]byte("one\ntwo\n"), []byte("zero\none\ntwo\n"), "@@ -0,0 +1 @@\n+zero\n", 1, 0),
			expectation: structuralCLIExpectation{
				classification: report.ClassificationAdjacentInsert, status: report.ReportComplete,
				evidence: report.Evidence{
					Classification: report.ClassificationAdjacentInsert, FileChanged: report.Some(true),
					DirectOverlap: report.Some(false), NearestChangedOldLineDistance: report.Null[int64](),
					NearestChangedOldLines: report.Some([]report.LineInterval{}),
					ChangedOldRanges:       report.Some([]report.LineInterval{}), InsertionBoundaries: report.Some([]int64{0}),
					AdjacentInsertion: report.Some(true), PatchVerification: report.PatchLineReconstructionVerified,
				}, rangeCoverage: report.CoverageComplete, relation: report.RelationAncestor,
				path: "src/insert.go", start: 1, end: 1, original: original, head: head,
				oldBlob:  report.Some(syntheticGitBlobSHA([]byte("one\ntwo\n")).String()),
				headBlob: report.Some(syntheticGitBlobSHA([]byte("zero\none\ntwo\n")).String()),
			},
		},
		{
			name: "change elsewhere",
			fixture: newSyntheticModifiedEvidence(t, original, head, "src/elsewhere.go", 3, 3,
				[]byte("one\ntwo\nthree\n"), []byte("ONE\ntwo\nthree\n"),
				"@@ -1,3 +1,3 @@\n-one\n+ONE\n two\n three\n", 1, 1),
			expectation: structuralCLIExpectation{
				classification: report.ClassificationChangeElsewhere, status: report.ReportComplete,
				evidence: report.Evidence{
					Classification: report.ClassificationChangeElsewhere, FileChanged: report.Some(true),
					DirectOverlap: report.Some(false), NearestChangedOldLineDistance: report.Some[int64](2),
					NearestChangedOldLines: report.Some([]report.LineInterval{{1, 1}}),
					ChangedOldRanges:       report.Some([]report.LineInterval{{1, 1}}),
					InsertionBoundaries:    report.Some([]int64{}), AdjacentInsertion: report.Some(false),
					PatchVerification: report.PatchLineReconstructionVerified,
				}, rangeCoverage: report.CoverageComplete, relation: report.RelationAncestor,
				path: "src/elsewhere.go", start: 3, end: 3, original: original, head: head,
				oldBlob:  report.Some(syntheticGitBlobSHA([]byte("one\ntwo\nthree\n")).String()),
				headBlob: report.Some(syntheticGitBlobSHA([]byte("ONE\ntwo\nthree\n")).String()),
			},
		},
		{
			name:    "file unchanged",
			fixture: newSyntheticUnchangedEvidence(t, "src/unchanged.go", 2, []byte("one\ntwo\n")),
			expectation: structuralCLIExpectation{
				classification: report.ClassificationFileUnchanged, status: report.ReportComplete,
				evidence: report.Evidence{
					Classification: report.ClassificationFileUnchanged, FileChanged: report.Some(false),
					DirectOverlap: report.Some(false), NearestChangedOldLineDistance: report.Null[int64](),
					NearestChangedOldLines: report.Some([]report.LineInterval{}),
					ChangedOldRanges:       report.Some([]report.LineInterval{}), InsertionBoundaries: report.Some([]int64{}),
					AdjacentInsertion: report.Some(false), PatchVerification: report.PatchIdenticalBytesVerified,
				}, rangeCoverage: report.CoverageComplete, relation: report.RelationIdentical,
				path: "src/unchanged.go", start: 2, end: 2, original: head, head: head,
				oldBlob:  report.Some(syntheticGitBlobSHA([]byte("one\ntwo\n")).String()),
				headBlob: report.Some(syntheticGitBlobSHA([]byte("one\ntwo\n")).String()),
			},
		},
		{
			name: "file renamed",
			fixture: newSyntheticRenameEvidence(t, original, head, "src/old.go", "src/new.go", 1, 1,
				[]byte("old name\n"), []byte("new name\n")),
			expectation: structuralCLIExpectation{
				classification: report.ClassificationFileRenamed, status: report.ReportPartial,
				evidence: report.Evidence{
					Classification: report.ClassificationFileRenamed, FileChanged: report.Some(true),
					DirectOverlap: report.Null[bool](), NearestChangedOldLineDistance: report.Null[int64](),
					NearestChangedOldLines: report.Null[[]report.LineInterval](),
					ChangedOldRanges:       report.Null[[]report.LineInterval](), InsertionBoundaries: report.Null[[]int64](),
					AdjacentInsertion: report.Null[bool](), PatchVerification: report.PatchNotApplicable,
				}, rangeCoverage: report.CoveragePartial, relation: report.RelationAncestor,
				path: "src/old.go", start: 1, end: 1, original: original, head: head,
				oldBlob:     report.Some(syntheticGitBlobSHA([]byte("old name\n")).String()),
				headBlob:    report.Some(syntheticGitBlobSHA([]byte("new name\n")).String()),
				reasons:     []report.Reason{report.ReasonBaselineUnavailable, report.ReasonUnsupportedRename},
				showReasons: []string{"Original file baseline unavailable", "File rename is observed; range mapping is unsupported"},
			},
		},
		{
			name:    "file removed",
			fixture: newSyntheticRemovalEvidence(t, original, head, "src/removed.go", 1, 1, []byte("old line\n")),
			expectation: structuralCLIExpectation{
				classification: report.ClassificationFileRemoved, status: report.ReportPartial,
				evidence: report.Evidence{
					Classification: report.ClassificationFileRemoved, FileChanged: report.Some(true),
					DirectOverlap: report.Null[bool](), NearestChangedOldLineDistance: report.Null[int64](),
					NearestChangedOldLines: report.Null[[]report.LineInterval](),
					ChangedOldRanges:       report.Null[[]report.LineInterval](), InsertionBoundaries: report.Null[[]int64](),
					AdjacentInsertion: report.Null[bool](), PatchVerification: report.PatchNotApplicable,
				}, rangeCoverage: report.CoveragePartial, relation: report.RelationAncestor,
				path: "src/removed.go", start: 1, end: 1, original: original, head: head,
				oldBlob:  report.Some(syntheticGitBlobSHA([]byte("old line\n")).String()),
				headBlob: report.Null[string](), reasons: []report.Reason{report.ReasonBaselineUnavailable, report.ReasonFileRemoved},
				showReasons: []string{"Original file baseline unavailable", "File removal is observed"},
			},
		},
		{
			name: "unknown comparison failure",
			fixture: newSyntheticComparisonFailureEvidence(t, original, head, "src/unknown.go", 2, 2,
				ports.ComparisonFailureUnsupportedAPIVersion),
			expectation: structuralCLIExpectation{
				classification: report.ClassificationUnknown, status: report.ReportPartial,
				evidence: report.Evidence{
					Classification: report.ClassificationUnknown, FileChanged: report.Null[bool](),
					DirectOverlap: report.Null[bool](), NearestChangedOldLineDistance: report.Null[int64](),
					NearestChangedOldLines: report.Null[[]report.LineInterval](),
					ChangedOldRanges:       report.Null[[]report.LineInterval](), InsertionBoundaries: report.Null[[]int64](),
					AdjacentInsertion: report.Null[bool](), PatchVerification: report.PatchUnavailable,
				}, rangeCoverage: report.CoverageUnknown, relation: report.RelationUnknown,
				path: "src/unknown.go", start: 2, end: 2, original: original, head: head,
				reasons:     []report.Reason{report.ReasonAPIVersionUnsupported, report.ReasonBaselineUnavailable},
				showReasons: []string{"GitHub API version is unsupported", "Original file baseline unavailable"},
			},
		},
	}

	var parity []report.Report
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var formatReports []report.Report
			stableRecordID := ""
			for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
				t.Run(string(format), func(t *testing.T) {
					runtime, counters := syntheticInspectRuntime(t)
					counters.rows = []syntheticReviewRow{structuralReviewRow("42", domain.KnownObservation(false), test.fixture)}
					stdout, stderr, code := runStructuralCLI(t, runtime, format)
					if code != statusExitCode(test.expectation.status) || stderr != "" {
						t.Fatalf("%s result: exit=%d stderr=%q stdout bytes=%d", format, code, stderr, len(stdout))
					}
					value := onlyBuiltReport(t, counters)
					assertStructuralRecord(t, value, test.expectation, "42")
					if format == formatJSON {
						decoded, err := report.Decode([]byte(stdout))
						if err != nil {
							t.Fatalf("strict JSON decode failed: %v", err)
						}
						if err := decoded.Validate(); err != nil || !reflect.DeepEqual(decoded, value) {
							t.Fatalf("JSON report differs from actual C18 build: validate=%v", err)
						}
					} else {
						assertHumanStructuralOutput(t, stdout, string(format), value, test.expectation)
					}
					formatReports = append(formatReports, value)
					if stableRecordID == "" {
						stableRecordID = value.Records[0].RecordID
					} else if value.Records[0].RecordID != stableRecordID {
						t.Fatalf("record identity changed across formats: %q != %q", value.Records[0].RecordID, stableRecordID)
					}
					if int(counters.provider.comparisonCalls.Load()) != expectedCompareCalls(test.fixture) {
						t.Fatalf("comparison calls = %d, want %d", counters.provider.comparisonCalls.Load(), expectedCompareCalls(test.fixture))
					}
					assertSyntheticOwnershipReleased(t, counters, true)
				})
			}
			if len(formatReports) != 3 || !reflect.DeepEqual(formatReports[0], formatReports[1]) ||
				!reflect.DeepEqual(formatReports[0], formatReports[2]) {
				t.Fatalf("%s format selection changed the validated report facts", test.name)
			}
			parity = append(parity, formatReports[0])
		})
	}
	if len(parity) != len(tests) {
		t.Fatalf("classification matrix covered %d cases, want %d", len(parity), len(tests))
	}
}

func TestStructuralCLIUnavailableAbsenceAndUnsupportedObjectStayUnknown(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	old := []byte("old line\n")
	tests := []struct {
		name    string
		fixture *syntheticEvidenceFixture
		forbid  report.Reason
		expect  report.Reason
	}{
		{
			name:    "generic unavailable response cannot prove removal",
			fixture: newSyntheticUnavailableRemovalEvidence(t, original, head, "src/unavailable.go", 1, 1, old),
			forbid:  report.ReasonFileRemoved,
		},
		{
			name: "unsupported symlink remains unknown",
			fixture: newSyntheticUnsupportedObjectEvidence(t, original, head, "src/link.go", 2, 2,
				[]byte("before\nold\nafter\n"), []byte("target\n"), "@@ -2 +2 @@\n-old\n+target\n"),
			expect: report.ReasonUnsupportedFileType,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.rows = []syntheticReviewRow{structuralReviewRow("51", domain.KnownObservation(false), test.fixture)}
			stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
			if code != 3 || stderr != "" {
				t.Fatalf("result: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
			}
			value := onlyBuiltReport(t, counters)
			record := value.Records[0]
			if record.Evidence.Classification != report.ClassificationUnknown || record.Evidence.FileChanged.Known ||
				record.Evidence.DirectOverlap.Known || record.Evidence.NearestChangedOldLineDistance.Known ||
				record.Evidence.ChangedOldRanges.Known || containsReportReason(record.Coverage.Reasons, test.forbid) ||
				test.expect != "" && !containsReportReason(record.Coverage.Reasons, test.expect) {
				t.Fatalf("unverified file state established a structural verdict: %#v", record)
			}
			if _, err := report.Decode([]byte(stdout)); err != nil {
				t.Fatalf("strict JSON decode failed: %v", err)
			}
			assertSyntheticOwnershipReleased(t, counters, true)
		})
	}
}

func TestStructuralCLIAggregatesExactFileGroupsAndKeepsRecordIdentity(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	first := newSyntheticModifiedEvidence(t, original, head, "src/shared.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"), "@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	second := newSyntheticModifiedEvidence(t, original, head, "src/other.go", 3, 3,
		[]byte("one\ntwo\nthree\n"), []byte("ONE\ntwo\nthree\n"),
		"@@ -1,3 +1,3 @@\n-one\n+ONE\n two\n three\n", 1, 1)
	runtime, counters := syntheticInspectRuntime(t)
	counters.rows = []syntheticReviewRow{
		structuralReviewRow("61", domain.KnownObservation(false), first),
		structuralReviewRow("62", domain.KnownObservation(false), first),
		structuralReviewRow("63", domain.KnownObservation(false), second),
	}
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	if code != 0 || stderr != "" {
		t.Fatalf("multi-file integration: exit=%d stderr=%q", code, stderr)
	}
	value := onlyBuiltReport(t, counters)
	if value.Coverage.ReportStatus != report.ReportComplete || value.Coverage.ObservedRecordCount != 3 ||
		value.Coverage.SelectedRecordCount != 3 || value.Coverage.OmittedRecordCount != 0 ||
		len(value.Records) != 3 || counters.provider.comparisonCalls.Load() != 1 || counters.provider.fileCalls.Load() != 4 {
		t.Fatalf("file grouping or report counts = records:%d coverage:%+v compare:%d files:%d",
			len(value.Records), value.Coverage, counters.provider.comparisonCalls.Load(), counters.provider.fileCalls.Load())
	}
	seenIDs := make(map[string]bool, len(value.Records))
	seenComments := make(map[string]bool, len(value.Records))
	for _, record := range value.Records {
		if seenIDs[record.RecordID] || seenComments[record.CommentID.Value] {
			t.Fatalf("distinct selected root identity collapsed: record=%#v", record)
		}
		seenIDs[record.RecordID] = true
		seenComments[record.CommentID.Value] = true
	}
	if !seenComments["61"] || !seenComments["62"] || !seenComments["63"] {
		t.Fatalf("multi-record group lost a logical identity: %#v", seenComments)
	}
	decoded, err := report.Decode([]byte(stdout))
	if err != nil || !reflect.DeepEqual(decoded, value) {
		t.Fatalf("multi-record JSON did not preserve the built report: %v", err)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestStructuralCLIUnresolvedFilterPreservesOmittedLimitationsAndUnknownState(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	selected := newSyntheticModifiedEvidence(t, original, head, "src/selected.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"), "@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	omitted := newSyntheticRemovalEvidence(t, original, head, "src/omitted.go", 1, 1, []byte("old\n"))
	unknownOriginal := syntheticSHA(t, strings.Repeat("b", 40))
	unknown := newSyntheticComparisonFailureEvidence(t, unknownOriginal, head, "src/unknown.go", 2, 2,
		ports.ComparisonFailureUnsupportedAPIVersion)
	runtime, counters := syntheticInspectRuntime(t)
	counters.rows = []syntheticReviewRow{
		structuralReviewRow("71", domain.KnownObservation(false), selected),
		structuralReviewRow("72", domain.KnownObservation(true), omitted),
		structuralReviewRow("73", domain.NullObservation[bool](), unknown),
	}
	build := runtime.build
	var omittedStructuralReasons []domain.Reason
	omittedWasRemoved, omittedFileChanged := false, false
	runtime.build = func(finalized *app.FinalizedResult, version string, unresolved bool) (report.Report, error) {
		for index := 0; index < finalized.RecordCount(); index++ {
			record, ok := finalized.RecordAt(index)
			if !ok {
				continue
			}
			review := record.Review()
			if !review.Identity.RESTID.Known() || review.Identity.RESTID.Value != "72" {
				continue
			}
			evidence := record.Evidence()
			omittedStructuralReasons = evidence.Reasons()
			fileChanged := evidence.FileChanged()
			omittedWasRemoved = evidence.Classification() == domain.EvidenceFileRemoved
			omittedFileChanged = fileChanged.Known() && fileChanged.Value
		}
		return build(finalized, version, unresolved)
	}
	stdout, stderr, code := runStructuralCLIArgs(t, runtime, formatJSON, "--unresolved")
	if code != 3 || stderr != "" {
		t.Fatalf("unresolved filter result: exit=%d stderr=%q", code, stderr)
	}
	value := onlyBuiltReport(t, counters)
	if !value.Coverage.UnresolvedFilter || value.Coverage.ObservedRecordCount != 3 ||
		value.Coverage.SelectedRecordCount != 2 || value.Coverage.OmittedRecordCount != 1 || len(value.Records) != 2 ||
		value.Coverage.ReportStatus != report.ReportPartial || !omittedWasRemoved || !omittedFileChanged ||
		!containsDomainReason(omittedStructuralReasons, domain.ReasonBaselineUnavailable) {
		t.Fatalf("filter changed full counts or erased omitted structural limitation: coverage=%+v records=%d removed=%t changed=%t omitted-reasons=%v",
			value.Coverage, len(value.Records), omittedWasRemoved, omittedFileChanged, omittedStructuralReasons)
	}
	selectedComments := map[string]bool{}
	for _, record := range value.Records {
		selectedComments[record.CommentID.Value] = true
	}
	if !selectedComments["71"] || !selectedComments["73"] || selectedComments["72"] {
		t.Fatalf("unresolved filter did not retain false/null and omit true: %#v", selectedComments)
	}
	decoded, err := report.Decode([]byte(stdout))
	if err != nil || !reflect.DeepEqual(decoded, value) {
		t.Fatalf("filtered JSON report differs from actual build: %v", err)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestStructuralCLIRestartUsesOnlySecondVerifiedEvidence(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	first := newSyntheticModifiedEvidence(t, original, syntheticSHAFromConstant(syntheticInitialHead), "src/restart.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"), "@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	second := newSyntheticModifiedEvidence(t, original, syntheticSHAFromConstant(syntheticRestartHead), "src/restart.go", 3, 3,
		[]byte("before\nold\nafter\n"), []byte("ONE\nold\nafter\n"),
		"@@ -1,3 +1,3 @@\n-before\n+ONE\n old\n after\n", 1, 1)
	rows := []syntheticReviewRow{
		structuralReviewRow("81", domain.KnownObservation(true), first),
		structuralReviewRow("81", domain.KnownObservation(false), second),
	}
	runtime, counters := syntheticInspectRuntime(t)
	counters.rows = rows[:1]
	counters.attemptRows = [][]syntheticReviewRow{rows[:1], rows[1:]}
	counters.allowRestart = true
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	if code != 0 || stderr != "" {
		t.Fatalf("verified restart result: exit=%d stderr=%q", code, stderr)
	}
	value := onlyBuiltReport(t, counters)
	if counters.attemptCount != 2 || !counters.restartPerformed || counters.provider.budget.AttemptIndex() != 1 ||
		counters.provider.comparisonCalls.Load() != 2 || value.HeadSHA != syntheticRestartHead ||
		value.Records[0].Evidence.Classification != report.ClassificationChangeElsewhere ||
		!reflect.DeepEqual(value.Records[0].Evidence.ChangedOldRanges, report.Some([]report.LineInterval{{1, 1}})) ||
		value.Records[0].Provenance.HeadBlob.Value != syntheticGitBlobSHA([]byte("ONE\nold\nafter\n")).String() ||
		value.Records[0].PlatformState.Resolved != report.Some(false) || value.Coverage.ReportStatus != report.ReportComplete {
		t.Fatalf("restart published stale or incomplete evidence: attempts=%d restarted=%t report=%#v",
			counters.attemptCount, counters.restartPerformed, value)
	}
	if counters.provider.budget.comments.Admitted() != 4 || counters.provider.budget.threads.Admitted() != 2 ||
		counters.accounting.Count != 2 || counters.accounting.Total != counters.provider.budget.RequestCount() {
		t.Fatalf("restart reset quota or request accounting: comments=%d threads=%d accounting=%+v requests=%d",
			counters.provider.budget.comments.Admitted(), counters.provider.budget.threads.Admitted(),
			counters.accounting, counters.provider.budget.RequestCount())
	}
	decoded, err := report.Decode([]byte(stdout))
	if err != nil || !reflect.DeepEqual(decoded, value) {
		t.Fatalf("restart JSON did not round-trip: %v", err)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestStructuralCLIPersistentHeadChangeClearsSecondAttemptEvidence(t *testing.T) {
	runtime, counters := structuralRestartRuntime(t)
	counters.persistentHeadChange = true
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	if code != 3 || stderr != "" {
		t.Fatalf("persistent-change result: exit=%d stderr=%q", code, stderr)
	}
	value := onlyBuiltReport(t, counters)
	record := value.Records[0]
	if counters.attemptCount != 2 || !counters.restartPerformed || value.Coverage.HeadConsistency != report.HeadChanged ||
		value.RecheckedHeadSHA != report.Some("fedcbafedcbafedcbafedcbafedcbafedcbafedc") ||
		record.Evidence.Classification != report.ClassificationUnknown || record.Evidence.FileChanged.Known ||
		record.Evidence.DirectOverlap.Known || record.Evidence.NearestChangedOldLineDistance.Known ||
		record.Evidence.NearestChangedOldLines.Known || record.Evidence.ChangedOldRanges.Known ||
		record.Evidence.InsertionBoundaries.Known || record.Evidence.AdjacentInsertion.Known ||
		!containsReportReason(record.Coverage.Reasons, report.ReasonHeadChanged) ||
		!containsReportReason(value.Coverage.Reasons, report.ReasonHeadChanged) {
		t.Fatalf("head mismatch retained evidence from a prior attempt: report=%#v", value)
	}
	if _, err := report.Decode([]byte(stdout)); err != nil {
		t.Fatalf("strict Decode rejected partial restart report: %v", err)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestStructuralCLIFailedFinalHeadRecheckClearsVerifiedEvidence(t *testing.T) {
	runtime, counters := structuralRestartRuntime(t)
	counters.failFinalHeadCall = 2
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	if code != 3 || stderr != "" {
		t.Fatalf("failed final-head result: exit=%d stderr=%q", code, stderr)
	}
	value := onlyBuiltReport(t, counters)
	record := value.Records[0]
	if counters.attemptCount != 2 || !counters.restartPerformed || value.Coverage.HeadConsistency != report.HeadUnverified ||
		value.RecheckedHeadSHA.Known || record.Evidence.Classification != report.ClassificationUnknown ||
		record.Evidence.FileChanged.Known || record.Evidence.DirectOverlap.Known ||
		record.Evidence.NearestChangedOldLineDistance.Known || record.Evidence.ChangedOldRanges.Known ||
		!containsReportReason(record.Coverage.Reasons, report.ReasonHeadRecheckFailed) ||
		!containsReportReason(value.Coverage.Reasons, report.ReasonHeadRecheckFailed) {
		t.Fatalf("failed recheck retained verified attempt facts: report=%#v", value)
	}
	if _, err := report.Decode([]byte(stdout)); err != nil {
		t.Fatalf("strict Decode rejected unverified report: %v", err)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestStructuralCLIFatalVisibilityAfterEvidenceAcquisitionDoesNotBuild(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	fixture := newSyntheticModifiedEvidence(t, original, syntheticSHAFromConstant(syntheticInitialHead), "src/private.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"), "@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	runtime, counters := syntheticInspectRuntime(t)
	counters.rows = []syntheticReviewRow{structuralReviewRow("91", domain.KnownObservation(false), fixture)}
	counters.failVisibility = true
	counters.requestDiagnostics = []github.RequestDiagnostic{{
		Operation: github.OperationRepository, StatusCode: 401, Retries: 0, ErrorClass: github.ErrorAuthenticationRejected,
	}}
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	if code != 1 || stdout != "" || stderr != "public visibility could not be confirmed; no report produced\n" ||
		counters.build.Load() != 0 || counters.provider.comparisonCalls.Load() != 1 || counters.provider.fileCalls.Load() != 2 {
		t.Fatalf("fatal final visibility did not follow successful structural acquisition: exit=%d stdout=%q stderr=%q build=%d compare=%d files=%d",
			code, stdout, stderr, counters.build.Load(), counters.provider.comparisonCalls.Load(), counters.provider.fileCalls.Load())
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestFinalizedFailureUsesSpecificTerminalIdentityRequestDiagnostics(t *testing.T) {
	cases := []struct {
		name      string
		failure   ports.AcquisitionFailureKind
		operation github.Operation
		status    int
		class     github.ErrorClass
		want      string
	}{
		{name: "authentication rejected", failure: ports.FailureAuthenticationRejected, operation: github.OperationRepository,
			status: 401, class: github.ErrorAuthenticationRejected,
			want: "GitHub rejected authentication during repository lookup (HTTP 401, 0 retries)\n"},
		{name: "permission denied", failure: ports.FailurePermissionDenied, operation: github.OperationPullRequest,
			status: 403, class: github.ErrorPermissionDenied,
			want: "GitHub denied permission for the request during pull request lookup (HTTP 403, 0 retries)\n"},
		{name: "not found or hidden", failure: ports.FailureNotFoundOrHidden, operation: github.OperationPullRequest,
			status: 404, class: github.ErrorNotFoundOrHidden,
			want: "the requested GitHub resource was not found or is hidden during pull request lookup (HTTP 404, 0 retries)\n"},
		{name: "unsupported API version", failure: ports.FailureUnsupportedAPIVersion, operation: github.OperationPullRequest,
			status: 415, class: github.ErrorUnsupportedAPIVersion,
			want: "the GitHub API version is unsupported during pull request lookup (HTTP 415, 0 retries)\n"},
		{name: "transport security", failure: ports.FailureTransportSecurity, operation: github.OperationRepository,
			status: 0, class: github.ErrorTransportSecurity,
			want: "a GitHub request failed a transport security check during repository lookup (0 retries)\n"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.failInitialAcquisition = true
			counters.initialAcquisitionFailure = test.failure
			counters.initialFailureOperation = test.operation
			counters.requestDiagnostics = []github.RequestDiagnostic{{
				Operation: test.operation, StatusCode: test.status, Retries: 0, ErrorClass: test.class,
			}}
			stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
			if code != 1 || stdout != "" || stderr != test.want || counters.build.Load() != 0 {
				t.Fatalf("fatal diagnostic result: exit=%d stdout=%q stderr=%q build=%d, want stderr=%q",
					code, stdout, stderr, counters.build.Load(), test.want)
			}
			assertSyntheticOwnershipReleased(t, counters, false)
		})
	}
}

func TestFinalizedFailureDoesNotAttributeHistoricalOrUntrustedDiagnostics(t *testing.T) {
	cases := []struct {
		name         string
		initialError bool
		requestCount int
		diagnostics  []github.RequestDiagnostic
	}{
		{name: "no request evidence", initialError: true},
		{name: "unknown class canary", initialError: true, diagnostics: []github.RequestDiagnostic{{
			Operation: github.Operation("raw-token-canary"), ErrorClass: github.ErrorClass("provider-secret-canary"),
		}}},
		{name: "historical transient then invariant", requestCount: 1, diagnostics: []github.RequestDiagnostic{{
			Operation: github.OperationRepository, Retries: 0, ErrorClass: github.ErrorTransientTransport,
		}}},
		{name: "multiple diagnostics", initialError: true, diagnostics: []github.RequestDiagnostic{
			{Operation: github.OperationRepository, Retries: 0, ErrorClass: github.ErrorTransientTransport},
			{Operation: github.OperationPullRequest, StatusCode: 401, Retries: 0, ErrorClass: github.ErrorAuthenticationRejected},
		}},
		{name: "non-identity endpoint", initialError: true, diagnostics: []github.RequestDiagnostic{{
			Operation: github.OperationReviewComments, StatusCode: 403, Retries: 0, ErrorClass: github.ErrorPermissionDenied,
		}}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.failInitialAcquisition = test.initialError
			counters.invalidInitialIdentity = !test.initialError
			counters.priorRecoverableRequestCount = test.requestCount
			counters.requestDiagnostics = test.diagnostics
			stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
			if code != 1 || stdout != "" || stderr != "inspection failed; no report produced\n" ||
				strings.Contains(stderr, "canary") || counters.build.Load() != 0 {
				t.Fatalf("unattributed failure was unsafe or specific: exit=%d stdout=%q stderr=%q build=%d",
					code, stdout, stderr, counters.build.Load())
			}
			assertSyntheticOwnershipReleased(t, counters, false)
		})
	}
}

func TestContextFailureTakesPrecedenceOverTypedRequestDiagnostics(t *testing.T) {
	counters := &syntheticInspectCounters{requestDiagnostics: []github.RequestDiagnostic{{
		Operation: github.OperationRepository, StatusCode: 401, Retries: 0, ErrorClass: github.ErrorAuthenticationRejected,
	}}}
	budget := &syntheticInvocationBudget{counters: counters}
	for _, test := range []struct {
		name string
		err  error
		want string
	}{
		{name: "cancellation", err: context.Canceled, want: "inspection canceled\n"},
		{name: "deadline", err: context.DeadlineExceeded, want: "inspection deadline exceeded\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := finalizedFailureDiagnostic(nil, budget, test.err); got != test.want {
				t.Fatalf("context diagnostic = %q, want %q", got, test.want)
			}
		})
	}
}

func structuralRestartRuntime(t *testing.T) (inspectRuntime, *syntheticInspectCounters) {
	t.Helper()
	original := syntheticSHA(t, strings.Repeat("a", 40))
	first := newSyntheticModifiedEvidence(t, original, syntheticSHAFromConstant(syntheticInitialHead), "src/restart.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"), "@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	second := newSyntheticModifiedEvidence(t, original, syntheticSHAFromConstant(syntheticRestartHead), "src/restart.go", 3, 3,
		[]byte("before\nold\nafter\n"), []byte("ONE\nold\nafter\n"),
		"@@ -1,3 +1,3 @@\n-before\n+ONE\n old\n after\n", 1, 1)
	runtime, counters := syntheticInspectRuntime(t)
	rows := []syntheticReviewRow{
		structuralReviewRow("82", domain.KnownObservation(true), first),
		structuralReviewRow("82", domain.KnownObservation(false), second),
	}
	counters.rows = rows[:1]
	counters.attemptRows = [][]syntheticReviewRow{rows[:1], rows[1:]}
	counters.allowRestart = true
	return runtime, counters
}

func structuralReviewRow(id string, resolved domain.Observation[bool], fixture *syntheticEvidenceFixture) syntheticReviewRow {
	return syntheticReviewRow{commentID: id, resolved: resolved, outdated: domain.KnownObservation(false), evidence: fixture}
}

func runStructuralCLI(t *testing.T, runtime inspectRuntime, format outputFormat) (stdout, stderr string, code int) {
	return runStructuralCLIArgs(t, runtime, format)
}

func runStructuralCLIArgs(t *testing.T, runtime inspectRuntime, format outputFormat, extra ...string) (stdout, stderr string, code int) {
	t.Helper()
	args := []string{"inspect", "owner/repo#17", "--format", string(format)}
	args = append(args, extra...)
	var out, diagnostic bytes.Buffer
	code = runContextWithRuntime(context.Background(), args, &out, &diagnostic, runtime)
	return out.String(), diagnostic.String(), code
}

func onlyBuiltReport(t *testing.T, counters *syntheticInspectCounters) report.Report {
	t.Helper()
	if counters.build.Load() != 1 || len(counters.built) != 1 {
		t.Fatalf("actual report builder calls/reports = %d/%d, want one", counters.build.Load(), len(counters.built))
	}
	return counters.built[0]
}

func assertStructuralRecord(t *testing.T, value report.Report, want structuralCLIExpectation, commentID string) {
	t.Helper()
	if err := value.Validate(); err != nil {
		t.Fatalf("actual C18 report failed validation: %v", err)
	}
	if value.Coverage.ReportStatus != want.status || value.Coverage.HeadConsistency != report.HeadMatchedOnRecheck ||
		value.Coverage.ThreadStateAtomic || value.Coverage.ObservedRecordCount != 1 ||
		value.Coverage.SelectedRecordCount != 1 || value.Coverage.OmittedRecordCount != 0 || len(value.Records) != 1 {
		t.Fatalf("report level facts differ: coverage=%+v records=%d", value.Coverage, len(value.Records))
	}
	record := value.Records[0]
	if !reflect.DeepEqual(record.Evidence, want.evidence) || record.Coverage.RangeEvidence != want.rangeCoverage ||
		!sameReportReasons(record.Coverage.Reasons, want.reasons) || record.Anchor.Path != report.Some(want.path) ||
		record.Anchor.Start != report.Some(want.start) || record.Anchor.End != report.Some(want.end) ||
		record.Anchor.OriginalCommitSHA != report.Some(want.original.String()) ||
		record.Anchor.CommentCommitSHA != report.Some(want.head.String()) || record.Anchor.Side != report.Some(report.SideRight) ||
		record.Anchor.StartSide != report.Some(report.SideRight) || record.Anchor.Subject != report.Some(report.SubjectLine) ||
		record.ThreadID != report.Some("THREAD_"+commentID) || record.CommentID != report.Some(commentID) ||
		record.CommentNodeID != report.Some("COMMENT_NODE_"+commentID) ||
		record.SourceURL != "https://github.com/owner/repo/pull/17#discussion_r"+commentID ||
		record.PlatformState.Resolved != report.Some(false) || record.PlatformState.Outdated != report.Some(false) ||
		record.PlatformState.AuthorReplyObserved != report.Some(false) || record.SemanticVerification != "unknown" ||
		!record.RequiresHumanReview || record.Provenance.Relation != want.relation ||
		record.Provenance.HeadSHA != want.head.String() || record.Provenance.OldBlob != want.oldBlob ||
		record.Provenance.HeadBlob != want.headBlob {
		t.Fatalf("record facts differ from independent expectation: %#v", record)
	}
	if !strings.HasPrefix(record.RecordID, "rp1-") || len(record.RecordID) < 68 {
		t.Fatalf("stable record ID is malformed: %q", record.RecordID)
	}
	requiredSources := []report.Source{report.SourceRESTPR, report.SourceRESTComments, report.SourceGraphQLThreads}
	if want.classification != report.ClassificationFileUnchanged && want.classification != report.ClassificationUnknown {
		requiredSources = append(requiredSources, report.SourceRESTCompare)
	}
	if want.classification == report.ClassificationRangeOverlap || want.classification == report.ClassificationAdjacentInsert ||
		want.classification == report.ClassificationChangeElsewhere || want.classification == report.ClassificationFileUnchanged ||
		want.classification == report.ClassificationFileRenamed || want.classification == report.ClassificationFileRemoved {
		requiredSources = append(requiredSources, report.SourceRESTGitCommit, report.SourceRESTGitTree, report.SourceRESTGitBlob)
	}
	for _, source := range requiredSources {
		if !hasReportSource(record.Provenance.Sources, source) {
			t.Errorf("record provenance lacks required endpoint source %q: %#v", source, record.Provenance.Sources)
		}
	}
	for _, reason := range want.reasons {
		if !containsReportReason(record.Coverage.Reasons, reason) {
			t.Errorf("record lacks required limitation %q: %#v", reason, record.Coverage.Reasons)
		}
	}
}

func assertHumanStructuralOutput(t *testing.T, output, format string, value report.Report, want structuralCLIExpectation) {
	t.Helper()
	if !strings.HasSuffix(output, "\n") || strings.HasSuffix(output, "\n\n") ||
		!strings.Contains(strings.ToLower(output), "structural observations compare immutable endpoints and do not establish merge safety") ||
		strings.Contains(strings.ToLower(output), "safe to merge") || strings.Contains(strings.ToLower(output), "merge-safe") {
		t.Fatalf("human output lost its disclaimer, newline contract, or implies merge safety: %q", output)
	}
	if len(value.Records) != 1 {
		t.Fatalf("human output assertion requires one record, got %d", len(value.Records))
	}
	record := value.Records[0]
	block := humanStructuralRecordBlock(output, format, 1)
	fields := map[string]string{
		"Stable record ID": record.RecordID, "Thread identity": "THREAD_" + record.CommentID.Value,
		"Comment identity": record.CommentID.Value, "Comment node identity": "COMMENT_NODE_" + record.CommentID.Value,
		"Repository-relative path": want.path,
		"Anchor start line":        fmt.Sprint(want.start), "Anchor end line": fmt.Sprint(want.end),
		"Anchor side": "RIGHT", "Anchor start side": "RIGHT", "Anchor subject": "LINE",
		"Original commit SHA": want.original.String(), "Comment commit SHA": want.head.String(),
		"Structural classification":              humanClassification(want.classification),
		"File change between compared endpoints": humanNullableBool(want.evidence.FileChanged),
		"Direct range overlap observed":          humanNullableBool(want.evidence.DirectOverlap),
		"Nearest changed old-line distance":      humanNullableInt(want.evidence.NearestChangedOldLineDistance),
		"Nearest changed old-line intervals":     humanIntervals(want.evidence.NearestChangedOldLines),
		"Changed old-line intervals":             humanIntervals(want.evidence.ChangedOldRanges),
		"Insertion boundaries":                   humanBoundaries(want.evidence.InsertionBoundaries),
		"Adjacent insertion observed":            humanNullableBool(want.evidence.AdjacentInsertion),
		"Patch verification":                     humanPatchVerification(want.evidence.PatchVerification),
		"Range evidence coverage":                humanCoverage(want.rangeCoverage),
		"Semantic verification":                  "Unknown", "Human review required": "Yes",
		"Provider": string(record.Provenance.Provider), "Algorithm version": string(record.Provenance.AlgorithmVersion),
		"Comparison semantics": string(record.Provenance.ComparisonType), "REST API version": string(record.Provenance.RESTAPIVersion),
		"Commit relation":               humanRelation(record.Provenance.Relation),
		"Comparison file-list coverage": humanCompareCoverage(record.Provenance.CompareFileListCoverage),
		"Original blob identity":        humanNullableString(record.Provenance.OldBlob),
		"Head blob identity":            humanNullableString(record.Provenance.HeadBlob),
		"Provenance head SHA":           record.Provenance.HeadSHA,
		"Evidence observed at":          record.Provenance.ObservedAt,
		"Source endpoint identities":    humanSources(record.Provenance.Sources),
	}
	if format == string(formatMarkdown) {
		if !strings.Contains(output, "- **Canonical source:** [Pull request]("+record.SourceURL+")") {
			t.Errorf("Markdown canonical source is not the validated report URL: %s", output)
		}
	} else {
		assertHumanField(t, block, format, "Canonical source", record.SourceURL)
	}
	assertHumanField(t, output, format, "Report coverage", humanReportStatus(want.status))
	for label, expected := range fields {
		assertHumanField(t, block, format, label, expected)
	}
	for _, reason := range want.showReasons {
		if !strings.Contains(humanFieldValue(t, block, format, "Applicable reasons"), reason) {
			t.Errorf("human record limitations omitted %q: %s", reason, block)
		}
	}
}

func humanStructuralRecordBlock(output, format string, recordNumber int) string {
	startMarker, nextMarker := fmt.Sprintf("Record %d\n", recordNumber), fmt.Sprintf("\nRecord %d\n", recordNumber+1)
	if format == string(formatMarkdown) {
		startMarker, nextMarker = fmt.Sprintf("### Record %d\n", recordNumber), fmt.Sprintf("\n### Record %d\n", recordNumber+1)
	}
	start := strings.Index(output, startMarker)
	if start < 0 {
		return ""
	}
	block := output[start:]
	if end := strings.Index(block[len(startMarker):], nextMarker); end >= 0 {
		block = block[:len(startMarker)+end]
	}
	return block
}

func assertHumanField(t *testing.T, block, format, label, expected string) {
	t.Helper()
	if got := humanFieldValue(t, block, format, label); got != expected {
		t.Errorf("human field %q = %q, want %q; record block:\n%s", label, got, expected, block)
	}
}

func humanFieldValue(t *testing.T, block, format, label string) string {
	t.Helper()
	prefix := label + ": "
	if format == string(formatMarkdown) {
		prefix = "- **" + label + ":** "
	}
	var matches []string
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, prefix) {
			matches = append(matches, strings.TrimPrefix(line, prefix))
		}
	}
	if len(matches) != 1 {
		t.Fatalf("human record block has %d values for %q: %s", len(matches), label, block)
	}
	if format == string(formatMarkdown) {
		value := matches[0]
		first := strings.Index(value, "`")
		last := strings.LastIndex(value, "`")
		if first < 0 || last <= first {
			t.Fatalf("Markdown field %q is not an isolated code literal: %q", label, value)
		}
		value = value[first+1 : last]
		if strings.HasPrefix(value, " ") && strings.HasSuffix(value, " ") {
			value = value[1 : len(value)-1]
		}
		return value
	}
	return matches[0]
}

func humanNullableBool(value report.Nullable[bool]) string {
	if !value.Known {
		return "Unknown"
	}
	if value.Value {
		return "Observed true"
	}
	return "Observed false"
}

func humanNullableInt(value report.Nullable[int64]) string {
	if !value.Known {
		return "Unknown"
	}
	return fmt.Sprint(value.Value)
}

func humanIntervals(value report.Nullable[[]report.LineInterval]) string {
	if !value.Known {
		return "Unknown"
	}
	if len(value.Value) == 0 {
		return "None observed (0 intervals)"
	}
	items := make([]string, len(value.Value))
	for index, interval := range value.Value {
		items[index] = fmt.Sprintf("[%d–%d]", interval[0], interval[1])
	}
	return strings.Join(items, ", ")
}

func humanBoundaries(value report.Nullable[[]int64]) string {
	if !value.Known {
		return "Unknown"
	}
	if len(value.Value) == 0 {
		return "None observed (0 boundaries)"
	}
	items := make([]string, len(value.Value))
	for index, boundary := range value.Value {
		items[index] = fmt.Sprint(boundary)
	}
	return strings.Join(items, ", ")
}

func humanClassification(value report.Classification) string {
	return map[report.Classification]string{
		report.ClassificationRangeOverlap: "Range overlap observed", report.ClassificationAdjacentInsert: "Adjacent insertion observed",
		report.ClassificationChangeElsewhere: "Change elsewhere in file", report.ClassificationFileUnchanged: "File unchanged at compared endpoints",
		report.ClassificationFileRenamed: "File renamed", report.ClassificationFileRemoved: "File removed",
		report.ClassificationUnknown: "Unknown",
	}[value]
}

func humanRelation(value report.Relation) string {
	return map[report.Relation]string{
		report.RelationAncestor: "Ancestor observed", report.RelationIdentical: "Identical endpoints observed",
		report.RelationUnknown: "Unknown",
	}[value]
}

func TestStructuralCLIParentUnknownPreservesVerifiedEvidenceAcrossFormats(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/main.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	var reports []report.Report
	for _, format := range []outputFormat{formatJSON, formatTerminal, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			row := structuralReviewRow("42", domain.KnownObservation(false), fixture)
			row.hasAuthorReply = true
			row.hasUnknownParentReply = true
			counters.rows = []syntheticReviewRow{row}
			stdout, stderr, code := runStructuralCLI(t, runtime, format)
			if code != 3 || stderr != "" || stdout == "" {
				t.Fatalf("parent-unknown result: exit=%d stderr=%q stdout bytes=%d", code, stderr, len(stdout))
			}
			value := onlyBuiltReport(t, counters)
			if value.Coverage.ReportStatus != report.ReportPartial || value.Coverage.RESTComments != report.CoverageComplete ||
				value.Coverage.ThreadEnumeration != report.CoverageComplete ||
				!sameReportReasons(value.Coverage.Reasons, []report.Reason{report.ReasonUnmatchedComment}) ||
				len(value.Records) != 1 {
				t.Fatalf("parent-unknown global scope or status changed: %#v", value.Coverage)
			}
			record := value.Records[0]
			if record.Evidence.Classification != report.ClassificationRangeOverlap ||
				record.Evidence.DirectOverlap != report.Some(true) ||
				record.Evidence.PatchVerification != report.PatchLineReconstructionVerified ||
				record.Coverage.RangeEvidence != report.CoverageComplete ||
				record.Coverage.ReplyEnumeration != report.CoveragePartial ||
				!sameReportReasons(record.Coverage.Reasons, []report.Reason{report.ReasonIncompleteThreads}) ||
				record.PlatformState.AuthorReplyObserved != report.Some(true) ||
				!record.Provenance.OldBlob.Known || !record.Provenance.HeadBlob.Known ||
				!hasReportSource(record.Provenance.Sources, report.SourceRESTCompare) ||
				!hasReportSource(record.Provenance.Sources, report.SourceRESTGitBlob) {
				t.Fatalf("parent uncertainty changed independent record facts: %#v", record)
			}
			if err := value.Validate(); err != nil {
				t.Fatalf("actual CLI report failed validation: %v", err)
			}
			if format == formatJSON {
				decoded, err := report.Decode([]byte(stdout))
				if err != nil || !reflect.DeepEqual(decoded, value) {
					t.Fatalf("strict JSON output differed from the report: err=%v", err)
				}
			}
			reports = append(reports, value)
			assertSyntheticOwnershipReleased(t, counters, true)
		})
	}
	if len(reports) != 3 || !reflect.DeepEqual(reports[0], reports[1]) || !reflect.DeepEqual(reports[0], reports[2]) {
		t.Fatalf("JSON, terminal and Markdown changed validated report facts: %#v", reports)
	}
}

func TestStructuralCLIUnavailableReplyIdentityPreservesVerifiedEvidence(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/reply-identity.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)

	for _, test := range []struct {
		name  string
		state domain.Observation[string]
	}{
		{name: "missing", state: domain.MissingObservation[string]()},
		{name: "null", state: domain.NullObservation[string]()},
		{name: "invalid", state: domain.KnownObservation("\x00")},
		{name: "limited", state: domain.LimitedObservation[string]()},
		{name: "error affected", state: domain.ErrorAffectedObservation[string]()},
		{name: "unsupported", state: domain.UnsupportedObservation[string]()},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			row := structuralReviewRow("42", domain.KnownObservation(false), fixture)
			row.hasAuthorReply = true
			row.useReplyNodeID = true
			row.replyNodeID = test.state
			counters.rows = []syntheticReviewRow{row}
			stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
			if code != 3 || stderr != "" || stdout == "" {
				t.Fatalf("unavailable reply identity: exit=%d stderr=%q stdout bytes=%d", code, stderr, len(stdout))
			}
			if len(counters.reconciled) != 1 {
				t.Fatalf("Inspector/ConsistencyCoordinator produced %d records, want 1", len(counters.reconciled))
			}
			review := counters.reconciled[0]
			if review.Identity.Kind != app.RecordMatched || !review.Coverage.RootIdentityKnown ||
				!review.Coverage.HeadConsistent || !review.Anchor.IdentityTrusted ||
				!review.Anchor.ProvenanceConsistent || !review.Anchor.StructuralEligible ||
				!containsAppIssue(review.Limitations, app.IssueReplyIdentityEvidenceUnknown) ||
				containsAppIssue(review.Limitations, app.IssueIdentityEvidenceUnknown) {
				t.Fatalf("reply identity origin escaped the trusted-root case: %#v", review)
			}
			value := onlyBuiltReport(t, counters)
			if value.Coverage.ReportStatus != report.ReportPartial || len(value.Records) != 1 ||
				!containsReportReason(value.Coverage.Reasons, report.ReasonIdentityConflict) ||
				!containsReportReason(value.Coverage.Reasons, report.ReasonUnmatchedComment) {
				t.Fatalf("identity uncertainty lost global limitations or partial status: %#v", value.Coverage)
			}
			record := value.Records[0]
			if record.Evidence.Classification != report.ClassificationRangeOverlap ||
				record.Evidence.DirectOverlap != report.Some(true) ||
				record.Evidence.PatchVerification != report.PatchLineReconstructionVerified ||
				record.Coverage.RangeEvidence != report.CoverageComplete ||
				record.PlatformState.AuthorReplyObserved.Known ||
				containsReportReason(record.Coverage.Reasons, report.ReasonIdentityConflict) ||
				!record.Provenance.OldBlob.Known || !record.Provenance.HeadBlob.Known ||
				!hasReportSource(record.Provenance.Sources, report.SourceRESTCompare) ||
				!hasReportSource(record.Provenance.Sources, report.SourceRESTGitBlob) {
				t.Fatalf("unavailable reply identity damaged or overclaimed independent evidence: %#v", record)
			}
			decoded, err := report.Decode([]byte(stdout))
			if err != nil || !reflect.DeepEqual(decoded, value) {
				t.Fatalf("CLI JSON failed strict decode: err=%v", err)
			}
			assertSyntheticOwnershipReleased(t, counters, true)
		})
	}
}

func TestStructuralCLIUnavailableReplyOriginDoesNotDeferIdentityUncertainty(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/reply-origin.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	runtime, counters := syntheticInspectRuntime(t)
	row := structuralReviewRow("42", domain.KnownObservation(false), fixture)
	row.hasAuthorReply = true
	row.useReplyNodeID = true
	row.replyNodeID = domain.MissingObservation[string]()
	row.useReplyParent = true
	row.replyParent = domain.ErrorAffectedObservation[string]()
	counters.rows = []syntheticReviewRow{row}
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	want := "inspection report could not be prepared\n" +
		"diagnostic stage=report_validation invariant=record_definitive_reason_incompatible record=1 class=range_overlap_observed reason=identity_conflict\n"
	if code != 1 || stdout != "" || stderr != want {
		t.Fatalf("unverified reply origin was deferred: exit=%d stdout=%q stderr=%q want=%q", code, stdout, stderr, want)
	}
	if len(counters.reconciled) != 1 ||
		!containsAppIssue(counters.reconciled[0].Limitations, app.IssueIdentityEvidenceUnknown) ||
		containsAppIssue(counters.reconciled[0].Limitations, app.IssueReplyIdentityEvidenceUnknown) {
		t.Fatalf("identity uncertainty was not kept structural: %#v", counters.reconciled)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestStructuralCLIReplyAndRootObservationConflictsKeepTheirOrigins(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/f02-conflicts.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	owner, _ := ports.NewAuthorLogin("owner")
	reviewer, _ := ports.NewAuthorLogin("reviewer")
	rootNode := "COMMENT_NODE_42"
	threadID := "THREAD_42"
	identityConflictTime := time.Date(2026, 12, 3, 10, 4, 0, 0, time.UTC)

	tests := []struct {
		name           string
		row            syntheticReviewRow
		wantIssue      app.IssueCode
		wantStructural bool
		wantGlobal     bool
	}{
		{name: "root author conflict", row: syntheticReviewRow{graphRootAuthor: "different-bot"},
			wantIssue: app.IssueObservationConflict, wantStructural: true, wantGlobal: true},
		{name: "reply author conflict", row: syntheticReviewRow{hasAuthorReply: true,
			extraGraphComments: []ports.ReviewThreadCommentObservation{{ThreadID: domain.KnownObservation(threadID),
				NodeID: domain.KnownObservation("REPLY_NODE_42"), DatabaseID: domain.KnownObservation("942"),
				Author: domain.KnownObservation(reviewer), CreatedAt: domain.KnownObservation(identityConflictTime),
				ReplyToNodeID: domain.KnownObservation(rootNode)}}},
			wantIssue: app.IssueObservationConflict, wantStructural: true, wantGlobal: true},
		{name: "reply chronology conflict", row: syntheticReviewRow{hasAuthorReply: true,
			extraGraphComments: []ports.ReviewThreadCommentObservation{{ThreadID: domain.KnownObservation(threadID),
				NodeID: domain.KnownObservation("REPLY_NODE_42"), DatabaseID: domain.KnownObservation("942"),
				Author: domain.KnownObservation(owner), CreatedAt: domain.KnownObservation(identityConflictTime),
				ReplyToNodeID: domain.KnownObservation(rootNode)}}},
			wantIssue: app.IssueObservationConflict, wantStructural: true, wantGlobal: true},
		{name: "reply numeric identity conflict", row: syntheticReviewRow{hasAuthorReply: true,
			extraGraphComments: []ports.ReviewThreadCommentObservation{{ThreadID: domain.KnownObservation(threadID),
				NodeID: domain.KnownObservation("REPLY_NODE_42"), DatabaseID: domain.KnownObservation("842"),
				Author: domain.KnownObservation(owner), CreatedAt: domain.KnownObservation(identityConflictTime),
				ReplyToNodeID: domain.KnownObservation(rootNode)}}},
			wantIssue: app.IssueReplyIdentityConflict, wantStructural: true, wantGlobal: true},
		{name: "reply parent conflict", row: syntheticReviewRow{hasAuthorReply: true,
			extraGraphComments: []ports.ReviewThreadCommentObservation{{ThreadID: domain.KnownObservation(threadID),
				NodeID: domain.KnownObservation("REPLY_NODE_42"), DatabaseID: domain.KnownObservation("942"),
				Author: domain.KnownObservation(owner), CreatedAt: domain.KnownObservation(identityConflictTime),
				ReplyToNodeID: domain.KnownObservation("COMMENT_NODE_OTHER")}}},
			wantIssue: app.IssueReplyParentConflict, wantStructural: true, wantGlobal: true},
		{name: "root identity conflict", row: syntheticReviewRow{rootIdentityConflict: true},
			wantIssue: app.IssueIdentityConflict},
		{name: "root identity unavailable", row: syntheticReviewRow{useRootNodeID: true,
			rootNodeID: domain.MissingObservation[string]()}, wantIssue: app.IssueIdentityEvidenceUnknown},
		{name: "anchor conflict", row: syntheticReviewRow{useGraphAnchorLine: true, graphAnchorLine: 3},
			wantIssue: app.IssueAnchorConflict},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			row := structuralReviewRow("42", domain.KnownObservation(false), fixture)
			row.hasAuthorReply = test.row.hasAuthorReply
			row.graphRootAuthor = test.row.graphRootAuthor
			row.rootIdentityConflict = test.row.rootIdentityConflict
			row.useRootNodeID = test.row.useRootNodeID
			row.rootNodeID = test.row.rootNodeID
			row.useGraphAnchorLine = test.row.useGraphAnchorLine
			row.graphAnchorLine = test.row.graphAnchorLine
			row.extraGraphComments = test.row.extraGraphComments
			counters.rows = []syntheticReviewRow{row}
			stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
			if code != 3 || stderr != "" || stdout == "" {
				t.Fatalf("synthetic conflict: exit=%d stderr=%q stdout bytes=%d", code, stderr, len(stdout))
			}
			var issueFound bool
			for _, review := range counters.reconciled {
				issueFound = issueFound || containsAppIssue(review.Limitations, test.wantIssue)
			}
			if !issueFound {
				var limitations [][]app.IssueCode
				for _, review := range counters.reconciled {
					limitations = append(limitations, review.Limitations)
				}
				t.Fatalf("expected source-specific issue %d, reconciled limitations=%v", test.wantIssue, limitations)
			}
			value := onlyBuiltReport(t, counters)
			if value.Coverage.ReportStatus != report.ReportPartial ||
				test.wantGlobal && !containsReportReason(value.Coverage.Reasons, report.ReasonIdentityConflict) {
				t.Fatalf("conflict lost its global limitation or partial status: %#v", value.Coverage)
			}
			if test.wantStructural {
				var record *report.Record
				for index := range value.Records {
					if value.Records[index].Evidence.Classification == report.ClassificationRangeOverlap {
						record = &value.Records[index]
						break
					}
				}
				if record == nil {
					t.Fatalf("trusted structural evidence was not preserved: %#v", value.Records)
				}
				if record.Evidence.PatchVerification != report.PatchLineReconstructionVerified ||
					containsReportReason(record.Coverage.Reasons, report.ReasonIdentityConflict) {
					t.Fatalf("scoped reply/root observation conflict damaged trusted evidence: %#v", record)
				}
			} else {
				var localReasonFound bool
				for _, record := range value.Records {
					if record.Evidence.Classification == report.ClassificationUnknown &&
						containsReportReason(record.Coverage.Reasons, report.ReasonIdentityConflict) {
						localReasonFound = true
					}
				}
				if !localReasonFound {
					t.Fatalf("structural identity or anchor conflict was deferred: %#v", value.Records)
				}
			}
			if test.name == "root identity unavailable" {
				for _, review := range counters.reconciled {
					if containsAppIssue(review.Limitations, app.IssueIdentityEvidenceUnknown) && review.Coverage.RootIdentityKnown {
						t.Fatal("root identity uncertainty was promoted to trusted")
					}
				}
			}
			if test.name == "anchor conflict" {
				for _, review := range counters.reconciled {
					if review.Anchor.StructuralEligible {
						t.Fatal("conflicted anchor was promoted to structurally eligible")
					}
				}
			}
			if err := value.Validate(); err != nil {
				t.Fatalf("synthetic conflict report failed validation: %v", err)
			}
			if _, err := report.Decode([]byte(stdout)); err != nil {
				t.Fatalf("synthetic conflict JSON failed strict decoding: %v", err)
			}
			assertSyntheticOwnershipReleased(t, counters, true)
		})
	}
}

func TestStructuralCLIMixedReplyAndStructuralReasonOrigins(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/f02-mixed.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	runtime, counters := syntheticInspectRuntime(t)
	unknownReply := structuralReviewRow("42", domain.KnownObservation(false), fixture)
	unknownReply.hasAuthorReply = true
	unknownReply.useReplyNodeID = true
	unknownReply.replyNodeID = domain.MissingObservation[string]()
	anchorConflict := structuralReviewRow("43", domain.KnownObservation(false), fixture)
	anchorConflict.useGraphAnchorLine = true
	anchorConflict.graphAnchorLine = 3
	counters.rows = []syntheticReviewRow{unknownReply, anchorConflict}
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	if code != 3 || stderr != "" || stdout == "" {
		t.Fatalf("mixed-origin report: exit=%d stderr=%q stdout bytes=%d", code, stderr, len(stdout))
	}
	value := onlyBuiltReport(t, counters)
	if value.Coverage.ReportStatus != report.ReportPartial ||
		!containsReportReason(value.Coverage.Reasons, report.ReasonIdentityConflict) ||
		!containsReportReason(value.Coverage.Reasons, report.ReasonUnmatchedComment) || len(value.Records) != 2 {
		t.Fatalf("mixed-origin report lost global reasons: %#v", value.Coverage)
	}
	byCommentID := make(map[string]report.Record, len(value.Records))
	for _, record := range value.Records {
		byCommentID[record.CommentID.Value] = record
	}
	if preserved := byCommentID["42"]; preserved.Evidence.Classification != report.ClassificationRangeOverlap ||
		containsReportReason(preserved.Coverage.Reasons, report.ReasonIdentityConflict) ||
		!hasReportSource(preserved.Provenance.Sources, report.SourceRESTGitBlob) {
		t.Fatalf("reply-specific reason was not deferred for independently verified evidence: %#v", preserved)
	}
	if structural := byCommentID["43"]; structural.Evidence.Classification != report.ClassificationUnknown ||
		!containsReportReason(structural.Coverage.Reasons, report.ReasonIdentityConflict) {
		t.Fatalf("anchor conflict did not remain record-local: %#v", structural)
	}
	if err := value.Validate(); err != nil {
		t.Fatalf("mixed-origin report failed validation: %v", err)
	}
	if _, err := report.Decode([]byte(stdout)); err != nil {
		t.Fatalf("mixed-origin JSON failed strict decoding: %v", err)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestStructuralCLICyclicReplyBoundaryRemainsNondefinitive(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/f02-cycle.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	owner, _ := ports.NewAuthorLogin("owner")
	cycleTime := time.Date(2026, 12, 3, 10, 4, 0, 0, time.UTC)
	runtime, counters := syntheticInspectRuntime(t)
	row := structuralReviewRow("42", domain.KnownObservation(false), fixture)
	row.extraGraphComments = []ports.ReviewThreadCommentObservation{
		{ThreadID: domain.KnownObservation("THREAD_42"), NodeID: domain.KnownObservation("REPLY_A"),
			DatabaseID: domain.KnownObservation("942"), Author: domain.KnownObservation(owner),
			CreatedAt: domain.KnownObservation(cycleTime), ReplyToNodeID: domain.KnownObservation("REPLY_B")},
		{ThreadID: domain.KnownObservation("THREAD_42"), NodeID: domain.KnownObservation("REPLY_B"),
			DatabaseID: domain.KnownObservation("943"), Author: domain.KnownObservation(owner),
			CreatedAt: domain.KnownObservation(cycleTime.Add(time.Second)), ReplyToNodeID: domain.KnownObservation("REPLY_A")},
	}
	counters.rows = []syntheticReviewRow{row}
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	want := "inspection report could not be prepared\n" +
		"diagnostic stage=report_validation invariant=record_definitive_reason_incompatible record=1 class=range_overlap_observed reason=identity_conflict\n"
	if code != 1 || stdout != "" || stderr != want {
		t.Fatalf("reply cycle crossed the structural boundary: exit=%d stdout=%q stderr=%q want=%q", code, stdout, stderr, want)
	}
	if len(counters.reconciled) != 1 || !containsAppIssue(counters.reconciled[0].Limitations, app.IssueParentCycle) {
		t.Fatalf("synthetic cycle did not reach reconciliation: %#v", counters.reconciled)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestF02SyntheticJSONReports(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/f02-report.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	unknownReply := structuralReviewRow("42", domain.KnownObservation(false), fixture)
	unknownReply.hasAuthorReply = true
	unknownReply.useReplyNodeID = true
	unknownReply.replyNodeID = domain.MissingObservation[string]()
	anchorConflict := structuralReviewRow("43", domain.KnownObservation(false), fixture)
	anchorConflict.useGraphAnchorLine = true
	anchorConflict.graphAnchorLine = 3
	resolvedReply := structuralReviewRow("44", domain.KnownObservation(true), fixture)
	resolvedReply.hasAuthorReply = true
	resolvedReply.hasUnknownParentReply = true
	selected := structuralReviewRow("45", domain.KnownObservation(false), fixture)

	cases := []struct {
		name string
		rows []syntheticReviewRow
		args []string
	}{
		{name: "reply-identity-unavailable.json", rows: []syntheticReviewRow{unknownReply}},
		{name: "mixed-reason-origins.json", rows: []syntheticReviewRow{unknownReply, anchorConflict}},
		{name: "unresolved-filter-global-limitation.json", rows: []syntheticReviewRow{resolvedReply, selected},
			args: []string{"--unresolved"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.rows = test.rows
			stdout, stderr, code := runStructuralCLIArgs(t, runtime, formatJSON, test.args...)
			if code != 3 || stderr != "" || stdout == "" {
				t.Fatalf("synthetic JSON report: exit=%d stderr=%q stdout bytes=%d", code, stderr, len(stdout))
			}
			value := onlyBuiltReport(t, counters)
			if value.Coverage.ReportStatus != report.ReportPartial || value.Validate() != nil {
				t.Fatalf("synthetic F02 report was not partial and valid: coverage=%#v err=%v", value.Coverage, value.Validate())
			}
			decoded, err := report.Decode([]byte(stdout))
			if err != nil || !reflect.DeepEqual(decoded, value) {
				t.Fatalf("synthetic CLI output failed strict round trip: err=%v", err)
			}
			path := filepath.Join("testdata", "f02", test.name)
			if os.Getenv("UPDATE_F02_REPORTS") == "1" {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(stdout), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("read synthetic report fixture %s: %v; regenerate with UPDATE_F02_REPORTS=1", path, err)
				}
				if string(want) != stdout {
					t.Fatalf("synthetic report %s changed; regenerate only after reviewing the diff", path)
				}
			}
			assertSyntheticOwnershipReleased(t, counters, true)
		})
	}
}

func TestStructuralCLILargeRESTIdentityWithErrorAffectedGraphQLID(t *testing.T) {
	largeID := "900719925474099312345678901234567890123456789"
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/main.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	runtime, counters := syntheticInspectRuntime(t)
	row := structuralReviewRow(largeID, domain.KnownObservation(false), fixture)
	row.graphDBIDErrorAffected = true
	counters.rows = []syntheticReviewRow{row}
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	if code != 0 || stderr != "" {
		t.Fatalf("large-identity result: exit=%d stderr=%q stdout bytes=%d", code, stderr, len(stdout))
	}
	value := onlyBuiltReport(t, counters)
	if len(value.Records) != 1 || value.Records[0].CommentID != report.Some(largeID) ||
		!value.Records[0].CommentNodeID.Known || value.Records[0].CommentNodeID.Value != "COMMENT_NODE_"+largeID ||
		value.Records[0].Evidence.Classification != report.ClassificationRangeOverlap {
		t.Fatalf("stable node identity failed to preserve the large REST identity: %#v", value.Records)
	}
	decoded, err := report.Decode([]byte(stdout))
	if err != nil || !reflect.DeepEqual(decoded, value) {
		t.Fatalf("large-identity JSON failed strict validation: err=%v", err)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func TestStructuralCLIReplyParentBoundariesRemainNarrow(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/main.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)

	t.Run("missing parent stays partial", func(t *testing.T) {
		runtime, counters := syntheticInspectRuntime(t)
		row := structuralReviewRow("42", domain.KnownObservation(false), fixture)
		row.hasMissingParentReply = true
		counters.rows = []syntheticReviewRow{row}
		stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
		if code != 3 || stderr != "" {
			t.Fatalf("missing-parent result: exit=%d stderr=%q stdout bytes=%d", code, stderr, len(stdout))
		}
		value := onlyBuiltReport(t, counters)
		record := value.Records[0]
		if record.Evidence.Classification != report.ClassificationRangeOverlap ||
			record.Evidence.PatchVerification != report.PatchLineReconstructionVerified ||
			record.Coverage.ReplyEnumeration != report.CoveragePartial ||
			!sameReportReasons(record.Coverage.Reasons, []report.Reason{report.ReasonIncompleteThreads}) ||
			!containsReportReason(value.Coverage.Reasons, report.ReasonUnmatchedComment) {
			t.Fatalf("missing parent changed independent evidence or reason scope: global=%#v record=%#v", value.Coverage, record)
		}
		assertSyntheticOwnershipReleased(t, counters, true)
	})

	t.Run("unknown author stays nullable", func(t *testing.T) {
		runtime, counters := syntheticInspectRuntime(t)
		row := structuralReviewRow("42", domain.KnownObservation(false), fixture)
		row.hasUnknownAuthorReply = true
		counters.rows = []syntheticReviewRow{row}
		stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
		if code != 3 || stderr != "" {
			t.Fatalf("unknown-author result: exit=%d stderr=%q stdout bytes=%d", code, stderr, len(stdout))
		}
		value := onlyBuiltReport(t, counters)
		record := value.Records[0]
		if record.PlatformState.AuthorReplyObserved.Known ||
			record.Evidence.Classification != report.ClassificationRangeOverlap ||
			record.Evidence.PatchVerification != report.PatchLineReconstructionVerified {
			t.Fatalf("unknown reply author was promoted or structural evidence lost: %#v", record)
		}
		if _, err := report.Decode([]byte(stdout)); err != nil {
			t.Fatalf("unknown-author output failed strict validation: %v", err)
		}
		assertSyntheticOwnershipReleased(t, counters, true)
	})

	t.Run("cross-thread reason with same public value remains record-local", func(t *testing.T) {
		runtime, counters := syntheticInspectRuntime(t)
		first := structuralReviewRow("42", domain.KnownObservation(false), fixture)
		first.hasUnknownParentReply = true
		first.replyParentNodeID = "COMMENT_NODE_43"
		second := structuralReviewRow("43", domain.KnownObservation(false), fixture)
		counters.rows = []syntheticReviewRow{first, second}
		stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
		want := "inspection report could not be prepared\n" +
			"diagnostic stage=report_validation invariant=record_definitive_reason_incompatible record=1 class=range_overlap_observed reason=unmatched_comment\n"
		if code != 1 || stdout != "" || stderr != want {
			t.Fatalf("cross-thread reason was erased or leaked details: exit=%d stdout=%q stderr=%q want=%q",
				code, stdout, stderr, want)
		}
		if strings.Contains(stderr, "COMMENT_NODE_") || strings.Contains(stderr, "src/main.go") ||
			strings.Contains(stderr, "42") || strings.Contains(stderr, "43") {
			t.Fatalf("diagnostic exposed an identity or path: %q", stderr)
		}
		assertSyntheticOwnershipReleased(t, counters, true)
	})
}

func TestStructuralCLIUnresolvedFilterPreservesGlobalUnmaterializedLimitations(t *testing.T) {
	original := syntheticSHA(t, strings.Repeat("a", 40))
	head := syntheticSHAFromConstant(syntheticInitialHead)
	fixture := newSyntheticModifiedEvidence(t, original, head, "src/main.go", 2, 2,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"),
		"@@ -2 +2 @@\n-old\n+new\n", 1, 1)
	runtime, counters := syntheticInspectRuntime(t)
	affected := structuralReviewRow("42", domain.KnownObservation(true), fixture)
	affected.hasUnknownParentReply = true
	selected := structuralReviewRow("43", domain.KnownObservation(false), fixture)
	counters.rows = []syntheticReviewRow{affected, selected}
	stdout, stderr, code := runStructuralCLIArgs(t, runtime, formatJSON, "--unresolved")
	if code != 3 || stderr != "" {
		t.Fatalf("filtered parent-unknown result: exit=%d stderr=%q stdout bytes=%d", code, stderr, len(stdout))
	}
	value := onlyBuiltReport(t, counters)
	if value.Coverage.ObservedRecordCount != 2 || value.Coverage.SelectedRecordCount != 1 ||
		value.Coverage.OmittedRecordCount != 1 || !value.Coverage.UnresolvedFilter || len(value.Records) != 1 ||
		value.Records[0].CommentID != report.Some("43") ||
		!containsReportReason(value.Coverage.Reasons, report.ReasonUnmatchedComment) ||
		containsReportReason(value.Coverage.Reasons, report.ReasonIncompleteThreads) ||
		containsReportReason(value.Records[0].Coverage.Reasons, report.ReasonUnmatchedComment) {
		t.Fatalf("filter erased global unmaterialized limitation or selected omitted identity: coverage=%#v records=%#v",
			value.Coverage, value.Records)
	}
	decoded, err := report.Decode([]byte(stdout))
	if err != nil || !reflect.DeepEqual(decoded, value) {
		t.Fatalf("filtered report failed strict decode: err=%v", err)
	}
	assertSyntheticOwnershipReleased(t, counters, true)
}

func humanCompareCoverage(value report.CompareFileListCoverage) string {
	return map[report.CompareFileListCoverage]string{
		report.CompareNotTruncatedObserved: "Not truncated observed", report.ComparePotentiallyTruncated: "Potentially truncated",
		report.CompareNotApplicable: "Not applicable", report.CompareUnknown: "Unknown",
	}[value]
}

func humanNullableString(value report.Nullable[string]) string {
	if !value.Known {
		return "Unknown"
	}
	return value.Value
}

func humanSources(values []report.Source) string {
	labels := make([]string, len(values))
	for index, value := range values {
		labels[index] = map[report.Source]string{
			report.SourceRESTPR: "REST pull request", report.SourceRESTComments: "REST review comments",
			report.SourceGraphQLThreads: "GraphQL review threads", report.SourceRESTCompare: "REST comparison",
			report.SourceRESTContents: "REST contents", report.SourceRESTGitTree: "REST Git tree",
			report.SourceRESTGitBlob: "REST Git blob", report.SourceRESTGitCommit: "REST Git commit",
		}[value]
	}
	return strings.Join(labels, ", ")
}

func humanPatchVerification(value report.PatchVerification) string {
	return map[report.PatchVerification]string{
		report.PatchLineReconstructionVerified: "Line reconstruction verified", report.PatchIdenticalBytesVerified: "Identical endpoint bytes verified",
		report.PatchNotApplicable: "Not applicable", report.PatchUnavailable: "Unavailable", report.PatchFailed: "Failed",
	}[value]
}

func humanCoverage(value report.CoverageState) string {
	return map[report.CoverageState]string{report.CoverageComplete: "Complete", report.CoveragePartial: "Partial", report.CoverageUnknown: "Unknown"}[value]
}

func humanReportStatus(value report.ReportStatus) string {
	return map[report.ReportStatus]string{report.ReportComplete: "Complete", report.ReportPartial: "Partial"}[value]
}

func expectedCompareCalls(fixture *syntheticEvidenceFixture) int {
	if fixture.original == fixture.head {
		return 0
	}
	return 1
}

func statusExitCode(status report.ReportStatus) int {
	if status == report.ReportComplete {
		return 0
	}
	return 3
}

func hasReportSource(values []report.Source, target report.Source) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func containsReportReason(values []report.Reason, target report.Reason) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func containsDomainReason(values []domain.Reason, target domain.Reason) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func sameReportReasons(left, right []report.Reason) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func assertSyntheticOwnershipReleased(t *testing.T, counters *syntheticInspectCounters, wantAdmission bool) {
	t.Helper()
	used, reservations, releases, peak := counters.retained.snapshot()
	if counters.budgetReleased.Load() != 1 || counters.finalized == nil || counters.finalized.Reportable() ||
		counters.finalized.Finalization() != app.FinalizationUnknown ||
		counters.provider.viewCreations.Load() != counters.provider.viewReleases.Load() ||
		used != 0 || reservations != releases || wantAdmission && (reservations == 0 || peak == 0) ||
		counters.accounting.Total != int(counters.provider.budget.requests.Load()) {
		t.Fatalf("synthetic owners were not released in order: budget=%d final=%v created/released=%d/%d memory=%d reservations=%d/%d peak=%d request total=%d actual=%d",
			counters.budgetReleased.Load(), counters.finalized.Finalization(), counters.provider.viewCreations.Load(),
			counters.provider.viewReleases.Load(), used, reservations, releases, peak,
			counters.accounting.Total, counters.provider.budget.requests.Load())
	}
	if counters.provider.budget.comments.Admitted() != counters.provider.expectedCommentAdmissions.Load() ||
		counters.provider.budget.threads.Admitted() != counters.provider.expectedThreadAdmissions.Load() {
		t.Fatalf("synthetic quotas differ from provider admissions: comment=%d/%d thread=%d/%d",
			counters.provider.budget.comments.Admitted(), counters.provider.expectedCommentAdmissions.Load(),
			counters.provider.budget.threads.Admitted(), counters.provider.expectedThreadAdmissions.Load())
	}
}

func TestSyntheticProviderUnmatchedStructuralRequestsReturnTypedFailures(t *testing.T) {
	target, err := domain.NewTarget("owner", "repo", 17)
	if err != nil {
		t.Fatal(err)
	}
	counters := &syntheticInspectCounters{retained: newSyntheticRetainedLedger(32 << 20)}
	budget := &syntheticInvocationBudget{deadline: time.Now().Add(time.Minute), comments: ports.NewReviewCommentAdmission(),
		threads: ports.NewReviewThreadAdmission(), counters: counters, retained: counters.retained}
	provider, err := newSyntheticProvider(t, target, budget)
	if err != nil {
		t.Fatal(err)
	}
	wrong := syntheticSHA(t, strings.Repeat("b", 40))
	if view, err := provider.Compare(context.Background(), provider.repository, wrong, provider.identity.HeadSHA()); view != nil || !isComparisonFailure(err, ports.ComparisonFailureInvalidResponse) {
		t.Fatalf("unmatched comparison returned view/error = %T/%v", view, err)
	}
	if view, err := provider.ReadFile(context.Background(), provider.repository, wrong, syntheticPath(t, "src/missing.go")); view != nil || !isBlobFailure(err, ports.BlobFailureInvalidMetadata) {
		t.Fatalf("unmatched file request returned view/error = %T/%v", view, err)
	}
}

func isComparisonFailure(err error, want ports.ComparisonFailureKind) bool {
	kind, ok := ports.ComparisonErrorOf(err)
	return ok && kind.Kind() == want
}

func isBlobFailure(err error, want ports.BlobFailureKind) bool {
	kind, ok := ports.BlobErrorOf(err)
	return ok && kind.Kind() == want
}

func containsAppIssue(issues []app.IssueCode, want app.IssueCode) bool {
	for _, issue := range issues {
		if issue == want {
			return true
		}
	}
	return false
}

func TestStructuralCLIFatalProviderPathsKeepStdoutEmptyAndRelease(t *testing.T) {
	runtime, counters := syntheticInspectRuntime(t)
	counters.failInitialAcquisition = true
	stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
	if code != 1 || stdout != "" || stderr == "" || counters.build.Load() != 0 {
		t.Fatalf("fatal initial provider result: exit=%d stdout=%q stderr=%q build=%d", code, stdout, stderr, counters.build.Load())
	}
	assertSyntheticOwnershipReleased(t, counters, false)
}
