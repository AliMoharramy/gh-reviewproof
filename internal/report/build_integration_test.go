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
	"strconv"
	"strings"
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
		graphQLIssues:       []ports.CollectionIssue{resourceIssue},
		admissionLimit:      1280,
		rejectAdmissionSize: 105,
	}
	finalized := buildTestFinalizedResultWithOptions(t,
		[]buildTestRow{{commentID: "42", resolved: domain.KnownObservation(false), line: 7}}, options)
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

	filteredResult := buildTestFinalizedResultWithOptions(t,
		[]buildTestRow{{commentID: "42", resolved: domain.KnownObservation(true), line: 7}}, options)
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
	commentID       string
	resolved        domain.Observation[bool]
	line            int64
	hasAuthorReply  bool
	nestedCoverage  ports.EnumerationCoverage
	evidence        *buildTestStructuralFixture
	sourcePresence  buildTestSourcePresence
	omitRESTID      bool
	omitRESTNodeID  bool
	omitGraphThread bool
	omitGraphNode   bool
	omitGraphDBID   bool
}

type buildTestSourcePresence uint8

const (
	buildTestMatched buildTestSourcePresence = iota
	buildTestRESTOnly
	buildTestGraphQLOnly
	buildTestOrphanThread
)

type buildTestStructuralFixture struct {
	original         domain.SHA
	path             domain.RepoPath
	old              []byte
	head             []byte
	patch            string
	additions        int64
	deletions        int64
	changes          int64
	status           ports.ComparisonFileStatus
	fileListCoverage ports.ComparisonFileListCoverage
}

func buildTestFinalizedResult(t testing.TB, rows []buildTestRow) *app.FinalizedResult {
	return buildTestFinalizedResultWithOptions(t, rows, buildTestFinalOptions{})
}

type buildTestFinalOptions struct {
	finalHead           domain.SHA
	finalHeadError      bool
	partialCollections  bool
	restError           error
	graphQLError        error
	restIssues          []ports.CollectionIssue
	graphQLIssues       []ports.CollectionIssue
	missingAuthor       bool
	captureOffset       time.Duration
	admissionLimit      int64
	rejectAdmissionSize int64
}

func buildTestFinalizedResultWithOptions(t testing.TB, rows []buildTestRow, options buildTestFinalOptions) *app.FinalizedResult {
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
	initialPR, err := ports.NewPRObservation(target, ports.PRStateOpen, prAuthor, head, base)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := ports.NewPRIdentity(publicRepository, initialPR)
	if err != nil {
		t.Fatal(err)
	}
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
		restID := domain.KnownObservation(row.commentID)
		if row.omitRESTID {
			restID = domain.UnknownObservation[string]()
		}
		restNodeID := domain.KnownObservation(rootNodeID)
		if row.omitRESTNodeID {
			restNodeID = domain.UnknownObservation[string]()
		}
		restRow := ports.ReviewCommentObservation{
			RESTID:    restID,
			NodeID:    restNodeID,
			Relation:  ports.ReviewCommentRelationRoot,
			Author:    domain.KnownObservation(reviewer),
			CreatedAt: domain.KnownObservation(base.Add(time.Duration(index+1) * time.Minute)),
			Anchor: ports.ReviewCommentAnchor{Fields: domain.AnchorObservation{
				OriginalCommit:    originalCommit,
				CommentCommit:     domain.KnownObservation(head),
				Path:              domain.KnownObservation(path),
				Side:              domain.KnownObservation(domain.SideRight),
				StartSide:         domain.KnownObservation(domain.SideRight),
				Subject:           domain.KnownObservation(domain.SubjectLine),
				OriginalLine:      domain.KnownObservation(line),
				OriginalStartLine: domain.KnownObservation(line),
				Range:             domain.KnownObservation(anchorRange),
			}, DiffHunk: domain.KnownObservation(diffHunk)},
		}
		threadRow := ports.ReviewThreadObservation{
			NodeID:            domain.KnownObservation(threadID),
			Resolved:          row.resolved,
			Outdated:          domain.KnownObservation(false),
			Path:              domain.KnownObservation(path),
			SubjectType:       domain.KnownObservation("LINE"),
			DiffSide:          domain.KnownObservation("RIGHT"),
			StartDiffSide:     domain.KnownObservation("RIGHT"),
			OriginalLine:      domain.KnownObservation(line),
			OriginalStartLine: domain.KnownObservation(line),
		}
		graphRoot := ports.ReviewThreadCommentObservation{
			ThreadID:      domain.KnownObservation(threadID),
			NodeID:        domain.KnownObservation(rootNodeID),
			DatabaseID:    domain.KnownObservation(row.commentID),
			Author:        domain.KnownObservation(reviewer),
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
				graphComments = append(graphComments, ports.ReviewThreadCommentObservation{
					ThreadID:      domain.KnownObservation(threadID),
					NodeID:        domain.KnownObservation("REPLY_NODE_" + rootNodeID),
					DatabaseID:    domain.KnownObservation("9" + row.commentID),
					Author:        domain.KnownObservation(owner),
					CreatedAt:     domain.KnownObservation(base.Add(time.Duration(index+1)*time.Minute + time.Second)),
					ReplyToNodeID: domain.KnownObservation(rootNodeID),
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
		deadline: time.Now().Add(5 * time.Minute),
		comments: ports.NewReviewCommentAdmission(),
		threads:  ports.NewReviewThreadAdmission(),
	}
	var evidenceFixture *buildTestStructuralFixture
	for _, row := range rows {
		if row.evidence != nil {
			evidenceFixture = row.evidence
			break
		}
	}
	clock := &buildTestClock{now: base}
	finalAuthor := prAuthor
	finalHead := head
	if options.finalHead.Valid() {
		finalHead = options.finalHead
	}
	finalPR, err := ports.NewPRObservation(target, ports.PRStateOpen, finalAuthor, finalHead, base.Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	finalSource := buildTestFinalSource{repository: publicRepository, observation: finalPR, budget: budget, headError: options.finalHeadError}
	dependencies := app.ConsistencyDependencies{
		Inspect: app.InspectDependencies{
			PRSource:       buildTestPRSource{identity: identity, budget: budget},
			ReviewComments: buildTestCommentsSource{view: comments, budget: budget, failure: options.restError},
			ReviewThreads:  buildTestThreadsSource{view: threads, budget: budget, failure: options.graphQLError},
			Comparisons:    buildTestComparisonSource{budget: budget, identity: identity, fixture: evidenceFixture},
			Blobs:          buildTestBlobSource{budget: budget, identity: identity, fixture: evidenceFixture},
			Admission:      buildTestAdmission{limit: options.admissionLimit, rejectSize: options.rejectAdmissionSize},
			Invocation:     budget, Clock: clock,
		},
		FinalSource: finalSource,
	}
	coordinator, err := app.NewConsistencyCoordinator(dependencies)
	if err != nil {
		t.Fatal(err)
	}
	result := coordinator.Inspect(context.Background(), target)
	if !result.Reportable() {
		t.Fatalf("synthetic coordinator result is not reportable: outcome=%v finalization=%v diagnostics=%#v",
			result.Outcome(), result.Finalization(), result.Diagnostics())
	}
	return result
}

type buildTestPRSource struct {
	identity ports.PRIdentity
	budget   *buildTestInvocation
}

func (source buildTestPRSource) GetPR(context.Context, domain.Target) (ports.PRIdentity, error) {
	source.budget.request()
	source.budget.request()
	return source.identity, nil
}

type buildTestFinalSource struct {
	repository  ports.PublicRepositoryIdentity
	observation ports.PRObservation
	budget      *buildTestInvocation
	headError   bool
}

func (source buildTestFinalSource) GetFinalPR(context.Context, domain.Target) (ports.PRObservation, error) {
	source.budget.request()
	if source.headError {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureTransientTransport)
	}
	return source.observation, nil
}
func (source buildTestFinalSource) GetFinalRepository(context.Context, domain.Target) (ports.PublicRepositoryIdentity, error) {
	source.budget.request()
	return source.repository, nil
}

type buildTestCommentsSource struct {
	view    *buildTestCommentsView
	budget  *buildTestInvocation
	failure error
}

func (source buildTestCommentsSource) ListReviewComments(ctx context.Context, identity ports.PRIdentity) (ports.ReviewCommentsView, error) {
	return source.ListReviewCommentsWithAdmission(ctx, identity, source.budget.ReviewCommentAdmission())
}
func (source buildTestCommentsSource) ListReviewCommentsWithAdmission(_ context.Context, _ ports.PRIdentity,
	admission ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
	source.budget.request()
	if source.failure != nil {
		return nil, source.failure
	}
	for range source.view.items {
		if admission.Admit() != ports.ReviewCommentAdmissionAdmitted {
			return source.view, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
	}
	return source.view, nil
}

type buildTestThreadsSource struct {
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
func (source buildTestThreadsSource) ListReviewThreadsWithAdmissions(_ context.Context, _ ports.PRIdentity,
	threads ports.ReviewThreadAdmission, comments ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
	source.budget.request()
	if source.failure != nil {
		return nil, source.failure
	}
	for range source.view.threadRows {
		if threads.Admit() != ports.ReviewThreadAdmissionAdmitted {
			return source.view, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
	}
	for range source.view.comments {
		if comments.Admit() != ports.ReviewCommentAdmissionAdmitted {
			return source.view, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
	}
	return source.view, nil
}

type buildTestComparisonSource struct {
	budget   *buildTestInvocation
	identity ports.PRIdentity
	fixture  *buildTestStructuralFixture
}

func (source buildTestComparisonSource) Compare(_ context.Context, repository ports.PublicRepositoryIdentity,
	original, head domain.SHA) (ports.ComparisonView, error) {
	source.budget.request()
	if source.fixture == nil || original != source.fixture.original || head != source.identity.HeadSHA() {
		return nil, nil
	}
	return &buildTestComparisonView{repository: repository, original: original, head: head,
		fixture: source.fixture, retained: true}, nil
}

type buildTestComparisonView struct {
	ports.ComparisonView
	repository ports.PublicRepositoryIdentity
	original   domain.SHA
	head       domain.SHA
	fixture    *buildTestStructuralFixture
	retained   bool
}

func (view *buildTestComparisonView) Retained() bool { return view.retained }
func (view *buildTestComparisonView) Repository() ports.PublicRepositoryIdentity {
	return view.repository
}
func (view *buildTestComparisonView) RequestedOriginal() domain.SHA { return view.original }
func (view *buildTestComparisonView) RequestedHead() domain.SHA     { return view.head }
func (view *buildTestComparisonView) ReturnedBase() domain.Observation[domain.SHA] {
	return domain.KnownObservation(view.original)
}
func (view *buildTestComparisonView) MergeBase() domain.Observation[domain.SHA] {
	return domain.KnownObservation(view.original)
}
func (view *buildTestComparisonView) ProviderStatus() domain.Observation[ports.ComparisonProviderStatus] {
	if view.original == view.head {
		return domain.KnownObservation(ports.ComparisonStatusIdentical)
	}
	return domain.KnownObservation(ports.ComparisonStatusAhead)
}
func (view *buildTestComparisonView) AheadBy() domain.Observation[int64] {
	if view.original == view.head {
		return domain.KnownObservation[int64](0)
	}
	return domain.KnownObservation[int64](1)
}
func (view *buildTestComparisonView) BehindBy() domain.Observation[int64] {
	return domain.KnownObservation[int64](0)
}
func (view *buildTestComparisonView) Relationship() ports.VerifiedRelationship {
	if view.original == view.head {
		return ports.VerifiedRelationshipIdentical
	}
	return ports.VerifiedRelationshipAncestor
}
func (view *buildTestComparisonView) FileListObservation() domain.Observation[ports.ComparisonFileListPresence] {
	return domain.KnownObservation(ports.ComparisonFilesPresent)
}
func (view *buildTestComparisonView) FileListCoverage() ports.ComparisonFileListCoverage {
	if view.fixture.fileListCoverage == ports.ComparisonFileListCoverageUnknown {
		return ports.ComparisonFileListNotTruncatedObserved
	}
	return view.fixture.fileListCoverage
}
func (view *buildTestComparisonView) Counts() ports.ComparisonFileCounts {
	return ports.ComparisonFileCounts{Examined: 1, Retained: 1}
}
func (view *buildTestComparisonView) Issues() []ports.ComparisonIssue { return nil }
func (view *buildTestComparisonView) FileCount() int                  { return 1 }
func (view *buildTestComparisonView) FileAt(index int) (ports.ComparisonFileObservation, bool) {
	if !view.retained || index != 0 {
		return ports.ComparisonFileObservation{}, false
	}
	headBlob := testGitBlobSHA(view.fixture.head)
	status := view.fixture.status
	if status == ports.ComparisonFileStatusUnknown {
		status = ports.ComparisonFileStatusModified
	}
	return ports.ComparisonFileObservation{
		Filename:         domain.KnownObservation(view.fixture.path),
		PreviousFilename: domain.MissingObservation[domain.RepoPath](),
		Status:           domain.KnownObservation(status),
		Additions:        domain.KnownObservation(view.fixture.additions),
		Deletions:        domain.KnownObservation(view.fixture.deletions),
		Changes:          domain.KnownObservation(view.fixture.changes),
		Patch:            domain.KnownObservation(view.fixture.patch),
		BlobSHA:          domain.KnownObservation(headBlob),
	}, true
}
func (view *buildTestComparisonView) Release() { view.retained = false }

type buildTestBlobSource struct {
	budget   *buildTestInvocation
	identity ports.PRIdentity
	fixture  *buildTestStructuralFixture
}

func (source buildTestBlobSource) ReadFile(_ context.Context, repository ports.PublicRepositoryIdentity,
	commit domain.SHA, path domain.RepoPath) (ports.FileVersion, error) {
	source.budget.request()
	if source.fixture == nil || path != source.fixture.path {
		return nil, nil
	}
	var content []byte
	switch commit {
	case source.fixture.original:
		content = source.fixture.old
	case source.identity.HeadSHA():
		content = source.fixture.head
	default:
		return nil, nil
	}
	return newBuildTestFileVersion(repository, commit, path, content), nil
}

type buildTestFileVersion struct {
	ports.FileVersion
	repository ports.PublicRepositoryIdentity
	commit     domain.SHA
	path       domain.RepoPath
	content    []byte
	blob       domain.SHA
	tree       domain.SHA
	retained   bool
}

func newBuildTestFileVersion(repository ports.PublicRepositoryIdentity, commit domain.SHA,
	path domain.RepoPath, content []byte) *buildTestFileVersion {
	tree, _ := domain.ParseSHA("cccccccccccccccccccccccccccccccccccccccc")
	copyContent := append([]byte(nil), content...)
	return &buildTestFileVersion{repository: repository, commit: commit, path: path,
		content: copyContent, blob: testGitBlobSHA(copyContent), tree: tree, retained: true}
}

func testGitBlobSHA(content []byte) domain.SHA {
	hash := sha1.New()
	_, _ = hash.Write([]byte("blob " + strconv.Itoa(len(content)) + "\x00"))
	_, _ = hash.Write(content)
	value, _ := domain.ParseSHA(hex.EncodeToString(hash.Sum(nil)))
	return value
}

func (version *buildTestFileVersion) Retained() bool { return version.retained }
func (version *buildTestFileVersion) Repository() ports.PublicRepositoryIdentity {
	return version.repository
}
func (version *buildTestFileVersion) RequestedCommit() domain.SHA    { return version.commit }
func (version *buildTestFileVersion) RequestedPath() domain.RepoPath { return version.path }
func (version *buildTestFileVersion) IdentityState() ports.FileIdentityState {
	return ports.FileIdentityRegularFile
}
func (version *buildTestFileVersion) ReturnedCommitSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.commit)
}
func (version *buildTestFileVersion) RootTreeSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.tree)
}
func (version *buildTestFileVersion) TraversalCount() int { return 0 }
func (version *buildTestFileVersion) TraversalAt(int) (ports.FileTreeTraversalObservation, bool) {
	return ports.FileTreeTraversalObservation{}, false
}
func (version *buildTestFileVersion) TerminalEntry() domain.Observation[ports.FileTreeEntry] {
	path := version.path.String()
	if slash := strings.LastIndexByte(path, '/'); slash >= 0 {
		path = path[slash+1:]
	}
	return domain.KnownObservation(ports.FileTreeEntry{PathSegment: path, Mode: ports.GitFileModeRegular,
		Type: ports.GitObjectTypeBlob, ObjectSHA: version.blob})
}
func (version *buildTestFileVersion) ExpectedBlobSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.blob)
}
func (version *buildTestFileVersion) ReturnedBlobSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.blob)
}
func (version *buildTestFileVersion) VerifiedBlobSHA() domain.Observation[domain.SHA] {
	return domain.KnownObservation(version.blob)
}
func (version *buildTestFileVersion) ReportedSize() domain.Observation[int64] {
	return domain.KnownObservation(int64(len(version.content)))
}
func (version *buildTestFileVersion) DecodedSize() domain.Observation[int64] {
	return domain.KnownObservation(int64(len(version.content)))
}
func (version *buildTestFileVersion) ContentState() ports.FileContentState {
	return ports.FileContentVerifiedSupportedText
}
func (version *buildTestFileVersion) LineCount() domain.Observation[int64] {
	count := int64(strings.Count(string(version.content), "\n"))
	if len(version.content) > 0 && version.content[len(version.content)-1] != '\n' {
		count++
	}
	return domain.KnownObservation(count)
}
func (version *buildTestFileVersion) TrailingNewline() domain.Observation[bool] {
	return domain.KnownObservation(len(version.content) > 0 && version.content[len(version.content)-1] == '\n')
}
func (version *buildTestFileVersion) Limitations() []ports.BlobFailureKind { return nil }
func (version *buildTestFileVersion) Provenance() ports.BlobProvenance {
	return ports.BlobProvenance{Provider: ports.BlobProviderGitHub, CommitSource: ports.BlobEndpointGitCommit,
		TreeSource: ports.BlobEndpointGitTree, ContentSource: ports.BlobEndpointGitBlob}
}
func (version *buildTestFileVersion) ContentCopy() ([]byte, bool) {
	if !version.retained {
		return nil, false
	}
	return append([]byte(nil), version.content...), true
}
func (version *buildTestFileVersion) Release() { version.retained = false }

type buildTestCommentsView struct {
	ports.ReviewCommentsView
	retained   bool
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
func (view *buildTestCommentsView) Release() { view.retained = false }

type buildTestThreadsView struct {
	ports.ReviewThreadsView
	retained      bool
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
func (view *buildTestThreadsView) Release() { view.retained = false }

type buildTestInvocation struct {
	deadline time.Time
	requests atomic.Int64
	comments ports.ReviewCommentAdmission
	threads  ports.ReviewThreadAdmission
}

func (budget *buildTestInvocation) Deadline() time.Time { return budget.deadline }
func (budget *buildTestInvocation) RequestCount() int   { return int(budget.requests.Load()) }
func (budget *buildTestInvocation) ReviewCommentAdmission() ports.ReviewCommentAdmission {
	return budget.comments
}
func (budget *buildTestInvocation) ReviewThreadAdmission() ports.ReviewThreadAdmission {
	return budget.threads
}
func (budget *buildTestInvocation) RestartFits(context.Context, int, time.Duration) bool {
	return false
}
func (budget *buildTestInvocation) BeginNextAttempt(context.Context, int, time.Duration) error {
	return errors.New("test restart is disabled")
}
func (budget *buildTestInvocation) request() { budget.requests.Add(1) }

type buildTestClock struct {
	now   time.Time
	calls atomic.Int64
}

func (clock *buildTestClock) Now() time.Time {
	return clock.now.Add(time.Duration(clock.calls.Add(1)) * time.Second)
}

type buildTestAdmission struct {
	limit      int64
	rejectSize int64
}

func (admission buildTestAdmission) Reserve(bytes int64) (ports.ReconciliationLease, error) {
	if bytes < 0 || admission.rejectSize > 0 && bytes == admission.rejectSize {
		return nil, ports.ErrReconciliationAdmission
	}
	return &buildTestLease{size: bytes, limit: admission.limit}, nil
}

type buildTestLease struct {
	size  int64
	limit int64
}

func (lease *buildTestLease) Grow(bytes int64) error {
	if lease == nil || bytes < 0 || bytes > int64(^uint64(0)>>1)-lease.size ||
		lease.limit > 0 && bytes > lease.limit-lease.size {
		return ports.ErrReconciliationAdmission
	}
	lease.size += bytes
	return nil
}
func (lease *buildTestLease) Release()    {}
func (lease *buildTestLease) Size() int64 { return lease.size }
