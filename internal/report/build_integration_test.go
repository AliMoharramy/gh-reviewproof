package report

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestBuildUsesFinalizedCoordinatorForCompleteEmptyReport(t *testing.T) {
	finalized := buildTestFinalizedResult(t, nil)
	defer finalized.Release()

	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Coverage.ReportStatus != ReportComplete || got.Records == nil || len(got.Records) != 0 {
		t.Fatalf("empty report status=%q records=%#v", got.Coverage.ReportStatus, got.Records)
	}
	if got.Repository != "owner/repo" || got.PullRequest != 17 || got.SourceURL != "https://github.com/owner/repo/pull/17" {
		t.Fatalf("canonical report identity = %q #%d %q", got.Repository, got.PullRequest, got.SourceURL)
	}
	if got.Coverage.ObservedThreadCount != 0 || got.Coverage.ObservedRootCount != 0 ||
		got.Coverage.ObservedRecordCount != 0 || got.Coverage.SelectedRecordCount != 0 || got.Coverage.OmittedRecordCount != 0 {
		t.Fatalf("empty report counts = %#v", got.Coverage)
	}
	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, got) {
		t.Fatalf("strict round trip changed report:\nwant %#v\n got %#v", got, decoded)
	}
	finalized.Release()
	if _, err := Marshal(got); err != nil {
		t.Fatalf("detached report did not survive finalized result release: %v", err)
	}
}

func TestBuildFiltersResolvedOnlyAfterFinalizedAnalysis(t *testing.T) {
	rows := []buildTestRow{
		{commentID: "2", resolved: domain.KnownObservation(true), line: 7},
		{commentID: "10", resolved: domain.KnownObservation(false), line: 7},
		{commentID: "100", resolved: domain.NullObservation[bool](), line: 7},
		{commentID: "900719925474099312345678901234567890123456789", resolved: domain.KnownObservation(false), line: 7},
	}
	finalized := buildTestFinalizedResult(t, rows)
	defer finalized.Release()

	unfiltered, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := commentIDs(unfiltered.Records); !reflect.DeepEqual(got, []string{"10", "100", "2", "900719925474099312345678901234567890123456789"}) {
		t.Fatalf("unfiltered lexicographic comment ordering = %v", got)
	}

	filtered, err := Build(finalized, "0.1.0-test", true)
	if err != nil {
		t.Fatal(err)
	}
	coverage := filtered.Coverage
	if coverage.ObservedRecordCount != 4 || coverage.SelectedRecordCount != 3 || coverage.OmittedRecordCount != 1 ||
		!coverage.UnresolvedFilter || len(filtered.Records) != 3 {
		t.Fatalf("filtered count contract = %#v, records=%d", coverage, len(filtered.Records))
	}
	if got := commentIDs(filtered.Records); !reflect.DeepEqual(got, []string{"10", "100", "900719925474099312345678901234567890123456789"}) {
		t.Fatalf("filtered comment IDs = %v", got)
	}
	if filtered.Records[0].PlatformState.Resolved != Some(false) || filtered.Records[1].PlatformState.Resolved.Known {
		t.Fatalf("false/null resolved distinction lost: %#v %#v", filtered.Records[0].PlatformState, filtered.Records[1].PlatformState)
	}
	if filtered.Records[0].SourceURL != "https://github.com/owner/repo/pull/17#discussion_r10" ||
		filtered.Records[1].SourceURL != "https://github.com/owner/repo/pull/17#discussion_r100" {
		t.Fatalf("canonical comment links = %q, %q", filtered.Records[0].SourceURL, filtered.Records[1].SourceURL)
	}
	if filtered.Records[2].CommentID.Value != "900719925474099312345678901234567890123456789" ||
		!strings.HasSuffix(filtered.Records[2].SourceURL, "#discussion_r900719925474099312345678901234567890123456789") {
		t.Fatalf("large exact comment identity changed: %#v", filtered.Records[2])
	}
	if filtered.Records[0].RecordID == filtered.Records[1].RecordID {
		t.Fatalf("record IDs collide: %q", filtered.Records[0].RecordID)
	}
	unfilteredIDs := make(map[string]string, len(unfiltered.Records))
	for _, record := range unfiltered.Records {
		unfilteredIDs[record.CommentID.Value] = record.RecordID
	}
	for _, record := range filtered.Records {
		if want := unfilteredIDs[record.CommentID.Value]; record.RecordID != want {
			t.Fatalf("filter changed retained record ID for comment %q: got %q want %q",
				record.CommentID.Value, record.RecordID, want)
		}
	}
}

func TestBuildUnresolvedFilterRetainsAllUnresolvedAndUnknownRows(t *testing.T) {
	cases := []struct {
		name     string
		resolved domain.Observation[bool]
		want     Nullable[bool]
	}{
		{name: "all unresolved", resolved: domain.KnownObservation(false), want: Some(false)},
		{name: "all unknown", resolved: domain.NullObservation[bool]()},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			finalized := buildTestFinalizedResult(t, []buildTestRow{
				{commentID: "11", resolved: test.resolved, line: 7},
				{commentID: "12", resolved: test.resolved, line: 8},
			})
			defer finalized.Release()
			got, err := Build(finalized, "0.1.0-test", true)
			if err != nil {
				t.Fatal(err)
			}
			if got.Coverage.ObservedRecordCount != 2 || got.Coverage.SelectedRecordCount != 2 ||
				got.Coverage.OmittedRecordCount != 0 || len(got.Records) != 2 {
				t.Fatalf("unresolved filter counts = %#v, records=%#v", got.Coverage, got.Records)
			}
			for _, record := range got.Records {
				if record.PlatformState.Resolved != test.want {
					t.Fatalf("filter changed %s resolution to %#v", test.name, record.PlatformState.Resolved)
				}
			}
		})
	}
}

func TestBuildMapsChangedAndUnverifiedHeadConsistency(t *testing.T) {
	otherHead, err := domain.ParseSHA("abcdefabcdefabcdefabcdefabcdefabcdefabcd")
	if err != nil {
		t.Fatal(err)
	}
	rows := []buildTestRow{{commentID: "42", resolved: domain.KnownObservation(false), line: 7}}
	changed := buildTestFinalizedResultWithOptions(t, rows, buildTestFinalOptions{finalHead: otherHead})
	defer changed.Release()
	changedReport, err := Build(changed, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if changedReport.Coverage.ReportStatus != ReportPartial || changedReport.Coverage.HeadConsistency != HeadChanged ||
		!changedReport.RecheckedHeadSHA.Known || changedReport.RecheckedHeadSHA.Value != otherHead.String() ||
		!containsReason(changedReport.Coverage.Reasons, ReasonHeadChanged) {
		t.Fatalf("changed-head report = %#v", changedReport.Coverage)
	}
	changedRecord := changedReport.Records[0]
	if changedRecord.Evidence.Classification != ClassificationUnknown || changedRecord.Evidence.FileChanged.Known ||
		changedRecord.Evidence.DirectOverlap.Known || changedRecord.Evidence.ChangedOldRanges.Known ||
		!containsReason(changedRecord.Coverage.Reasons, ReasonHeadChanged) ||
		changedRecord.PlatformState.Resolved != Some(false) {
		t.Fatalf("changed-head record retained invalid evidence or lost independent state: %#v", changedRecord)
	}

	unverified := buildTestFinalizedResultWithOptions(t, rows, buildTestFinalOptions{finalHeadError: true})
	defer unverified.Release()
	unverifiedReport, err := Build(unverified, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if unverifiedReport.Coverage.ReportStatus != ReportPartial || unverifiedReport.Coverage.HeadConsistency != HeadUnverified ||
		unverifiedReport.RecheckedHeadSHA.Known ||
		!containsReason(unverifiedReport.Coverage.Reasons, ReasonHeadRecheckFailed) ||
		!containsReason(unverifiedReport.Records[0].Coverage.Reasons, ReasonHeadRecheckFailed) {
		t.Fatalf("unverified-head report = %#v", unverifiedReport.Coverage)
	}
}

func TestBuildMapsCoordinatorStructuralEvidenceAndStrictRoundTrip(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	finalized := buildTestFinalizedResult(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, evidence: fixture,
	}})
	defer finalized.Release()

	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Coverage.ReportStatus != ReportComplete || len(got.Records) != 1 {
		t.Fatalf("complete structural evidence report status=%q records=%d coverage=%#v",
			got.Coverage.ReportStatus, len(got.Records), got.Coverage)
	}
	record := got.Records[0]
	if record.Evidence.Classification != ClassificationRangeOverlap || record.Evidence.DirectOverlap != Some(true) ||
		record.Evidence.FileChanged != Some(true) || record.Evidence.PatchVerification != PatchLineReconstructionVerified ||
		record.Evidence.ChangedOldRanges.Known != true || len(record.Evidence.ChangedOldRanges.Value) != 1 ||
		record.Evidence.ChangedOldRanges.Value[0] != (LineInterval{2, 2}) ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTCompare) ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTGitCommit) ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTGitTree) ||
		!hasProvenanceSource(record.Provenance.Sources, SourceRESTGitBlob) {
		t.Fatalf("coordinator evidence or provenance = %#v", record)
	}
	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(encoded)
	if err != nil || !reflect.DeepEqual(decoded, got) {
		t.Fatalf("strict decoder round-trip changed coordinator report: err=%v", err)
	}
}

func TestBuildMatchesLargeRESTIdentityWhenGraphQLNumericIdentityIsErrorAffected(t *testing.T) {
	largeID := "900719925474099312345678901234567890123456789"
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	finalized := buildTestFinalizedResult(t, []buildTestRow{{
		commentID: largeID, resolved: domain.KnownObservation(false), line: 2,
		evidence: fixture, graphDBIDErrorAffected: true,
	}})
	defer finalized.Release()

	review, exists := finalized.RecordAt(0)
	if !exists || review.Review().Identity.Kind != app.RecordMatched ||
		!review.Review().Identity.RESTID.Known() || review.Review().Identity.RESTID.Value != largeID ||
		!review.Review().Identity.RESTNodeID.Known() || !review.Review().Identity.RootNodeID.Known() ||
		review.Review().Identity.RESTNodeID.Value != review.Review().Identity.RootNodeID.Value {
		t.Fatalf("stable node identity did not match the error-affected numeric identity: %#v", review.Review().Identity)
	}
	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Coverage.ReportStatus != ReportComplete || len(got.Records) != 1 ||
		got.Records[0].CommentID != Some(largeID) || !got.Records[0].CommentNodeID.Known ||
		got.Records[0].CommentNodeID.Value != review.Review().Identity.RESTNodeID.Value ||
		got.Records[0].Evidence.Classification != ClassificationRangeOverlap ||
		got.Records[0].Evidence.PatchVerification != PatchLineReconstructionVerified {
		t.Fatalf("large stable identity or independent evidence changed: coverage=%#v record=%#v", got.Coverage, got.Records)
	}
	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(encoded)
	if err != nil || !reflect.DeepEqual(decoded, got) {
		t.Fatalf("large-identity report failed strict round trip: err=%v", err)
	}
}

func TestBuildDiagnosticsClassifyRecordAndCollectionMappingFailures(t *testing.T) {
	t.Run("collection reason mapping", func(t *testing.T) {
		finalized := buildTestFinalizedResultWithOptions(t, nil, buildTestFinalOptions{
			graphQLIssues: []ports.CollectionIssue{{Code: "incomplete", Impact: ports.CollectionIssueCoverageGap,
				Scope: ports.CollectionIssueScope(255), Count: 1}},
		})
		defer finalized.Release()
		_, buildErr := Build(finalized, "0.1.0-test", false)
		info, ok := DiagnosticFromError(buildErr)
		if !ok || info.Stage != DiagnosticStageCollectionReasons ||
			info.InvariantID != DiagnosticIDCollectionReasonMappingFailed || info.RecordOrdinal != 0 {
			t.Fatalf("collection reason diagnostic = %#v, ok=%v err=%v", info, ok, buildErr)
		}
	})
}

func TestBuildKeepsParentUnknownRecordLocalWhenRootOrAnchorEvidenceConflicts(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	unrelatedPath, err := domain.NewRepoPath("src/other.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	for _, test := range []struct {
		name string
		row  buildTestRow
	}{
		{name: "root identity conflict", row: buildTestRow{commentID: "42", resolved: domain.KnownObservation(false),
			line: 2, evidence: fixture, hasUnknownAuthorReply: true, graphDBIDOverride: "99"}},
		{name: "anchor conflict", row: buildTestRow{commentID: "42", resolved: domain.KnownObservation(false),
			line: 2, evidence: fixture, hasUnknownAuthorReply: true,
			threadAnchor: &buildTestThreadAnchorFixture{path: domain.KnownObservation(unrelatedPath),
				subjectType: domain.KnownObservation("LINE"), diffSide: domain.KnownObservation("RIGHT"),
				startDiffSide: domain.KnownObservation("RIGHT"), originalLine: domain.KnownObservation[int64](2),
				originalStartLine: domain.KnownObservation[int64](2)}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			finalized := buildTestFinalizedResult(t, []buildTestRow{test.row})
			defer finalized.Release()
			got, err := Build(finalized, "0.1.0-test", false)
			if err != nil {
				t.Fatal(err)
			}
			var affected *Record
			for index := range got.Records {
				if containsReason(got.Records[index].Coverage.Reasons, ReasonUnmatchedComment) {
					affected = &got.Records[index]
					break
				}
			}
			if affected == nil || got.Coverage.ReportStatus != ReportPartial ||
				affected.Evidence.Classification != ClassificationUnknown ||
				affected.Evidence.PatchVerification == PatchLineReconstructionVerified ||
				!containsReason(affected.Coverage.Reasons, ReasonUnmatchedComment) {
				t.Fatalf("conflicted identity or anchor was upgraded or parent reason was broadly deferred: %#v", got)
			}
			if err := got.Validate(); err != nil {
				t.Fatalf("conflict boundary report failed validation: %v", err)
			}
		})
	}
}

func TestBuildDefersParentUnknownWhenStructuralEvidenceIsIndependentlyTrusted(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	finalized := buildTestFinalizedResult(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2,
		evidence: fixture, hasAuthorReply: true, hasUnknownAuthorReply: true,
	}})
	defer finalized.Release()

	review, exists := finalized.RecordAt(0)
	if !exists || review.Review().Coverage.ReplyRelationships != domain.CoveragePartial ||
		!review.Review().Coverage.RootIdentityKnown || !review.Review().Coverage.HeadConsistent ||
		!review.Review().Anchor.IdentityTrusted || !review.Review().Anchor.ProvenanceConsistent ||
		!review.Review().Anchor.StructuralEligible || review.Evidence().Classification() != domain.EvidenceRangeOverlap ||
		!review.Evidence().PatchVerification().Verified() {
		t.Fatalf("fixture did not preserve the independently trusted parent-unknown boundary: review=%#v evidence=%#v",
			review.Review(), review.Evidence())
	}
	replyObserved, replyKnown := review.Review().Platform.AuthorReplyObserved.Value()
	if !replyKnown || !replyObserved {
		t.Fatalf("fixture should retain the independently observed author reply: %#v", review.Review().Platform)
	}

	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatalf("Build() rejected trusted structural evidence with partial reply-parent coverage: %v", err)
	}
	if len(got.Records) != 1 || got.Records[0].Evidence.Classification != ClassificationRangeOverlap ||
		got.Records[0].Evidence.PatchVerification != PatchLineReconstructionVerified ||
		got.Records[0].PlatformState.AuthorReplyObserved != Some(true) ||
		got.Records[0].Coverage.ReplyEnumeration != CoveragePartial ||
		containsReason(got.Records[0].Coverage.Reasons, ReasonUnmatchedComment) ||
		!containsReason(got.Records[0].Coverage.Reasons, ReasonIncompleteThreads) ||
		!containsReason(got.Coverage.Reasons, ReasonUnmatchedComment) {
		t.Fatalf("parent-unknown report lost scope, verified evidence, or known reply observation: coverage=%#v record=%#v",
			got.Coverage, got.Records)
	}
	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(encoded)
	if err != nil || !reflect.DeepEqual(decoded, got) {
		t.Fatalf("parent-unknown report failed strict round trip: err=%v", err)
	}
	if containsReason(got.Coverage.Reasons, ReasonIncompleteThreads) ||
		containsReason(got.Coverage.Reasons, ReasonIncompleteComments) {
		t.Fatalf("record-local reply uncertainty fabricated global collection incompleteness: %#v", got.Coverage)
	}

	invalid := got
	invalid.Records = append([]Record(nil), got.Records...)
	invalid.Records[0].Coverage.Reasons = append(append([]Reason(nil), got.Records[0].Coverage.Reasons...), ReasonUnmatchedComment)
	sort.Slice(invalid.Records[0].Coverage.Reasons, func(left, right int) bool {
		return invalid.Records[0].Coverage.Reasons[left] < invalid.Records[0].Coverage.Reasons[right]
	})
	validationErr := invalid.Validate()
	info, ok := DiagnosticFromError(validationErr)
	if !ok || info.Stage != DiagnosticStageReportValidation ||
		info.InvariantID != DiagnosticIDRecordDefinitiveReasonIncompatible || info.RecordOrdinal != 1 ||
		info.Class != ClassificationRangeOverlap || info.Reason != ReasonUnmatchedComment ||
		FormatDiagnostic(info) != "diagnostic stage=report_validation invariant=record_definitive_reason_incompatible record=1 class=range_overlap_observed reason=unmatched_comment\n" {
		t.Fatalf("definitive evidence diagnostic was not exact and bounded: info=%#v err=%v formatted=%q",
			info, validationErr, FormatDiagnostic(info))
	}
}

func TestBuildPreservesVerifiedEvidenceForRESTOnlyRoot(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	finalized := buildTestFinalizedResult(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2,
		evidence: fixture, sourcePresence: buildTestRESTOnly,
	}})
	defer finalized.Release()
	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Records) != 1 || got.Records[0].Evidence.Classification != ClassificationRangeOverlap ||
		containsReason(got.Records[0].Coverage.Reasons, ReasonUnmatchedComment) ||
		!containsReason(got.Records[0].Coverage.Reasons, ReasonIncompleteThreads) ||
		!containsReason(got.Coverage.Reasons, ReasonUnmatchedComment) {
		t.Fatalf("REST-only identity changed independent evidence or lost its scope: coverage=%#v record=%#v",
			got.Coverage, got.Records)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("REST-only evidence report failed validation: %v", err)
	}
	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err := Decode(encoded); err != nil || !reflect.DeepEqual(decoded, got) {
		t.Fatalf("REST-only evidence report failed strict round trip: %v", err)
	}
}

func TestBuildMapsComparisonTruncationAtSelectedEvidenceScope(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
		fileListCoverage: ports.ComparisonFileListPotentiallyTruncated,
	}
	finalized := buildTestFinalizedResult(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, evidence: fixture,
	}})
	defer finalized.Release()
	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Records) != 1 || got.Records[0].Evidence.Classification != ClassificationRangeOverlap ||
		containsReason(got.Coverage.Reasons, ReasonComparisonTruncated) ||
		!containsWarning(got.Coverage.Warnings, WarningComparisonTruncated) {
		t.Fatalf("truncated comparison mapping = coverage=%#v record=%#v", got.Coverage, got.Records)
	}
	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err := Decode(encoded); err != nil || !reflect.DeepEqual(decoded, got) {
		t.Fatalf("truncated comparison strict round trip failed: %v", err)
	}
}

func TestBuildMapsTruncatedComparisonWithMissingSelectedAnchorEvidence(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	headSHA, err := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	anchorPath, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	unrelatedPath, err := domain.NewRepoPath("docs/other.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name          string
		old, head     []byte
		wantChanged   Nullable[bool]
		wantClass     Classification
		wantStatus    ReportStatus
		wantTruncated bool
	}{
		{name: "different endpoints without selected patch", old: []byte("before\nold\nafter\n"),
			head: []byte("before\nnew\nafter\n"), wantChanged: Some(true), wantClass: ClassificationUnknown,
			wantStatus: ReportPartial, wantTruncated: true},
		{name: "identical endpoints independently verify unchanged", old: []byte("same\n"), head: []byte("same\n"),
			wantChanged: Some(false), wantClass: ClassificationFileUnchanged, wantStatus: ReportComplete, wantTruncated: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			unrelatedBlob := testGitBlobSHA([]byte("unrelated head\n"))
			missingDiffHunk := domain.MissingObservation[string]()
			fixture := &buildTestStructuralFixture{
				original: original, headSHA: headSHA, path: unrelatedPath,
				old: []byte("unrelated old\n"), head: []byte("unrelated head\n"),
				fileListCoverage:  ports.ComparisonFileListPotentiallyTruncated,
				comparisonRowsSet: true,
				comparisonRows: []ports.ComparisonFileObservation{{
					Filename:         domain.KnownObservation(unrelatedPath),
					PreviousFilename: domain.MissingObservation[domain.RepoPath](),
					Status:           domain.KnownObservation(ports.ComparisonFileStatusModified),
					Additions:        domain.KnownObservation[int64](1), Deletions: domain.KnownObservation[int64](1),
					Changes: domain.KnownObservation[int64](2),
					Patch:   domain.MissingObservation[string](), BlobSHA: domain.KnownObservation(unrelatedBlob),
				}},
				fileVersionsSet: true,
				fileVersions: []buildTestFileVersionFixture{
					newBuildTestRegularVersionFixture(original, anchorPath, test.old),
					newBuildTestRegularVersionFixture(headSHA, anchorPath, test.head),
				},
			}
			finalized := buildTestFinalizedResult(t, []buildTestRow{{
				commentID: "42", resolved: domain.KnownObservation(false), line: 1,
				anchorPath: &anchorPath, diffHunk: &missingDiffHunk, evidence: fixture,
			}})
			defer finalized.Release()
			if !finalized.Reportable() || finalized.Outcome() == app.AttemptFatal {
				t.Fatalf("valid independent endpoint fixtures produced outcome %v, diagnostics %#v",
					finalized.Outcome(), finalized.Diagnostics())
			}
			got, err := Build(finalized, "0.1.0-test", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Records) != 1 || got.Records[0].Evidence.Classification != test.wantClass ||
				got.Records[0].Evidence.FileChanged != test.wantChanged ||
				got.Coverage.ReportStatus != test.wantStatus ||
				containsWarning(got.Coverage.Warnings, WarningComparisonTruncated) != test.wantTruncated {
				t.Fatalf("truncated missing-target mapping = coverage=%#v record=%#v", got.Coverage, got.Records)
			}
			if test.wantChanged.Known && test.wantChanged.Value &&
				!containsReason(got.Records[0].Coverage.Reasons, ReasonComparisonTruncated) {
				t.Fatalf("differing endpoints without selected patch lost its record limitation: %#v", got.Records[0].Coverage)
			}
			encoded, err := Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if decoded, err := Decode(encoded); err != nil || !reflect.DeepEqual(decoded, got) {
				t.Fatalf("truncated missing-target strict round trip failed: %v", err)
			}
		})
	}
}

func TestBuildMapsCoordinatorClassificationTable(t *testing.T) {
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	ancestor, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	identical, err := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name           string
		original       domain.SHA
		old            string
		head           string
		patch          string
		line           int64
		adds           int64
		deletes        int64
		changes        int64
		want           Classification
		wantPatch      PatchVerification
		wantFileChange Nullable[bool]
		wantOverlap    Nullable[bool]
		wantAdjacent   Nullable[bool]
	}{
		{name: "range overlap", original: ancestor, old: "before\nold\nafter\n", head: "before\nnew\nafter\n",
			patch: "@@ -2 +2 @@\n-old\n+new\n", line: 2, adds: 1, deletes: 1, changes: 2,
			want: ClassificationRangeOverlap, wantPatch: PatchLineReconstructionVerified,
			wantFileChange: Some(true), wantOverlap: Some(true), wantAdjacent: Some(false)},
		{name: "adjacent insertion", original: ancestor, old: "one\ntwo\n", head: "zero\none\ntwo\n",
			patch: "@@ -0,0 +1 @@\n+zero\n", line: 1, adds: 1, deletes: 0, changes: 1,
			want: ClassificationAdjacentInsert, wantPatch: PatchLineReconstructionVerified,
			wantFileChange: Some(true), wantOverlap: Some(false), wantAdjacent: Some(true)},
		{name: "change elsewhere", original: ancestor, old: "one\ntwo\nthree\n", head: "ONE\ntwo\nthree\n",
			patch: "@@ -1,3 +1,3 @@\n-one\n+ONE\n two\n three\n", line: 3, adds: 1, deletes: 1, changes: 2,
			want: ClassificationChangeElsewhere, wantPatch: PatchLineReconstructionVerified,
			wantFileChange: Some(true), wantOverlap: Some(false), wantAdjacent: Some(false)},
		{name: "file unchanged", original: identical, old: "one\ntwo\n", head: "one\ntwo\n",
			line: 2, want: ClassificationFileUnchanged, wantPatch: PatchIdenticalBytesVerified,
			wantFileChange: Some(false), wantOverlap: Some(false), wantAdjacent: Some(false)},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fixture := &buildTestStructuralFixture{original: test.original, path: path,
				old: []byte(test.old), head: []byte(test.head), patch: test.patch,
				additions: test.adds, deletions: test.deletes, changes: test.changes,
				status: ports.ComparisonFileStatusModified}
			finalized := buildTestFinalizedResult(t, []buildTestRow{{
				commentID: "42", resolved: domain.KnownObservation(false), line: test.line, evidence: fixture,
			}})
			defer finalized.Release()
			got, err := Build(finalized, "0.1.0-test", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Records) != 1 {
				t.Fatalf("record count = %d, want 1", len(got.Records))
			}
			record := got.Records[0]
			if record.Evidence.Classification != test.want || record.Evidence.PatchVerification != test.wantPatch ||
				record.Evidence.FileChanged != test.wantFileChange || record.Evidence.DirectOverlap != test.wantOverlap ||
				record.Evidence.AdjacentInsertion != test.wantAdjacent {
				t.Fatalf("classification evidence = %#v, want %q", record.Evidence, test.want)
			}
			encoded, err := Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := Decode(encoded)
			if err != nil || !reflect.DeepEqual(decoded, got) {
				t.Fatalf("strict decoder round-trip failed: %v", err)
			}
		})
	}
}

func TestBuildPreservesCoordinatorIdentityMatrixAndCountScope(t *testing.T) {
	cases := []struct {
		name              string
		presence          buildTestSourcePresence
		wantCommentKnown  bool
		wantNodeKnown     bool
		wantThreadKnown   bool
		wantObservedRoot  int64
		wantObservedThrd  int64
		wantGlobalReason  Reason
		wantRESTSource    bool
		wantGraphQLSource bool
	}{
		{name: "matched", presence: buildTestMatched, wantCommentKnown: true, wantNodeKnown: true,
			wantThreadKnown: true, wantObservedRoot: 1, wantObservedThrd: 1, wantRESTSource: true, wantGraphQLSource: true},
		{name: "REST only", presence: buildTestRESTOnly, wantCommentKnown: true, wantNodeKnown: true,
			wantObservedRoot: 1, wantGlobalReason: ReasonUnmatchedComment, wantRESTSource: true},
		{name: "GraphQL only", presence: buildTestGraphQLOnly, wantNodeKnown: true,
			wantThreadKnown: true, wantObservedThrd: 1, wantGlobalReason: ReasonUnmatchedComment, wantGraphQLSource: true},
		{name: "orphan thread", presence: buildTestOrphanThread,
			wantThreadKnown: true, wantObservedThrd: 1, wantGlobalReason: ReasonUnmatchedComment, wantGraphQLSource: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			finalized := buildTestFinalizedResult(t, []buildTestRow{{
				commentID: "42", resolved: domain.KnownObservation(false), line: 7, sourcePresence: test.presence,
			}})
			defer finalized.Release()
			got, err := Build(finalized, "0.1.0-test", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Records) != 1 || got.Coverage.ObservedRecordCount != 1 || got.Coverage.SelectedRecordCount != 1 ||
				got.Coverage.OmittedRecordCount != 0 || got.Coverage.ObservedRootCount != test.wantObservedRoot ||
				got.Coverage.ObservedThreadCount != test.wantObservedThrd {
				t.Fatalf("record counts or identity admission = coverage %#v records=%#v", got.Coverage, got.Records)
			}
			record := got.Records[0]
			if record.CommentID.Known != test.wantCommentKnown || record.CommentNodeID.Known != test.wantNodeKnown ||
				record.ThreadID.Known != test.wantThreadKnown {
				t.Fatalf("identity mapping comment=%#v node=%#v thread=%#v", record.CommentID,
					record.CommentNodeID, record.ThreadID)
			}
			if hasProvenanceSource(record.Provenance.Sources, SourceRESTComments) != test.wantRESTSource ||
				hasProvenanceSource(record.Provenance.Sources, SourceGraphQLThreads) != test.wantGraphQLSource {
				t.Fatalf("record provenance sources=%v, want REST=%t GraphQL=%t",
					record.Provenance.Sources, test.wantRESTSource, test.wantGraphQLSource)
			}
			if test.wantCommentKnown && record.SourceURL != "https://github.com/owner/repo/pull/17#discussion_r42" ||
				!test.wantCommentKnown && record.SourceURL != "https://github.com/owner/repo/pull/17" {
				t.Fatalf("source URL = %q", record.SourceURL)
			}
			if test.wantGlobalReason != "" && (!containsReason(got.Coverage.Reasons, test.wantGlobalReason) || got.Coverage.ReportStatus != ReportPartial) {
				t.Fatalf("unmatched selected identity was not represented globally: coverage=%#v", got.Coverage)
			}
			if err := got.Validate(); err != nil {
				t.Fatalf("identity report failed validation: %v", err)
			}
		})
	}
}

func TestBuildUnresolvedFilterScopesUnmatchedIdentityToSelectedRecords(t *testing.T) {
	cases := []struct {
		name          string
		presence      buildTestSourcePresence
		wantSelected  int64
		wantOmitted   int64
		wantUnmatched bool
	}{
		{name: "REST-only has unknown resolution and remains selected", presence: buildTestRESTOnly,
			wantSelected: 1, wantUnmatched: true},
		{name: "GraphQL-only resolved record is filtered", presence: buildTestGraphQLOnly,
			wantOmitted: 1},
		{name: "orphan resolved thread is filtered", presence: buildTestOrphanThread,
			wantOmitted: 1},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			finalized := buildTestFinalizedResult(t, []buildTestRow{{
				commentID: "42", resolved: domain.KnownObservation(true), line: 7, sourcePresence: test.presence,
			}})
			defer finalized.Release()
			got, err := Build(finalized, "0.1.0-test", true)
			if err != nil {
				t.Fatal(err)
			}
			if got.Coverage.ObservedRecordCount != 1 || got.Coverage.SelectedRecordCount != test.wantSelected ||
				got.Coverage.OmittedRecordCount != test.wantOmitted || int64(len(got.Records)) != test.wantSelected {
				t.Fatalf("unresolved filter counts = %#v, records=%#v", got.Coverage, got.Records)
			}
			if containsReason(got.Coverage.Reasons, ReasonUnmatchedComment) != test.wantUnmatched {
				t.Fatalf("unmatched identity reason = %v, want %v: %#v", containsReason(got.Coverage.Reasons, ReasonUnmatchedComment),
					test.wantUnmatched, got.Coverage)
			}
			if test.wantSelected == 0 && got.Coverage.ReportStatus != ReportComplete {
				t.Fatalf("omitted source-only row made empty selected report %q: %#v", got.Coverage.ReportStatus, got.Coverage)
			}
			if test.wantSelected == 1 && (len(got.Records) != 1 || got.Records[0].PlatformState.Resolved.Known) {
				t.Fatalf("REST-only row lost unknown resolved state: %#v", got.Records)
			}
			if err := got.Validate(); err != nil {
				t.Fatalf("filtered identity report failed validation: %v", err)
			}
		})
	}
}

func TestBuildKeepsDuplicateCoordinatorIdentitiesRepresentable(t *testing.T) {
	finalized := buildTestFinalizedResult(t, []buildTestRow{
		{commentID: "42", resolved: domain.KnownObservation(false), line: 7},
		{commentID: "42", resolved: domain.KnownObservation(false), line: 8},
	})
	defer finalized.Release()
	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	hasRecordConflict := len(got.Records) > 0 && containsReason(got.Records[0].Coverage.Reasons, ReasonIdentityConflict)
	if got.Coverage.ReportStatus != ReportPartial || got.Coverage.ObservedRootCount != 2 || !hasRecordConflict {
		t.Fatalf("duplicate source IDs were not represented as a conflict: coverage=%#v records=%#v", got.Coverage, got.Records)
	}
	seen := make(map[string]struct{}, len(got.Records))
	for _, record := range got.Records {
		if _, exists := seen[record.RecordID]; exists {
			t.Fatalf("duplicate logical identity produced duplicate record ID %q", record.RecordID)
		}
		seen[record.RecordID] = struct{}{}
	}
	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(encoded)
	if err != nil || !reflect.DeepEqual(decoded, got) {
		t.Fatalf("duplicate identity report failed strict round trip: %v", err)
	}
}

func TestBuildUsesPRFallbackWhenCoordinatorHasNoNumericIdentity(t *testing.T) {
	finalized := buildTestFinalizedResult(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 7,
		omitRESTID: true, omitGraphDBID: true,
	}})
	defer finalized.Release()
	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Records) != 1 || got.Records[0].CommentID.Known ||
		got.Records[0].SourceURL != "https://github.com/owner/repo/pull/17" ||
		!got.Records[0].CommentNodeID.Known || !got.Records[0].ThreadID.Known {
		t.Fatalf("missing numeric identity mapping = %#v", got.Records)
	}
}

func TestBuildSeparatesGlobalAndRecordResourceDiagnostics(t *testing.T) {
	resourceIssue := ports.CollectionIssue{
		Code: "rate_limited", Impact: ports.CollectionIssueRecordLimitation,
		Scope: ports.CollectionIssueScopeNested, Count: 1,
		ThreadID: domain.KnownObservation("THREAD_42"),
	}
	options := buildTestFinalOptions{
		graphQLIssues:        []ports.CollectionIssue{resourceIssue},
		admissionLimit:       1 << 20,
		rejectAdmissionSizes: []int64{105, 5504},
	}
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	resourceLimitedEvidence := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	execution := buildTestExecutionWithOptions(t,
		[]buildTestRow{{commentID: "42", resolved: domain.KnownObservation(false), line: 2, evidence: resourceLimitedEvidence}}, options)
	finalized := execution.finalized
	defer finalized.Release()
	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Coverage.ReportStatus != ReportPartial || !containsReason(got.Coverage.Reasons, ReasonLimitExceeded) ||
		len(got.Records) != 1 || !containsReason(got.Records[0].Coverage.Reasons, ReasonLimitExceeded) ||
		got.Records[0].Evidence.Classification != ClassificationUnknown {
		t.Fatalf("global/record resource scope collapsed: coverage=%#v records=%#v", got.Coverage, got.Records)
	}
	assertBuildReportRoundTrip(t, got)

	filteredResult := buildTestFinalizedResultWithOptions(t,
		[]buildTestRow{{commentID: "42", resolved: domain.KnownObservation(true), line: 2, evidence: resourceLimitedEvidence}}, options)
	defer filteredResult.Release()
	filtered, err := Build(filteredResult, "0.1.0-test", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered.Records) != 0 || filtered.Coverage.ObservedRecordCount != 1 ||
		filtered.Coverage.SelectedRecordCount != 0 || filtered.Coverage.OmittedRecordCount != 1 ||
		!containsReason(filtered.Coverage.Reasons, ReasonLimitExceeded) {
		t.Fatalf("global resource admission was lost with zero selected records: %#v", filtered.Coverage)
	}
	assertBuildReportRoundTrip(t, filtered)
}

func TestBuildMapsNestedFailureWithoutInvalidatingDefinitiveRangeEvidence(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	issue := ports.CollectionIssue{
		Code: "rate_limited", Impact: ports.CollectionIssueRecordLimitation,
		Scope: ports.CollectionIssueScopeNested, Count: 1,
		ThreadID: domain.KnownObservation("THREAD_42"),
	}
	finalized := buildTestFinalizedResultWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2,
		nestedCoverage: ports.EnumerationCoveragePartial, evidence: fixture,
	}}, buildTestFinalOptions{graphQLIssues: []ports.CollectionIssue{issue}})
	defer finalized.Release()
	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Coverage.ReportStatus != ReportPartial || !containsReason(got.Coverage.Reasons, ReasonRateLimited) ||
		len(got.Records) != 1 || got.Records[0].Evidence.Classification != ClassificationRangeOverlap ||
		!containsReason(got.Records[0].Coverage.Reasons, ReasonIncompleteThreads) ||
		containsReason(got.Records[0].Coverage.Reasons, ReasonRateLimited) {
		t.Fatalf("nested failure damaged independent evidence or lost its typed report reason: coverage=%#v record=%#v",
			got.Coverage, got.Records)
	}
	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err := Decode(encoded); err != nil || !reflect.DeepEqual(decoded, got) {
		t.Fatalf("strict decoder rejected scoped nested report: %v", err)
	}

	omitted := buildTestFinalizedResultWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(true), line: 7,
		nestedCoverage: ports.EnumerationCoveragePartial,
	}}, buildTestFinalOptions{graphQLIssues: []ports.CollectionIssue{issue}})
	defer omitted.Release()
	filtered, err := Build(omitted, "0.1.0-test", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered.Records) != 0 || containsReason(filtered.Coverage.Reasons, ReasonRateLimited) ||
		filtered.Coverage.OmittedRecordCount != 1 || filtered.Coverage.ReportStatus != ReportComplete {
		t.Fatalf("omitted record-local failure contaminated selected output: coverage=%#v collection=%#v issues=%#v diagnostics=%#v counts=%#v",
			filtered.Coverage, omitted.CollectionSummary(), omitted.ReconciliationIssues(), omitted.InspectionDiagnostics(), omitted.ReconciliationCounts())
	}
}

func TestBuildMapsFieldFailureWithoutManufacturingStructuralFailure(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	issue := ports.CollectionIssue{
		Code: "invalid_response", Impact: ports.CollectionIssueRecordLimitation,
		Scope: ports.CollectionIssueScopeField, Count: 1,
		ThreadID: domain.KnownObservation("THREAD_42"),
	}
	finalized := buildTestFinalizedResultWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, evidence: fixture,
	}}, buildTestFinalOptions{restIssues: []ports.CollectionIssue{issue}})
	defer finalized.Release()
	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Coverage.ReportStatus != ReportPartial || !containsReason(got.Coverage.Reasons, ReasonInvalidResponse) ||
		len(got.Records) != 1 || got.Records[0].Evidence.Classification != ClassificationRangeOverlap ||
		!containsReason(got.Records[0].Coverage.Reasons, ReasonIncompleteComments) {
		t.Fatalf("field-level error damaged independent evidence: coverage=%#v record=%#v", got.Coverage, got.Records)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("field-level report failed validation: %v", err)
	}

	omitted := buildTestFinalizedResultWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(true), line: 2, evidence: fixture,
	}}, buildTestFinalOptions{restIssues: []ports.CollectionIssue{issue}})
	defer omitted.Release()
	filtered, err := Build(omitted, "0.1.0-test", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered.Records) != 0 || containsReason(filtered.Coverage.Reasons, ReasonInvalidResponse) ||
		filtered.Coverage.OmittedRecordCount != 1 || filtered.Coverage.ReportStatus != ReportComplete {
		t.Fatalf("omitted field limitation contaminated selected report: %#v", filtered.Coverage)
	}
}

func TestBuildKeepsGlobalReasonsWhenFilterSelectsNoRecords(t *testing.T) {
	otherHead, err := domain.ParseSHA("abcdefabcdefabcdefabcdefabcdefabcdefabcd")
	if err != nil {
		t.Fatal(err)
	}
	rows := []buildTestRow{{commentID: "42", resolved: domain.KnownObservation(true), line: 7}}
	for _, test := range []struct {
		name    string
		options buildTestFinalOptions
		want    Reason
	}{
		{name: "incomplete global collections", options: buildTestFinalOptions{partialCollections: true}, want: ReasonIncompleteComments},
		{name: "changed head", options: buildTestFinalOptions{finalHead: otherHead}, want: ReasonHeadChanged},
	} {
		t.Run(test.name, func(t *testing.T) {
			finalized := buildTestFinalizedResultWithOptions(t, rows, test.options)
			defer finalized.Release()
			got, err := Build(finalized, "0.1.0-test", true)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Records) != 0 || got.Coverage.SelectedRecordCount != 0 || got.Coverage.OmittedRecordCount != 1 ||
				got.Coverage.ReportStatus != ReportPartial || !containsReason(got.Coverage.Reasons, test.want) {
				t.Fatalf("zero-selected global limitation report = %#v", got.Coverage)
			}
		})
	}
}

func TestBuildMapsTypedCollectionFailuresWithoutIssueRows(t *testing.T) {
	finalized := buildTestFinalizedResultWithOptions(t, nil, buildTestFinalOptions{
		restError:    ports.NewReviewCollectionError(ports.CollectionFailureRateLimited, "", false),
		graphQLError: ports.NewReviewCollectionError(ports.CollectionFailurePermissionDenied, "", false),
	})
	defer finalized.Release()

	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Coverage.ReportStatus != ReportPartial ||
		!containsReason(got.Coverage.Reasons, ReasonRateLimited) ||
		!containsReason(got.Coverage.Reasons, ReasonPermissionDenied) {
		t.Fatalf("typed collection failures were not preserved: %#v", got.Coverage)
	}
}

func TestBuildMapsAuthorReplyUncertaintyWithoutConfusingMissingAuthor(t *testing.T) {
	rows := []buildTestRow{
		{commentID: "1", resolved: domain.KnownObservation(false), line: 7, hasAuthorReply: true},
		{commentID: "2", resolved: domain.KnownObservation(false), line: 8, nestedCoverage: ports.EnumerationCoveragePartial},
	}
	finalized := buildTestFinalizedResult(t, rows)
	defer finalized.Release()

	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("mixed known and unknown author-reply observations failed validation: %v", err)
	}
	if got.Coverage.ReportStatus != ReportPartial || containsReason(got.Coverage.Reasons, ReasonMissingAuthor) {
		t.Fatalf("known PR author with one incomplete reply enumeration got global reasons %v and status %q",
			got.Coverage.Reasons, got.Coverage.ReportStatus)
	}
	byID := make(map[string]Record, len(got.Records))
	for _, record := range got.Records {
		byID[record.CommentID.Value] = record
	}
	if byID["1"].PlatformState.AuthorReplyObserved != Some(true) {
		t.Fatalf("verified author reply was lost: %#v", byID["1"].PlatformState.AuthorReplyObserved)
	}
	if byID["2"].PlatformState.AuthorReplyObserved.Known ||
		!containsReason(byID["2"].Coverage.Reasons, ReasonIncompleteThreads) ||
		containsReason(byID["2"].Coverage.Reasons, ReasonMissingAuthor) {
		t.Fatalf("incomplete reply evidence was misclassified: state=%#v reasons=%v",
			byID["2"].PlatformState.AuthorReplyObserved, byID["2"].Coverage.Reasons)
	}

	encoded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(encoded)
	if err != nil || len(decoded.Records) != 2 || decoded.Records[0].PlatformState.AuthorReplyObserved != Some(true) {
		t.Fatalf("mixed reply report did not round-trip: decoded=%#v err=%v", decoded, err)
	}
}

func TestBuildDerivesMissingAuthorOnlyFromPRIdentity(t *testing.T) {
	finalized := buildTestFinalizedResultWithOptions(t,
		[]buildTestRow{{commentID: "1", resolved: domain.KnownObservation(false), line: 7}},
		buildTestFinalOptions{missingAuthor: true})
	defer finalized.Release()

	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("missing-author report failed validation: %v", err)
	}
	if !containsReason(got.Coverage.Reasons, ReasonMissingAuthor) ||
		got.Records[0].PlatformState.AuthorReplyObserved.Known {
		t.Fatalf("missing PR author was not kept global with unknown reply state: coverage=%v reply=%#v",
			got.Coverage.Reasons, got.Records[0].PlatformState.AuthorReplyObserved)
	}
}

func TestBuildPreservesKnownNegativeReplyOnlyBesideIncompleteReply(t *testing.T) {
	rows := []buildTestRow{
		{commentID: "1", resolved: domain.KnownObservation(false), line: 7},
		{commentID: "2", resolved: domain.KnownObservation(false), line: 8, nestedCoverage: ports.EnumerationCoveragePartial},
	}
	finalized := buildTestFinalizedResult(t, rows)
	defer finalized.Release()

	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("negative and incomplete reply observations failed validation: %v", err)
	}
	byID := make(map[string]Record, len(got.Records))
	for _, record := range got.Records {
		byID[record.CommentID.Value] = record
	}
	if byID["1"].PlatformState.AuthorReplyObserved != Some(false) ||
		byID["1"].Coverage.ReplyEnumeration != CoverageComplete {
		t.Fatalf("complete enumeration did not preserve known false: state=%#v coverage=%q",
			byID["1"].PlatformState.AuthorReplyObserved, byID["1"].Coverage.ReplyEnumeration)
	}
	if byID["2"].PlatformState.AuthorReplyObserved.Known ||
		byID["2"].Coverage.ReplyEnumeration != CoveragePartial ||
		!containsReason(byID["2"].Coverage.Reasons, ReasonIncompleteThreads) {
		t.Fatalf("partial enumeration produced a definite negative or missing reason: state=%#v coverage=%q reasons=%v",
			byID["2"].PlatformState.AuthorReplyObserved, byID["2"].Coverage.ReplyEnumeration, byID["2"].Coverage.Reasons)
	}
}

func TestBuildFiltersResolvedRecordLocalReplyUncertainty(t *testing.T) {
	finalized := buildTestFinalizedResult(t, []buildTestRow{{
		commentID: "1", resolved: domain.KnownObservation(true), line: 7,
		nestedCoverage: ports.EnumerationCoveragePartial,
	}})
	defer finalized.Release()

	got, err := Build(finalized, "0.1.0-test", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("filtered report failed validation: %v", err)
	}
	if got.Coverage.ReportStatus != ReportComplete || len(got.Records) != 0 ||
		got.Coverage.ObservedRecordCount != 1 || got.Coverage.SelectedRecordCount != 0 ||
		got.Coverage.OmittedRecordCount != 1 || containsReason(got.Coverage.Reasons, ReasonMissingAuthor) {
		t.Fatalf("omitted record-only reply uncertainty contaminated the selected report: coverage=%#v records=%v",
			got.Coverage, got.Records)
	}
}

func TestBuildRecordIDsIgnoreCaptureTimestamps(t *testing.T) {
	rows := []buildTestRow{
		{commentID: "2", resolved: domain.KnownObservation(false), line: 7},
		{commentID: "10", resolved: domain.KnownObservation(false), line: 7},
	}
	firstResult := buildTestFinalizedResult(t, rows)
	defer firstResult.Release()
	secondResult := buildTestFinalizedResultWithOptions(t, rows, buildTestFinalOptions{captureOffset: 24 * time.Hour})
	defer secondResult.Release()

	first, err := Build(firstResult, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Build(secondResult, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	for index := range first.Records {
		if first.Records[index].CommentID != second.Records[index].CommentID ||
			first.Records[index].RecordID != second.Records[index].RecordID {
			t.Fatalf("record identity changed with only capture timestamps: first=(%#v,%q) second=(%#v,%q)",
				first.Records[index].CommentID, first.Records[index].RecordID,
				second.Records[index].CommentID, second.Records[index].RecordID)
		}
	}
	firstJSON, err := Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	secondJSON, err := Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	firstJSON = omitApprovedReportTimestamps(t, firstJSON)
	secondJSON = omitApprovedReportTimestamps(t, secondJSON)
	if !bytes.Equal(firstJSON, secondJSON) {
		t.Fatalf("same observations with different timestamps changed other JSON bytes\nfirst: %s\nsecond: %s", firstJSON, secondJSON)
	}
}

func omitApprovedReportTimestamps(t *testing.T, encoded []byte) []byte {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatal(err)
	}
	delete(document, "capture_started_at")
	delete(document, "capture_finished_at")
	records, ok := document["records"].([]any)
	if !ok {
		t.Fatalf("records has type %T, want array", document["records"])
	}
	for _, value := range records {
		record, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("record has type %T, want object", value)
		}
		provenance, ok := record["provenance"].(map[string]any)
		if !ok {
			t.Fatalf("provenance has type %T, want object", record["provenance"])
		}
		delete(provenance, "observed_at")
	}
	result, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestBuildCanReturnCompleteZeroSelectedReportAfterFiltering(t *testing.T) {
	rows := []buildTestRow{
		{commentID: "2", resolved: domain.KnownObservation(true), line: 7},
		{commentID: "10", resolved: domain.KnownObservation(true), line: 8},
	}
	finalized := buildTestFinalizedResult(t, rows)
	defer finalized.Release()

	got, err := Build(finalized, "0.1.0-test", true)
	if err != nil {
		t.Fatal(err)
	}
	coverage := got.Coverage
	if coverage.ReportStatus != ReportComplete || len(got.Records) != 0 || !coverage.UnresolvedFilter ||
		coverage.ObservedRecordCount != 2 || coverage.SelectedRecordCount != 0 || coverage.OmittedRecordCount != 2 ||
		got.Records == nil {
		t.Fatalf("all-resolved filtered report = %#v, records=%#v", coverage, got.Records)
	}
}

func TestBuildPreservesStructuralEvidenceWithRootAuthorConflict(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	finalized := buildTestFinalizedResult(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, evidence: fixture,
		restAuthorOverride: "rest-bot", graphAuthorOverride: "graphql-bot",
	}})
	defer finalized.Release()

	review, exists := finalized.RecordAt(0)
	if !exists {
		t.Fatal("synthetic root author conflict produced no record")
	}
	reviewView := review.Review()
	if reviewView.Identity.Kind != app.RecordMatched || !reviewView.Anchor.StructuralEligible ||
		!review.Evidence().PatchVerification().Verified() {
		t.Fatalf("synthetic root author conflict did not retain the independent structural inputs: review=%#v evidence=%#v",
			reviewView, review.Evidence())
	}
	hasObservationConflict := false
	for _, limitation := range reviewView.Limitations {
		hasObservationConflict = hasObservationConflict || limitation == app.IssueObservationConflict
	}
	if !hasObservationConflict {
		t.Fatalf("synthetic author discrepancy was not retained as an observation limitation: %v", reviewView.Limitations)
	}

	got, err := Build(finalized, "0.1.0-test", false)
	if err != nil {
		info, _ := DiagnosticFromError(err)
		t.Fatalf("independent structural evidence could not produce a valid partial report: diagnostic=%#v err=%v", info, err)
	}
	if got.Coverage.ReportStatus != ReportPartial || len(got.Records) != 1 ||
		got.Records[0].Evidence.Classification != ClassificationRangeOverlap ||
		got.Records[0].Coverage.RangeEvidence != CoverageComplete ||
		got.Records[0].Evidence.PatchVerification != PatchLineReconstructionVerified ||
		containsReason(got.Records[0].Coverage.Reasons, ReasonIdentityConflict) ||
		!containsReason(got.Coverage.Reasons, ReasonIdentityConflict) {
		t.Fatalf("root-author conflict report lost evidence or scoped its reason incorrectly: coverage=%#v record=%#v",
			got.Coverage, got.Records)
	}
}

func TestBuildPreservesStructuralEvidenceWithReplyObservationConflicts(t *testing.T) {
	original, err := domain.ParseSHA(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := &buildTestStructuralFixture{
		original: original, path: path,
		old: []byte("before\nold\nafter\n"), head: []byte("before\nnew\nafter\n"),
		patch: "@@ -2 +2 @@\n-old\n+new\n", additions: 1, deletions: 1, changes: 2,
	}
	for _, test := range []struct {
		name                      string
		row                       buildTestRow
		wantReplyIdentityConflict bool
	}{
		{name: "reply author conflict", row: buildTestRow{commentID: "42", resolved: domain.KnownObservation(false),
			line: 2, evidence: fixture, hasAuthorReply: true, replyAuthorConflict: true}},
		{name: "reply chronology conflict", row: buildTestRow{commentID: "43", resolved: domain.KnownObservation(false),
			line: 2, evidence: fixture, hasAuthorReply: true, replyChronologyConflict: true}},
		{name: "reply numeric identity conflict", row: buildTestRow{commentID: "44", resolved: domain.KnownObservation(false),
			line: 2, evidence: fixture, hasAuthorReply: true, replyIdentityConflict: true}, wantReplyIdentityConflict: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			finalized := buildTestFinalizedResult(t, []buildTestRow{test.row})
			defer finalized.Release()
			review, exists := finalized.RecordAt(0)
			if !exists {
				t.Fatal("synthetic reply conflict produced no record")
			}
			reviewView := review.Review()
			if reviewView.Identity.Kind != app.RecordMatched || !reviewView.Anchor.StructuralEligible ||
				!review.Evidence().PatchVerification().Verified() {
				t.Fatalf("reply conflict damaged independent root evidence: review=%#v evidence=%#v",
					reviewView, review.Evidence())
			}
			if reviewView.Platform.AuthorReplyObserved.Known() {
				t.Fatalf("conflicted reply observation became a fabricated known value: %#v", reviewView.Platform.AuthorReplyObserved)
			}
			hasReplyIdentityConflict := false
			hasObservationConflict := false
			for _, limitation := range reviewView.Limitations {
				hasReplyIdentityConflict = hasReplyIdentityConflict || limitation == app.IssueReplyIdentityConflict
				hasObservationConflict = hasObservationConflict || limitation == app.IssueObservationConflict
			}
			if test.wantReplyIdentityConflict && !hasReplyIdentityConflict {
				t.Fatalf("reply numeric contradiction lost its scoped origin: %v", reviewView.Limitations)
			}
			if !test.wantReplyIdentityConflict && !hasObservationConflict {
				t.Fatalf("reply observation discrepancy lost its limitation: %v", reviewView.Limitations)
			}

			got, err := Build(finalized, "0.1.0-test", false)
			if err != nil {
				info, _ := DiagnosticFromError(err)
				t.Fatalf("independent structural evidence could not produce a valid partial report: diagnostic=%#v err=%v", info, err)
			}
			record := got.Records[0]
			if got.Coverage.ReportStatus != ReportPartial || record.Evidence.Classification != ClassificationRangeOverlap ||
				record.Coverage.RangeEvidence != CoverageComplete ||
				record.Evidence.PatchVerification != PatchLineReconstructionVerified ||
				record.PlatformState.AuthorReplyObserved.Known ||
				containsReason(record.Coverage.Reasons, ReasonIdentityConflict) ||
				!containsReason(got.Coverage.Reasons, ReasonIdentityConflict) {
				t.Fatalf("reply-conflict report lost evidence or scoped its reason incorrectly: coverage=%#v record=%#v",
					got.Coverage, record)
			}
		})
	}
}

func TestBuildGoldenReports(t *testing.T) {
	rows := []buildTestRow{
		{commentID: "2", resolved: domain.KnownObservation(true), line: 7},
		{commentID: "10", resolved: domain.KnownObservation(false), line: 7},
		{commentID: "100", resolved: domain.NullObservation[bool](), line: 8},
	}
	otherHead, err := domain.ParseSHA("abcdefabcdefabcdefabcdefabcdefabcdefabcd")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name       string
		rows       []buildTestRow
		options    buildTestFinalOptions
		unresolved bool
	}{
		{name: "complete.json"},
		{name: "partial.json", rows: rows[:1]},
		{name: "unresolved-filter.json", rows: rows, unresolved: true},
		{name: "changed-head.json", rows: rows[:1], options: buildTestFinalOptions{finalHead: otherHead}},
		{name: "unverified-head.json", rows: rows[:1], options: buildTestFinalOptions{finalHeadError: true}},
		{name: "empty-selected.json", rows: rows[:1], unresolved: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			finalized := buildTestFinalizedResultWithOptions(t, test.rows, test.options)
			defer finalized.Release()
			value, err := Build(finalized, "0.1.0-test", test.unresolved)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			encoded = append(encoded, '\n')
			path := filepath.Join("testdata", "c18", test.name)
			if os.Getenv("C18_UPDATE_GOLDENS") == "1" {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, encoded, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(encoded, want) {
				t.Fatalf("generated report differs from golden %s\nwant: %s\n got: %s", path, want, encoded)
			}
			decoded, err := Decode(encoded)
			if err != nil {
				t.Fatalf("golden does not pass strict decoder: %v", err)
			}
			if !reflect.DeepEqual(decoded, value) {
				t.Fatal("strict decoder round-trip changed generated report")
			}
		})
	}
}

func TestBuildDeterministicAcrossSourceEnumerationOrder(t *testing.T) {
	rows := []buildTestRow{
		{commentID: "2", resolved: domain.KnownObservation(false), line: 7},
		{commentID: "10", resolved: domain.KnownObservation(false), line: 7},
		{commentID: "100", resolved: domain.NullObservation[bool](), line: 8},
	}
	forward := buildTestFinalizedResult(t, rows)
	defer forward.Release()
	reversedRows := append([]buildTestRow(nil), rows...)
	for left, right := 0, len(reversedRows)-1; left < right; left, right = left+1, right-1 {
		reversedRows[left], reversedRows[right] = reversedRows[right], reversedRows[left]
	}
	reversed := buildTestFinalizedResult(t, reversedRows)
	defer reversed.Release()

	first, err := Build(forward, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Build(reversed, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	firstJSON, err := Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	secondJSON, err := Marshal(second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstJSON, secondJSON) {
		t.Fatalf("equivalent source order produced different JSON\nfirst: %s\nsecond: %s", firstJSON, secondJSON)
	}
	for _, canary := range []string{
		"private-author-canary", "raw-patch-canary", "source-code-canary", "comment-body-canary",
		"reply-text-canary", "credential-canary", "cursor-canary", "arbitrary-upstream-error-canary",
	} {
		if strings.Contains(string(firstJSON), canary) {
			t.Fatalf("public report exposed privacy canary %q", canary)
		}
	}

	failureResult := buildTestFinalizedResultWithOptions(t, rows[:1], buildTestFinalOptions{
		restError: fmt.Errorf("credential-canary comment-body-canary reply-text-canary raw-patch-canary source-code-canary cursor-canary arbitrary-upstream-error-canary: %w",
			ports.NewReviewCollectionError(ports.CollectionFailureTransientTransport, "", false)),
	})
	defer failureResult.Release()
	failureReport, err := Build(failureResult, "0.1.0-test", false)
	if err != nil {
		t.Fatal(err)
	}
	failureJSON, err := Marshal(failureReport)
	if err != nil {
		t.Fatal(err)
	}
	for _, canary := range []string{
		"credential-canary", "comment-body-canary", "reply-text-canary", "raw-patch-canary",
		"source-code-canary", "cursor-canary", "arbitrary-upstream-error-canary",
	} {
		if bytes.Contains(failureJSON, []byte(canary)) {
			t.Fatalf("public report exposed upstream failure canary %q", canary)
		}
	}
}

func TestBuildRejectsReleasedInputAndDoesNotMutateSource(t *testing.T) {
	if _, err := Build(nil, "0.1.0-test", false); !errors.Is(err, ErrBuildNotReportable) {
		t.Fatalf("nil result Build() error = %v, want ErrBuildNotReportable", err)
	}
	if _, err := Build(&app.FinalizedResult{}, "0.1.0-test", false); !errors.Is(err, ErrBuildNotReportable) {
		t.Fatalf("zero value result Build() error = %v, want ErrBuildNotReportable", err)
	}
	finalized := buildTestFinalizedResult(t, []buildTestRow{{commentID: "9", resolved: domain.KnownObservation(false), line: 7}})
	before, ok := finalized.RecordAt(0)
	if !ok {
		t.Fatal("source record is missing")
	}
	beforeReview := before.Review()
	if _, err := Build(finalized, "0.1.0-test", false); err != nil {
		t.Fatal(err)
	}
	after, ok := finalized.RecordAt(0)
	if !ok || !reflect.DeepEqual(beforeReview, after.Review()) {
		t.Fatal("Build mutated the finalized source record")
	}
	finalized.Release()
	if _, err := Build(finalized, "0.1.0-test", false); !errors.Is(err, ErrBuildNotReportable) {
		t.Fatalf("released result Build() error = %v, want ErrBuildNotReportable", err)
	}
}

func commentIDs(records []Record) []string {
	result := make([]string, len(records))
	for index := range records {
		if records[index].CommentID.Known {
			result[index] = records[index].CommentID.Value
		}
	}
	return result
}

type buildTestRow struct {
	commentID               string
	restAuthorOverride      string
	graphAuthorOverride     string
	replyAuthorConflict     bool
	replyChronologyConflict bool
	replyIdentityConflict   bool
	resolved                domain.Observation[bool]
	line                    int64
	anchorPath              *domain.RepoPath
	diffHunk                *domain.Observation[string]
	anchorOverride          *ports.ReviewCommentAnchor
	threadAnchor            *buildTestThreadAnchorFixture
	hasAuthorReply          bool
	hasUnknownAuthorReply   bool
	nestedCoverage          ports.EnumerationCoverage
	evidence                *buildTestStructuralFixture
	sourcePresence          buildTestSourcePresence
	omitRESTID              bool
	omitRESTNodeID          bool
	omitGraphThread         bool
	omitGraphNode           bool
	omitGraphDBID           bool
	graphDBIDErrorAffected  bool
	graphDBIDOverride       string
}

type buildTestThreadAnchorFixture struct {
	path              domain.Observation[domain.RepoPath]
	subjectType       domain.Observation[string]
	diffSide          domain.Observation[string]
	startDiffSide     domain.Observation[string]
	originalLine      domain.Observation[int64]
	originalStartLine domain.Observation[int64]
}

type buildTestSourcePresence uint8

const (
	buildTestMatched buildTestSourcePresence = iota
	buildTestRESTOnly
	buildTestGraphQLOnly
	buildTestOrphanThread
)

type buildTestStructuralFixture struct {
	original          domain.SHA
	headSHA           domain.SHA
	path              domain.RepoPath
	old               []byte
	head              []byte
	patch             string
	additions         int64
	deletions         int64
	changes           int64
	status            ports.ComparisonFileStatus
	fileListCoverage  ports.ComparisonFileListCoverage
	comparisonRows    []ports.ComparisonFileObservation
	comparisonRowsSet bool
	comparison        *buildTestComparisonMetadata
	comparisonFailure ports.ComparisonFailureKind
	fileVersions      []buildTestFileVersionFixture
	fileVersionsSet   bool
}

type buildTestComparisonMetadata struct {
	returnedBase domain.Observation[domain.SHA]
	mergeBase    domain.Observation[domain.SHA]
	status       domain.Observation[ports.ComparisonProviderStatus]
	ahead        domain.Observation[int64]
	behind       domain.Observation[int64]
	relationship ports.VerifiedRelationship
	filePresence domain.Observation[ports.ComparisonFileListPresence]
}

type buildTestFileVersionFixture struct {
	commit         domain.SHA
	path           domain.RepoPath
	content        []byte
	identityState  ports.FileIdentityState
	contentState   ports.FileContentState
	failure        ports.BlobFailureKind
	withoutVersion bool
	limitations    []ports.BlobFailureKind
	observations   buildTestFileVersionObservations
}

type buildTestFileVersionObservations struct {
	returnedCommit  domain.Observation[domain.SHA]
	rootTree        domain.Observation[domain.SHA]
	terminal        domain.Observation[ports.FileTreeEntry]
	expectedBlob    domain.Observation[domain.SHA]
	returnedBlob    domain.Observation[domain.SHA]
	verifiedBlob    domain.Observation[domain.SHA]
	reportedSize    domain.Observation[int64]
	decodedSize     domain.Observation[int64]
	lineCount       domain.Observation[int64]
	trailingNewline domain.Observation[bool]
}

func buildTestFinalizedResult(t testing.TB, rows []buildTestRow) *app.FinalizedResult {
	return buildTestFinalizedResultWithOptions(t, rows, buildTestFinalOptions{})
}

type buildTestFinalOptions struct {
	finalHead               domain.SHA
	finalHeadError          bool
	partialCollections      bool
	restError               error
	graphQLError            error
	restIssues              []ports.CollectionIssue
	graphQLIssues           []ports.CollectionIssue
	missingAuthor           bool
	captureOffset           time.Duration
	admissionLimit          int64
	rejectAdmissionSize     int64
	rejectAdmissionSizes    []int64
	allowNonreportable      bool
	attemptHeads            []domain.SHA
	finalHeads              []domain.SHA
	finalHeadFailures       []ports.AcquisitionFailureKind
	finalVisibilityFailures []ports.AcquisitionFailureKind
	initialFailures         []ports.AcquisitionFailureKind
	allowRestart            bool
	attemptResolved         []domain.Observation[bool]
	extraEvidence           []*buildTestStructuralFixture
}

func buildTestFinalizedResultWithOptions(t testing.TB, rows []buildTestRow, options buildTestFinalOptions) *app.FinalizedResult {
	return buildTestExecutionWithOptions(t, rows, options).finalized
}

type buildTestExecution struct {
	finalized   *app.FinalizedResult
	budget      *buildTestInvocation
	admission   *buildTestAdmission
	finalSource *buildTestFinalSource
}

func buildTestExecutionWithOptions(t testing.TB, rows []buildTestRow, options buildTestFinalOptions) *buildTestExecution {
	t.Helper()
	base := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC).Add(options.captureOffset)
	target, err := domain.NewTarget("owner", "repo", 17)
	if err != nil {
		t.Fatal(err)
	}
	head, err := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		t.Fatal(err)
	}
	attemptHeads := append([]domain.SHA(nil), options.attemptHeads...)
	if len(attemptHeads) == 0 {
		attemptHeads = []domain.SHA{head}
	}
	if len(attemptHeads) > 2 {
		t.Fatal("test fixture cannot exceed the coordinator's two-attempt contract")
	}
	for _, attemptHead := range attemptHeads {
		if !attemptHead.Valid() {
			t.Fatal("test fixture contains an invalid attempt head")
		}
	}
	publicRepository, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := ports.NewAuthorLogin("owner")
	if err != nil {
		t.Fatal(err)
	}
	prAuthor := owner
	if options.missingAuthor {
		prAuthor = ports.UnknownAuthorLogin()
	}
	identities := make([]ports.PRIdentity, len(attemptHeads))
	for index, attemptHead := range attemptHeads {
		initialPR, err := ports.NewPRObservation(target, ports.PRStateOpen, prAuthor, attemptHead,
			base.Add(time.Duration(index)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		identities[index], err = ports.NewPRIdentity(publicRepository, initialPR)
		if err != nil {
			t.Fatal(err)
		}
	}
	identity := identities[0]
	reviewer, err := ports.NewAuthorLogin("private-author-canary")
	if err != nil {
		t.Fatal(err)
	}
	path, err := domain.NewRepoPath("src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	commentRows := make([]ports.ReviewCommentObservation, 0, len(rows))
	threadRows := make([]ports.ReviewThreadObservation, 0, len(rows))
	graphComments := make([]ports.ReviewThreadCommentObservation, 0, len(rows)*2)
	nestedRows := make([]ports.EnumerationCoverage, 0, len(rows))
	completeNested, incompleteNested := int64(0), int64(0)
	graphRootCount := int64(0)
	for index, row := range rows {
		anchorPath := path
		if row.anchorPath != nil {
			anchorPath = *row.anchorPath
		}
		rootNodeID := "COMMENT_NODE_" + row.commentID
		threadID := "THREAD_" + row.commentID
		line := row.line
		anchorRange, err := domain.NewLineRange(int(line), int(line))
		if err != nil {
			t.Fatal(err)
		}
		originalCommit := domain.MissingObservation[domain.SHA]()
		diffHunk := "raw-patch-canary\nsource-code-canary"
		if row.evidence != nil {
			originalCommit = domain.KnownObservation(row.evidence.original)
			diffHunk = row.evidence.patch
		}
		diffHunkObservation := domain.KnownObservation(diffHunk)
		if row.diffHunk != nil {
			diffHunkObservation = *row.diffHunk
		}
		restID := domain.KnownObservation(row.commentID)
		if row.omitRESTID {
			restID = domain.UnknownObservation[string]()
		}
		restNodeID := domain.KnownObservation(rootNodeID)
		if row.omitRESTNodeID {
			restNodeID = domain.UnknownObservation[string]()
		}
		restAuthor := reviewer
		if row.restAuthorOverride != "" {
			restAuthor, err = ports.NewAuthorLogin(row.restAuthorOverride)
			if err != nil {
				t.Fatal(err)
			}
		}
		graphAuthor := reviewer
		if row.graphAuthorOverride != "" {
			graphAuthor, err = ports.NewAuthorLogin(row.graphAuthorOverride)
			if err != nil {
				t.Fatal(err)
			}
		}
		restRow := ports.ReviewCommentObservation{
			RESTID:    restID,
			NodeID:    restNodeID,
			Relation:  ports.ReviewCommentRelationRoot,
			Author:    domain.KnownObservation(restAuthor),
			CreatedAt: domain.KnownObservation(base.Add(time.Duration(index+1) * time.Minute)),
			Anchor: ports.ReviewCommentAnchor{Fields: domain.AnchorObservation{
				OriginalCommit:    originalCommit,
				CommentCommit:     domain.KnownObservation(head),
				Path:              domain.KnownObservation(anchorPath),
				Side:              domain.KnownObservation(domain.SideRight),
				StartSide:         domain.KnownObservation(domain.SideRight),
				Subject:           domain.KnownObservation(domain.SubjectLine),
				OriginalLine:      domain.KnownObservation(line),
				OriginalStartLine: domain.KnownObservation(line),
				Range:             domain.KnownObservation(anchorRange),
			}, DiffHunk: diffHunkObservation},
		}
		if row.anchorOverride != nil {
			restRow.Anchor = *row.anchorOverride
		}
		threadRow := ports.ReviewThreadObservation{
			NodeID:            domain.KnownObservation(threadID),
			Resolved:          row.resolved,
			Outdated:          domain.KnownObservation(false),
			Path:              domain.KnownObservation(anchorPath),
			SubjectType:       domain.KnownObservation("LINE"),
			DiffSide:          domain.KnownObservation("RIGHT"),
			StartDiffSide:     domain.KnownObservation("RIGHT"),
			OriginalLine:      domain.KnownObservation(line),
			OriginalStartLine: domain.KnownObservation(line),
		}
		if row.threadAnchor != nil {
			threadRow.Path = row.threadAnchor.path
			threadRow.SubjectType = row.threadAnchor.subjectType
			threadRow.DiffSide = row.threadAnchor.diffSide
			threadRow.StartDiffSide = row.threadAnchor.startDiffSide
			threadRow.OriginalLine = row.threadAnchor.originalLine
			threadRow.OriginalStartLine = row.threadAnchor.originalStartLine
		}
		graphRoot := ports.ReviewThreadCommentObservation{
			ThreadID:      domain.KnownObservation(threadID),
			NodeID:        domain.KnownObservation(rootNodeID),
			DatabaseID:    domain.KnownObservation(row.commentID),
			Author:        domain.KnownObservation(graphAuthor),
			CreatedAt:     domain.KnownObservation(base.Add(time.Duration(index+1) * time.Minute)),
			ReplyToNodeID: domain.NullObservation[string](),
		}
		if row.omitGraphThread {
			threadRow.NodeID = domain.UnknownObservation[string]()
			graphRoot.ThreadID = domain.UnknownObservation[string]()
		}
		if row.omitGraphNode {
			graphRoot.NodeID = domain.UnknownObservation[string]()
		}
		if row.omitGraphDBID {
			graphRoot.DatabaseID = domain.UnknownObservation[string]()
		}
		if row.graphDBIDErrorAffected {
			graphRoot.DatabaseID = domain.ErrorAffectedObservation[string]()
		}
		if row.graphDBIDOverride != "" {
			graphRoot.DatabaseID = domain.KnownObservation(row.graphDBIDOverride)
		}
		if row.sourcePresence != buildTestGraphQLOnly && row.sourcePresence != buildTestOrphanThread {
			commentRows = append(commentRows, restRow)
		}
		if row.sourcePresence != buildTestRESTOnly {
			threadRows = append(threadRows, threadRow)
			if row.sourcePresence != buildTestOrphanThread {
				graphComments = append(graphComments, graphRoot)
				graphRootCount++
			}
		}
		if row.hasAuthorReply {
			if row.sourcePresence != buildTestRESTOnly && row.sourcePresence != buildTestOrphanThread {
				reply := ports.ReviewThreadCommentObservation{
					ThreadID:      domain.KnownObservation(threadID),
					NodeID:        domain.KnownObservation("REPLY_NODE_" + rootNodeID),
					DatabaseID:    domain.KnownObservation("9" + row.commentID),
					Author:        domain.KnownObservation(owner),
					CreatedAt:     domain.KnownObservation(base.Add(time.Duration(index+1)*time.Minute + time.Second)),
					ReplyToNodeID: domain.KnownObservation(rootNodeID),
				}
				graphComments = append(graphComments, reply)
				if row.replyAuthorConflict || row.replyChronologyConflict || row.replyIdentityConflict {
					conflict := reply
					switch {
					case row.replyAuthorConflict:
						conflict.Author = domain.KnownObservation(reviewer)
					case row.replyChronologyConflict:
						conflict.CreatedAt = domain.KnownObservation(conflict.CreatedAt.Value.Add(time.Second))
					case row.replyIdentityConflict:
						conflict.DatabaseID = domain.KnownObservation("8" + row.commentID)
					}
					graphComments = append(graphComments, conflict)
				}
			}
		}
		if row.hasUnknownAuthorReply {
			if row.sourcePresence != buildTestRESTOnly && row.sourcePresence != buildTestOrphanThread {
				graphComments = append(graphComments, ports.ReviewThreadCommentObservation{
					ThreadID:      domain.KnownObservation(threadID),
					NodeID:        domain.KnownObservation("UNKNOWN_REPLY_NODE_" + rootNodeID),
					DatabaseID:    domain.KnownObservation("8" + row.commentID),
					Author:        domain.KnownObservation(owner),
					CreatedAt:     domain.KnownObservation(base.Add(time.Duration(index+1)*time.Minute + 2*time.Second)),
					ReplyToNodeID: domain.ErrorAffectedObservation[string](),
				})
			}
		}
		nestedCoverage := row.nestedCoverage
		if nestedCoverage == ports.EnumerationCoverageUnknown {
			nestedCoverage = ports.EnumerationCoverageComplete
		}
		if row.sourcePresence != buildTestRESTOnly {
			nestedRows = append(nestedRows, nestedCoverage)
			if nestedCoverage == ports.EnumerationCoverageComplete {
				completeNested++
			} else {
				incompleteNested++
			}
		}
	}
	provenance := ports.ReviewCollectionProvenance{
		Identity: identity, PinnedHead: domain.KnownObservation(head), PinnedObservedAt: base,
		CaptureStartedAt: base.Add(time.Second), CaptureFinishedAt: base.Add(2 * time.Second),
	}
	commentsCoverage := ports.CollectionCoverageComplete
	threadsCoverage := ports.CollectionCoverageComplete
	outerCoverage := ports.EnumerationCoverageComplete
	if options.partialCollections {
		commentsCoverage = ports.CollectionCoveragePartial
		threadsCoverage = ports.CollectionCoveragePartial
		outerCoverage = ports.EnumerationCoveragePartial
	}
	comments := &buildTestCommentsView{
		retained: true, provenance: provenance, coverage: commentsCoverage,
		issues: options.restIssues,
		counts: ports.ReviewCommentCounts{
			AdmissionTracked: true, RawCommentObservations: int64(len(commentRows)), AdmittedCommentObservations: int64(len(commentRows)),
			NormalizedObservations: int64(len(commentRows)), UsableObservations: int64(len(commentRows)),
			KnownRoots: int64(len(commentRows)), RetainedObservations: int64(len(commentRows)),
		}, items: commentRows,
	}
	threads := &buildTestThreadsView{
		retained: true, provenance: provenance, coverage: threadsCoverage,
		outerCoverage: outerCoverage, issues: options.graphQLIssues,
		counts: ports.ReviewThreadCounts{
			ThreadAdmissionTracked: true, RawThreadObservations: int64(len(threadRows)), AdmittedThreadObservations: int64(len(threadRows)),
			NormalizedThreadObservations: int64(len(threadRows)), UsableThreadObservations: int64(len(threadRows)),
			RetainedThreadObservations: int64(len(threadRows)), AdmissionTracked: true,
			RawCommentObservations: int64(len(graphComments)), AdmittedCommentObservations: int64(len(graphComments)),
			NormalizedObservations: int64(len(graphComments)), RetainedCommentObservations: int64(len(graphComments)),
			KnownRoots: graphRootCount,
		},
		threadRows: threadRows, comments: graphComments, nested: nestedRows,
		pr: []ports.PullRequestThreadObservation{{Page: 1, NodeID: domain.KnownObservation("PR_NODE"), HeadSHA: domain.KnownObservation(head)}},
	}
	threads.counts.CompleteNestedConnections = completeNested
	threads.counts.IncompleteNestedConnections = incompleteNested
	budget := &buildTestInvocation{
		deadline: time.Date(2099, 12, 31, 23, 59, 59, 0, time.UTC), allowRestart: options.allowRestart,
		attemptResolved: append([]domain.Observation[bool](nil), options.attemptResolved...),
		comments:        ports.NewReviewCommentAdmission(), threads: ports.NewReviewThreadAdmission(),
	}
	admission := &buildTestAdmission{
		ledger:      &buildTestAdmissionLedger{limit: options.admissionLimit},
		rejectSize:  options.rejectAdmissionSize,
		rejectSizes: append([]int64(nil), options.rejectAdmissionSizes...),
	}
	var evidenceFixtures []*buildTestStructuralFixture
	seenEvidence := make(map[*buildTestStructuralFixture]bool)
	fixtures := append([]*buildTestStructuralFixture(nil), options.extraEvidence...)
	for _, row := range rows {
		if row.evidence != nil {
			fixtures = append(fixtures, row.evidence)
		}
	}
	for _, fixture := range fixtures {
		if fixture != nil && !seenEvidence[fixture] {
			fixtureCopy := *fixture
			if !fixtureCopy.headSHA.Valid() {
				fixtureCopy.headSHA = identity.HeadSHA()
			}
			seenEvidence[fixture] = true
			evidenceFixtures = append(evidenceFixtures, &fixtureCopy)
		}
	}
	clock := &buildTestClock{now: base}
	finalHeads := append([]domain.SHA(nil), options.finalHeads...)
	if len(finalHeads) == 0 {
		firstFinalHead := head
		if options.finalHead.Valid() {
			firstFinalHead = options.finalHead
		}
		finalHeads = []domain.SHA{firstFinalHead}
		if len(attemptHeads) > 1 {
			finalHeads = append(finalHeads, attemptHeads[1:]...)
		}
	}
	if len(finalHeads) > 2 {
		t.Fatal("test fixture cannot exceed two final-head reads")
	}
	finalPRs := make([]ports.PRObservation, len(finalHeads))
	for index, finalHead := range finalHeads {
		if !finalHead.Valid() {
			t.Fatal("test fixture contains an invalid final head")
		}
		finalPRs[index], err = ports.NewPRObservation(target, ports.PRStateOpen, prAuthor, finalHead,
			base.Add(30*time.Second+time.Duration(index)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
	}
	finalSource := &buildTestFinalSource{t: t, target: target, repository: publicRepository, observations: finalPRs, budget: budget,
		headFailures: options.finalHeadFailures, visibilityFailures: options.finalVisibilityFailures,
		legacyHeadError: options.finalHeadError}
	dependencies := app.ConsistencyDependencies{
		Inspect: app.InspectDependencies{
			PRSource:       buildTestPRSource{t: t, identities: identities, failures: options.initialFailures, budget: budget},
			ReviewComments: buildTestCommentsSource{t: t, target: target, view: comments, budget: budget, failure: options.restError},
			ReviewThreads:  buildTestThreadsSource{t: t, target: target, view: threads, budget: budget, failure: options.graphQLError},
			Comparisons:    buildTestComparisonSource{t: t, budget: budget, repository: publicRepository, fixtures: evidenceFixtures},
			Blobs:          buildTestBlobSource{t: t, budget: budget, repository: publicRepository, fixtures: evidenceFixtures},
			Admission:      admission,
			Invocation:     budget, Clock: clock,
		},
		FinalSource: finalSource,
	}
	coordinator, err := app.NewConsistencyCoordinator(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := coordinator.Inspect(context.Background(), target)
	if !result.Reportable() && !options.allowNonreportable {
		t.Fatalf("synthetic coordinator result is not reportable: outcome=%v finalization=%v diagnostics=%#v",
			result.Outcome(), result.Finalization(), result.Diagnostics())
	}
	return &buildTestExecution{finalized: result, budget: budget, admission: admission, finalSource: finalSource}
}

type buildTestPRSource struct {
	t          testing.TB
	identities []ports.PRIdentity
	failures   []ports.AcquisitionFailureKind
	budget     *buildTestInvocation
}

func (source buildTestPRSource) GetPR(_ context.Context, target domain.Target) (ports.PRIdentity, error) {
	source.budget.request()
	source.budget.request()
	index := source.budget.AttemptIndex()
	if index >= len(source.identities) {
		source.t.Errorf("PR identity requested for an unconfigured attempt")
		return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	if index < len(source.failures) && source.failures[index] != "" {
		return ports.PRIdentity{}, ports.NewAcquisitionError(source.failures[index])
	}
	identity := source.identities[index]
	if !target.Valid() || !identity.Target().SameRepository(target) || identity.Target().PRNumber() != target.PRNumber() {
		source.t.Errorf("PR fixture received unexpected target identity")
		return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	return identity, nil
}

type buildTestFinalSource struct {
	t                  testing.TB
	target             domain.Target
	repository         ports.PublicRepositoryIdentity
	observations       []ports.PRObservation
	budget             *buildTestInvocation
	headFailures       []ports.AcquisitionFailureKind
	visibilityFailures []ports.AcquisitionFailureKind
	legacyHeadError    bool
	headCalls          atomic.Int32
	visibilityCalls    atomic.Int32
}

func (source *buildTestFinalSource) GetFinalPR(_ context.Context, target domain.Target) (ports.PRObservation, error) {
	source.budget.request()
	if !target.Valid() || !source.target.Valid() || !target.SameRepository(source.target) ||
		target.PRNumber() != source.target.PRNumber() {
		source.t.Errorf("final PR fixture received unexpected target identity")
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	index := int(source.headCalls.Add(1) - 1)
	if index < len(source.headFailures) && source.headFailures[index] != "" {
		return ports.PRObservation{}, ports.NewAcquisitionError(source.headFailures[index])
	}
	if source.legacyHeadError && index == 0 {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureTransientTransport)
	}
	if index >= len(source.observations) {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidResponse)
	}
	return source.observations[index], nil
}
func (source *buildTestFinalSource) GetFinalRepository(_ context.Context, target domain.Target) (ports.PublicRepositoryIdentity, error) {
	source.budget.request()
	if !target.Valid() || !source.target.Valid() || !target.SameRepository(source.target) ||
		target.PRNumber() != source.target.PRNumber() {
		source.t.Errorf("final repository fixture received unexpected target identity")
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailurePullRequestIdentity)
	}
	index := int(source.visibilityCalls.Add(1) - 1)
	if index < len(source.visibilityFailures) && source.visibilityFailures[index] != "" {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(source.visibilityFailures[index])
	}
	return source.repository, nil
}

type buildTestCommentsSource struct {
	t       testing.TB
	target  domain.Target
	view    *buildTestCommentsView
	budget  *buildTestInvocation
	failure error
}

func (source buildTestCommentsSource) ListReviewComments(ctx context.Context, identity ports.PRIdentity) (ports.ReviewCommentsView, error) {
	return source.ListReviewCommentsWithAdmission(ctx, identity, source.budget.ReviewCommentAdmission())
}
func (source buildTestCommentsSource) ListReviewCommentsWithAdmission(_ context.Context, identity ports.PRIdentity,
	admission ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
	source.budget.request()
	if !buildTestIdentityMatchesTarget(identity, source.target) {
		source.t.Errorf("REST comments fixture received unexpected PR identity")
		return nil, ports.NewReviewCollectionError(ports.CollectionFailureInvalidIdentity, "", true)
	}
	if source.failure != nil {
		return nil, source.failure
	}
	for range source.view.items {
		if admission.Admit() != ports.ReviewCommentAdmissionAdmitted {
			return source.view.cloneForAttempt(identity, source.budget),
				ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
	}
	return source.view.cloneForAttempt(identity, source.budget), nil
}

type buildTestThreadsSource struct {
	t       testing.TB
	target  domain.Target
	view    *buildTestThreadsView
	budget  *buildTestInvocation
	failure error
}

func (source buildTestThreadsSource) ListReviewThreads(ctx context.Context, identity ports.PRIdentity) (ports.ReviewThreadsView, error) {
	return source.ListReviewThreadsWithAdmissions(ctx, identity, source.budget.ReviewThreadAdmission(), source.budget.ReviewCommentAdmission())
}
func (source buildTestThreadsSource) ListReviewThreadsWithAdmission(ctx context.Context, identity ports.PRIdentity,
	comments ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
	return source.ListReviewThreadsWithAdmissions(ctx, identity, source.budget.ReviewThreadAdmission(), comments)
}
func (source buildTestThreadsSource) ListReviewThreadsWithAdmissions(_ context.Context, identity ports.PRIdentity,
	threads ports.ReviewThreadAdmission, comments ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
	source.budget.request()
	if !buildTestIdentityMatchesTarget(identity, source.target) {
		source.t.Errorf("GraphQL threads fixture received unexpected PR identity")
		return nil, ports.NewReviewCollectionError(ports.CollectionFailureInvalidIdentity, "", true)
	}
	if source.failure != nil {
		return nil, source.failure
	}
	for range source.view.threadRows {
		if threads.Admit() != ports.ReviewThreadAdmissionAdmitted {
			return source.view.cloneForAttempt(identity, source.budget),
				ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
	}
	for range source.view.comments {
		if comments.Admit() != ports.ReviewCommentAdmissionAdmitted {
			return source.view.cloneForAttempt(identity, source.budget), ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
	}
	return source.view.cloneForAttempt(identity, source.budget), nil
}

type buildTestComparisonSource struct {
	t          testing.TB
	budget     *buildTestInvocation
	repository ports.PublicRepositoryIdentity
	fixtures   []*buildTestStructuralFixture
}

func (source buildTestComparisonSource) Compare(_ context.Context, repository ports.PublicRepositoryIdentity,
	original, head domain.SHA) (ports.ComparisonView, error) {
	source.budget.request()
	if !sameBuildTestRepository(source.repository, repository) {
		source.t.Errorf("comparison fixture received unexpected repository identity")
		return nil, ports.NewComparisonError(ports.ComparisonFailureInvalidIdentity)
	}
	for _, fixture := range source.fixtures {
		if fixture.original != original || fixture.headSHA != head {
			continue
		}
		if fixture.comparisonFailure != "" {
			return nil, ports.NewComparisonError(fixture.comparisonFailure)
		}
		metadata := fixture.comparisonMetadata()
		view := &buildTestComparisonView{
			repository: repository, original: original, head: head,
			metadata: metadata, coverage: fixture.comparisonCoverage(), rows: fixture.comparisonRowsForTest(),
			onRelease: &source.budget.comparisonReleases,
		}
		view.retained.Store(true)
		source.budget.comparisonViews.Add(1)
		return view, nil
	}
	source.t.Errorf("no comparison fixture for requested immutable pair")
	return nil, ports.NewComparisonError(ports.ComparisonFailureInvalidResponse)
}

type buildTestComparisonView struct {
	ports.ComparisonView
	repository ports.PublicRepositoryIdentity
	original   domain.SHA
	head       domain.SHA
	metadata   buildTestComparisonMetadata
	coverage   ports.ComparisonFileListCoverage
	rows       []ports.ComparisonFileObservation
	retained   atomic.Bool
	onRelease  *atomic.Int64
}

func (view *buildTestComparisonView) Retained() bool { return view.retained.Load() }
func (view *buildTestComparisonView) Repository() ports.PublicRepositoryIdentity {
	return view.repository
}
func (view *buildTestComparisonView) RequestedOriginal() domain.SHA { return view.original }
func (view *buildTestComparisonView) RequestedHead() domain.SHA     { return view.head }
func (view *buildTestComparisonView) ReturnedBase() domain.Observation[domain.SHA] {
	return view.metadata.returnedBase
}
func (view *buildTestComparisonView) MergeBase() domain.Observation[domain.SHA] {
	return view.metadata.mergeBase
}
func (view *buildTestComparisonView) ProviderStatus() domain.Observation[ports.ComparisonProviderStatus] {
	return view.metadata.status
}
func (view *buildTestComparisonView) AheadBy() domain.Observation[int64] { return view.metadata.ahead }
func (view *buildTestComparisonView) BehindBy() domain.Observation[int64] {
	return view.metadata.behind
}
func (view *buildTestComparisonView) Relationship() ports.VerifiedRelationship {
	return view.metadata.relationship
}
func (view *buildTestComparisonView) FileListObservation() domain.Observation[ports.ComparisonFileListPresence] {
	return view.metadata.filePresence
}
func (view *buildTestComparisonView) FileListCoverage() ports.ComparisonFileListCoverage {
	return view.coverage
}
func (view *buildTestComparisonView) Counts() ports.ComparisonFileCounts {
	count := int64(len(view.rows))
	return ports.ComparisonFileCounts{Examined: count, Retained: count}
}
func (view *buildTestComparisonView) Issues() []ports.ComparisonIssue { return nil }
func (view *buildTestComparisonView) FileCount() int                  { return len(view.rows) }
func (view *buildTestComparisonView) FileAt(index int) (ports.ComparisonFileObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.rows) {
		return ports.ComparisonFileObservation{}, false
	}
	return view.rows[index], true
}
func (view *buildTestComparisonView) Release() {
	if view != nil && view.retained.Swap(false) && view.onRelease != nil {
		view.onRelease.Add(1)
	}
}

type buildTestBlobSource struct {
	t          testing.TB
	budget     *buildTestInvocation
	repository ports.PublicRepositoryIdentity
	fixtures   []*buildTestStructuralFixture
}

func (source buildTestBlobSource) ReadFile(_ context.Context, repository ports.PublicRepositoryIdentity,
	commit domain.SHA, path domain.RepoPath) (ports.FileVersion, error) {
	source.budget.request()
	if !sameBuildTestRepository(source.repository, repository) {
		source.t.Errorf("blob fixture received unexpected repository identity")
		return nil, ports.NewBlobError(ports.BlobFailureInvalidInput)
	}
	for _, fixture := range source.fixtures {
		for _, versionFixture := range fixture.fileVersionsForTest() {
			if versionFixture.commit != commit || versionFixture.path != path {
				continue
			}
			if versionFixture.withoutVersion {
				failure := versionFixture.failure
				if failure == "" {
					failure = ports.BlobFailureSource
				}
				return nil, ports.NewBlobError(failure)
			}
			version := newBuildTestFileVersion(repository, versionFixture, &source.budget.fileVersionReleases)
			source.budget.fileVersions.Add(1)
			if versionFixture.failure != "" {
				return version, ports.NewBlobError(versionFixture.failure)
			}
			return version, nil
		}
	}
	source.t.Errorf("no immutable file-version fixture for requested commit and path")
	return nil, ports.NewBlobError(ports.BlobFailureInvalidMetadata)
}

type buildTestFileVersion struct {
	ports.FileVersion
	repository ports.PublicRepositoryIdentity
	fixture    buildTestFileVersionFixture
	retained   atomic.Bool
	onRelease  *atomic.Int64
}

func newBuildTestFileVersion(repository ports.PublicRepositoryIdentity,
	fixture buildTestFileVersionFixture, onRelease *atomic.Int64) *buildTestFileVersion {
	fixture.content = append([]byte(nil), fixture.content...)
	fixture.limitations = append([]ports.BlobFailureKind(nil), fixture.limitations...)
	version := &buildTestFileVersion{repository: repository, fixture: fixture, onRelease: onRelease}
	version.retained.Store(true)
	return version
}

func testGitBlobSHA(content []byte) domain.SHA {
	hash := sha1.New()
	_, _ = hash.Write([]byte("blob " + strconv.Itoa(len(content)) + "\x00"))
	_, _ = hash.Write(content)
	value, _ := domain.ParseSHA(hex.EncodeToString(hash.Sum(nil)))
	return value
}

func (version *buildTestFileVersion) Retained() bool { return version.retained.Load() }
func (version *buildTestFileVersion) Repository() ports.PublicRepositoryIdentity {
	return version.repository
}
func (version *buildTestFileVersion) RequestedCommit() domain.SHA    { return version.fixture.commit }
func (version *buildTestFileVersion) RequestedPath() domain.RepoPath { return version.fixture.path }
func (version *buildTestFileVersion) IdentityState() ports.FileIdentityState {
	return version.fixture.identityState
}
func (version *buildTestFileVersion) ReturnedCommitSHA() domain.Observation[domain.SHA] {
	return version.fixture.observations.returnedCommit
}
func (version *buildTestFileVersion) RootTreeSHA() domain.Observation[domain.SHA] {
	return version.fixture.observations.rootTree
}
func (version *buildTestFileVersion) TraversalCount() int { return 0 }
func (version *buildTestFileVersion) TraversalAt(int) (ports.FileTreeTraversalObservation, bool) {
	return ports.FileTreeTraversalObservation{}, false
}
func (version *buildTestFileVersion) TerminalEntry() domain.Observation[ports.FileTreeEntry] {
	return version.fixture.observations.terminal
}
func (version *buildTestFileVersion) ExpectedBlobSHA() domain.Observation[domain.SHA] {
	return version.fixture.observations.expectedBlob
}
func (version *buildTestFileVersion) ReturnedBlobSHA() domain.Observation[domain.SHA] {
	return version.fixture.observations.returnedBlob
}
func (version *buildTestFileVersion) VerifiedBlobSHA() domain.Observation[domain.SHA] {
	return version.fixture.observations.verifiedBlob
}
func (version *buildTestFileVersion) ReportedSize() domain.Observation[int64] {
	return version.fixture.observations.reportedSize
}
func (version *buildTestFileVersion) DecodedSize() domain.Observation[int64] {
	return version.fixture.observations.decodedSize
}
func (version *buildTestFileVersion) ContentState() ports.FileContentState {
	return version.fixture.contentState
}
func (version *buildTestFileVersion) LineCount() domain.Observation[int64] {
	return version.fixture.observations.lineCount
}
func (version *buildTestFileVersion) TrailingNewline() domain.Observation[bool] {
	return version.fixture.observations.trailingNewline
}
func (version *buildTestFileVersion) Limitations() []ports.BlobFailureKind {
	return append([]ports.BlobFailureKind(nil), version.fixture.limitations...)
}
func (version *buildTestFileVersion) Provenance() ports.BlobProvenance {
	return ports.BlobProvenance{Provider: ports.BlobProviderGitHub, CommitSource: ports.BlobEndpointGitCommit,
		TreeSource: ports.BlobEndpointGitTree, ContentSource: ports.BlobEndpointGitBlob}
}
func (version *buildTestFileVersion) ContentCopy() ([]byte, bool) {
	if !version.Retained() {
		return nil, false
	}
	return append([]byte(nil), version.fixture.content...), true
}
func (version *buildTestFileVersion) Release() {
	if version != nil && version.retained.Swap(false) && version.onRelease != nil {
		version.onRelease.Add(1)
	}
}

func buildTestIdentityMatchesTarget(identity ports.PRIdentity, target domain.Target) bool {
	return identity.Valid() && identity.Visibility() == ports.VisibilityPublic && target.Valid() &&
		identity.Target().SameRepository(target) && identity.Target().PRNumber() == target.PRNumber()
}

func sameBuildTestRepository(left, right ports.PublicRepositoryIdentity) bool {
	return left.Valid() && right.Valid() && left.Visibility() == right.Visibility() &&
		left.Target().SameRepository(right.Target()) && left.Target().PRNumber() == right.Target().PRNumber()
}

func (fixture *buildTestStructuralFixture) comparisonRowsForTest() []ports.ComparisonFileObservation {
	if fixture.comparisonRowsSet {
		return append([]ports.ComparisonFileObservation(nil), fixture.comparisonRows...)
	}
	status := fixture.status
	if status == ports.ComparisonFileStatusUnknown {
		status = ports.ComparisonFileStatusModified
	}
	headBlob := testGitBlobSHA(fixture.head)
	return []ports.ComparisonFileObservation{{
		Filename:         domain.KnownObservation(fixture.path),
		PreviousFilename: domain.MissingObservation[domain.RepoPath](),
		Status:           domain.KnownObservation(status),
		Additions:        domain.KnownObservation(fixture.additions),
		Deletions:        domain.KnownObservation(fixture.deletions),
		Changes:          domain.KnownObservation(fixture.changes),
		Patch:            domain.KnownObservation(fixture.patch),
		BlobSHA:          domain.KnownObservation(headBlob),
	}}
}

func (fixture *buildTestStructuralFixture) comparisonMetadata() buildTestComparisonMetadata {
	if fixture.comparison != nil {
		return *fixture.comparison
	}
	if fixture.original == fixture.headSHA {
		return buildTestComparisonMetadata{
			returnedBase: domain.KnownObservation(fixture.original), mergeBase: domain.KnownObservation(fixture.original),
			status: domain.KnownObservation(ports.ComparisonStatusIdentical), ahead: domain.KnownObservation[int64](0),
			behind: domain.KnownObservation[int64](0), relationship: ports.VerifiedRelationshipIdentical,
			filePresence: domain.KnownObservation(ports.ComparisonFilesPresent),
		}
	}
	return buildTestComparisonMetadata{
		returnedBase: domain.KnownObservation(fixture.original), mergeBase: domain.KnownObservation(fixture.original),
		status: domain.KnownObservation(ports.ComparisonStatusAhead), ahead: domain.KnownObservation[int64](1),
		behind: domain.KnownObservation[int64](0), relationship: ports.VerifiedRelationshipAncestor,
		filePresence: domain.KnownObservation(ports.ComparisonFilesPresent),
	}
}

func (fixture *buildTestStructuralFixture) comparisonCoverage() ports.ComparisonFileListCoverage {
	if fixture.fileListCoverage == ports.ComparisonFileListCoverageUnknown {
		return ports.ComparisonFileListNotTruncatedObserved
	}
	return fixture.fileListCoverage
}

func (fixture *buildTestStructuralFixture) fileVersionsForTest() []buildTestFileVersionFixture {
	if fixture.fileVersionsSet {
		return fixture.fileVersions
	}
	return []buildTestFileVersionFixture{
		newBuildTestRegularVersionFixture(fixture.original, fixture.path, fixture.old),
		newBuildTestRegularVersionFixture(fixture.headSHA, fixture.path, fixture.head),
	}
}

func newBuildTestRegularVersionFixture(commit domain.SHA, path domain.RepoPath, content []byte) buildTestFileVersionFixture {
	copyContent := append([]byte(nil), content...)
	blob := testGitBlobSHA(copyContent)
	tree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	segment := path.String()
	if slash := strings.LastIndexByte(segment, '/'); slash >= 0 {
		segment = segment[slash+1:]
	}
	lines := int64(strings.Count(string(copyContent), "\n"))
	if len(copyContent) > 0 && copyContent[len(copyContent)-1] != '\n' {
		lines++
	}
	return buildTestFileVersionFixture{
		commit: commit, path: path, content: copyContent,
		identityState: ports.FileIdentityRegularFile, contentState: ports.FileContentVerifiedSupportedText,
		observations: buildTestFileVersionObservations{
			returnedCommit: domain.KnownObservation(commit), rootTree: domain.KnownObservation(tree),
			terminal: domain.KnownObservation(ports.FileTreeEntry{PathSegment: segment, Mode: ports.GitFileModeRegular,
				Type: ports.GitObjectTypeBlob, ObjectSHA: blob}),
			expectedBlob: domain.KnownObservation(blob), returnedBlob: domain.KnownObservation(blob),
			verifiedBlob: domain.KnownObservation(blob), reportedSize: domain.KnownObservation(int64(len(copyContent))),
			decodedSize: domain.KnownObservation(int64(len(copyContent))), lineCount: domain.KnownObservation(lines),
			trailingNewline: domain.KnownObservation(len(copyContent) > 0 && copyContent[len(copyContent)-1] == '\n'),
		},
	}
}

type buildTestCommentsView struct {
	ports.ReviewCommentsView
	retained   bool
	onRelease  *atomic.Int64
	provenance ports.ReviewCollectionProvenance
	coverage   ports.CollectionCoverage
	counts     ports.ReviewCommentCounts
	items      []ports.ReviewCommentObservation
	issues     []ports.CollectionIssue
}

func (view *buildTestCommentsView) Retained() bool { return view.retained }
func (view *buildTestCommentsView) Provenance() ports.ReviewCollectionProvenance {
	return view.provenance
}
func (view *buildTestCommentsView) Coverage() ports.CollectionCoverage { return view.coverage }
func (view *buildTestCommentsView) Counts() ports.ReviewCommentCounts  { return view.counts }
func (view *buildTestCommentsView) Issues() []ports.CollectionIssue {
	return append([]ports.CollectionIssue(nil), view.issues...)
}
func (view *buildTestCommentsView) ObservationCount() int { return len(view.items) }
func (view *buildTestCommentsView) ObservationAt(index int) (ports.ReviewCommentObservation, bool) {
	if !view.retained || index < 0 || index >= len(view.items) {
		return ports.ReviewCommentObservation{}, false
	}
	return view.items[index], true
}
func (view *buildTestCommentsView) Release() {
	if view == nil || !view.retained {
		return
	}
	view.retained = false
	if view.onRelease != nil {
		view.onRelease.Add(1)
	}
}

func (view *buildTestCommentsView) cloneForAttempt(identity ports.PRIdentity, budget *buildTestInvocation) *buildTestCommentsView {
	clone := *view
	clone.retained = true
	clone.onRelease = &budget.commentReleases
	clone.items = append([]ports.ReviewCommentObservation(nil), view.items...)
	clone.issues = append([]ports.CollectionIssue(nil), view.issues...)
	clone.provenance.Identity = identity
	clone.provenance.PinnedHead = domain.KnownObservation(identity.HeadSHA())
	clone.provenance.PinnedObservedAt = identity.ObservedAt()
	shift := time.Duration(budget.AttemptIndex()) * time.Minute
	clone.provenance.CaptureStartedAt = clone.provenance.CaptureStartedAt.Add(shift)
	clone.provenance.CaptureFinishedAt = clone.provenance.CaptureFinishedAt.Add(shift)
	for index := range clone.items {
		clone.items[index].Anchor.Fields.CommentCommit = domain.KnownObservation(identity.HeadSHA())
	}
	budget.commentViews.Add(1)
	return &clone
}

type buildTestThreadsView struct {
	ports.ReviewThreadsView
	retained      bool
	onRelease     *atomic.Int64
	provenance    ports.ReviewCollectionProvenance
	coverage      ports.CollectionCoverage
	outerCoverage ports.EnumerationCoverage
	counts        ports.ReviewThreadCounts
	threadRows    []ports.ReviewThreadObservation
	comments      []ports.ReviewThreadCommentObservation
	nested        []ports.EnumerationCoverage
	pr            []ports.PullRequestThreadObservation
	issues        []ports.CollectionIssue
}

func (view *buildTestThreadsView) Retained() bool { return view.retained }
func (view *buildTestThreadsView) Provenance() ports.ReviewCollectionProvenance {
	return view.provenance
}
func (view *buildTestThreadsView) Coverage() ports.CollectionCoverage { return view.coverage }
func (view *buildTestThreadsView) OuterCoverage() ports.EnumerationCoverage {
	return view.outerCoverage
}
func (view *buildTestThreadsView) Counts() ports.ReviewThreadCounts { return view.counts }
func (view *buildTestThreadsView) Issues() []ports.CollectionIssue {
	return append([]ports.CollectionIssue(nil), view.issues...)
}
func (view *buildTestThreadsView) ThreadCount() int { return len(view.threadRows) }
func (view *buildTestThreadsView) ThreadAt(index int) (ports.ReviewThreadObservation, bool) {
	if !view.retained || index < 0 || index >= len(view.threadRows) {
		return ports.ReviewThreadObservation{}, false
	}
	return view.threadRows[index], true
}
func (view *buildTestThreadsView) NestedCoverage(index int) ports.EnumerationCoverage {
	if !view.retained || index < 0 || index >= len(view.nested) {
		return ports.EnumerationCoverageUnknown
	}
	return view.nested[index]
}
func (view *buildTestThreadsView) CommentCount() int { return len(view.comments) }
func (view *buildTestThreadsView) CommentAt(index int) (ports.ReviewThreadCommentObservation, bool) {
	if !view.retained || index < 0 || index >= len(view.comments) {
		return ports.ReviewThreadCommentObservation{}, false
	}
	return view.comments[index], true
}
func (view *buildTestThreadsView) PRObservationCount() int { return len(view.pr) }
func (view *buildTestThreadsView) PRObservationAt(index int) (ports.PullRequestThreadObservation, bool) {
	if !view.retained || index < 0 || index >= len(view.pr) {
		return ports.PullRequestThreadObservation{}, false
	}
	return view.pr[index], true
}
func (view *buildTestThreadsView) Release() {
	if view == nil || !view.retained {
		return
	}
	view.retained = false
	if view.onRelease != nil {
		view.onRelease.Add(1)
	}
}

func (view *buildTestThreadsView) cloneForAttempt(identity ports.PRIdentity, budget *buildTestInvocation) *buildTestThreadsView {
	clone := *view
	clone.retained = true
	clone.onRelease = &budget.threadReleases
	clone.threadRows = append([]ports.ReviewThreadObservation(nil), view.threadRows...)
	clone.comments = append([]ports.ReviewThreadCommentObservation(nil), view.comments...)
	clone.nested = append([]ports.EnumerationCoverage(nil), view.nested...)
	clone.pr = append([]ports.PullRequestThreadObservation(nil), view.pr...)
	clone.issues = append([]ports.CollectionIssue(nil), view.issues...)
	clone.provenance.Identity = identity
	clone.provenance.PinnedHead = domain.KnownObservation(identity.HeadSHA())
	clone.provenance.PinnedObservedAt = identity.ObservedAt()
	shift := time.Duration(budget.AttemptIndex()) * time.Minute
	clone.provenance.CaptureStartedAt = clone.provenance.CaptureStartedAt.Add(shift)
	clone.provenance.CaptureFinishedAt = clone.provenance.CaptureFinishedAt.Add(shift)
	for index := range clone.pr {
		clone.pr[index].HeadSHA = domain.KnownObservation(identity.HeadSHA())
	}
	if resolution, ok := attemptResolution(budget); ok {
		for index := range clone.threadRows {
			clone.threadRows[index].Resolved = resolution
		}
	}
	budget.threadViews.Add(1)
	return &clone
}

func attemptResolution(budget *buildTestInvocation) (domain.Observation[bool], bool) {
	if budget == nil {
		return domain.Observation[bool]{}, false
	}
	index := budget.AttemptIndex()
	if index < 0 || index >= len(budget.attemptResolved) {
		return domain.Observation[bool]{}, false
	}
	return budget.attemptResolved[index], true
}

type buildTestInvocation struct {
	deadline            time.Time
	requests            atomic.Int64
	attempt             atomic.Int32
	allowRestart        bool
	attemptResolved     []domain.Observation[bool]
	commentViews        atomic.Int64
	threadViews         atomic.Int64
	commentReleases     atomic.Int64
	threadReleases      atomic.Int64
	fileVersions        atomic.Int64
	fileVersionReleases atomic.Int64
	comparisonViews     atomic.Int64
	comparisonReleases  atomic.Int64
	comments            ports.ReviewCommentAdmission
	threads             ports.ReviewThreadAdmission
}

func (budget *buildTestInvocation) Deadline() time.Time { return budget.deadline }
func (budget *buildTestInvocation) RequestCount() int   { return int(budget.requests.Load()) }
func (budget *buildTestInvocation) ReviewCommentAdmission() ports.ReviewCommentAdmission {
	return budget.comments
}
func (budget *buildTestInvocation) ReviewThreadAdmission() ports.ReviewThreadAdmission {
	return budget.threads
}
func (budget *buildTestInvocation) RestartFits(ctx context.Context, requests int, duration time.Duration) bool {
	return budget != nil && budget.allowRestart && budget.AttemptIndex() == 0 && ctx != nil && ctx.Err() == nil &&
		requests >= 0 && duration >= 0
}
func (budget *buildTestInvocation) BeginNextAttempt(ctx context.Context, requests int, duration time.Duration) error {
	if !budget.RestartFits(ctx, requests, duration) {
		return errors.New("test restart is not admitted")
	}
	if !budget.attempt.CompareAndSwap(0, 1) {
		return errors.New("test coordinator attempted more than one restart")
	}
	return nil
}
func (budget *buildTestInvocation) request()          { budget.requests.Add(1) }
func (budget *buildTestInvocation) AttemptIndex() int { return int(budget.attempt.Load()) }

type buildTestClock struct {
	now   time.Time
	calls atomic.Int64
}

func (clock *buildTestClock) Now() time.Time {
	return clock.now.Add(time.Duration(clock.calls.Add(1)) * time.Second)
}

type buildTestAdmission struct {
	mutex       sync.Mutex
	ledger      *buildTestAdmissionLedger
	rejectSize  int64
	rejectSizes []int64
}

type buildTestAdmissionLedger struct {
	mutex        sync.Mutex
	limit        int64
	used         int64
	reservations int64
	releases     int64
	requested    []int64
}

func (ledger *buildTestAdmissionLedger) snapshot() (used, reservations, releases int64) {
	if ledger == nil {
		return 0, 0, 0
	}
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	return ledger.used, ledger.reservations, ledger.releases
}

func (ledger *buildTestAdmissionLedger) requestedSizes() []int64 {
	if ledger == nil {
		return nil
	}
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	return append([]int64(nil), ledger.requested...)
}

func (admission *buildTestAdmission) Reserve(bytes int64) (ports.ReconciliationLease, error) {
	if admission == nil || admission.ledger == nil || bytes < 0 {
		return nil, ports.ErrReconciliationAdmission
	}
	admission.mutex.Lock()
	reject := admission.rejectSize > 0 && bytes == admission.rejectSize
	for index, size := range admission.rejectSizes {
		if bytes == size {
			reject = true
			admission.rejectSizes = append(admission.rejectSizes[:index], admission.rejectSizes[index+1:]...)
			break
		}
	}
	admission.mutex.Unlock()
	ledger := admission.ledger
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	ledger.requested = append(ledger.requested, bytes)
	if reject {
		return nil, ports.ErrReconciliationAdmission
	}
	if bytes > int64(^uint64(0)>>1)-ledger.used || ledger.limit > 0 && bytes > ledger.limit-ledger.used {
		return nil, ports.ErrReconciliationAdmission
	}
	ledger.used += bytes
	ledger.reservations++
	return &buildTestLease{ledger: ledger, size: bytes}, nil
}

type buildTestLease struct {
	mutex    sync.Mutex
	ledger   *buildTestAdmissionLedger
	size     int64
	released bool
}

func (lease *buildTestLease) Grow(bytes int64) error {
	if lease == nil || bytes < 0 {
		return ports.ErrReconciliationAdmission
	}
	lease.mutex.Lock()
	defer lease.mutex.Unlock()
	if lease.released || lease.ledger == nil || bytes > int64(^uint64(0)>>1)-lease.size {
		return ports.ErrReconciliationAdmission
	}
	ledger := lease.ledger
	ledger.mutex.Lock()
	defer ledger.mutex.Unlock()
	if bytes > int64(^uint64(0)>>1)-ledger.used || ledger.limit > 0 &&
		(ledger.used > ledger.limit || bytes > ledger.limit-ledger.used) {
		return ports.ErrReconciliationAdmission
	}
	lease.size += bytes
	ledger.used += bytes
	return nil
}

func (lease *buildTestLease) Release() {
	if lease == nil {
		return
	}
	lease.mutex.Lock()
	defer lease.mutex.Unlock()
	if lease.released {
		return
	}
	lease.released = true
	if lease.ledger != nil {
		lease.ledger.mutex.Lock()
		lease.ledger.used -= lease.size
		lease.ledger.releases++
		lease.ledger.mutex.Unlock()
	}
}

func (lease *buildTestLease) Size() int64 {
	if lease == nil {
		return 0
	}
	lease.mutex.Lock()
	defer lease.mutex.Unlock()
	return lease.size
}
