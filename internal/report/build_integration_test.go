package report

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
	for _, canary := range []string{"private-author-canary", "raw-patch-canary", "source-code-canary"} {
		if strings.Contains(string(firstJSON), canary) {
			t.Fatalf("public report exposed privacy canary %q", canary)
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
	commentID string
	resolved  domain.Observation[bool]
	line      int64
}

func buildTestFinalizedResult(t *testing.T, rows []buildTestRow) *app.FinalizedResult {
	return buildTestFinalizedResultWithOptions(t, rows, buildTestFinalOptions{})
}

type buildTestFinalOptions struct {
	finalHead          domain.SHA
	finalHeadError     bool
	partialCollections bool
	restError          error
	graphQLError       error
}

func buildTestFinalizedResultWithOptions(t *testing.T, rows []buildTestRow, options buildTestFinalOptions) *app.FinalizedResult {
	t.Helper()
	base := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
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
	initialPR, err := ports.NewPRObservation(target, ports.PRStateOpen, owner, head, base)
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
	commentRows := make([]ports.ReviewCommentObservation, len(rows))
	threadRows := make([]ports.ReviewThreadObservation, len(rows))
	graphComments := make([]ports.ReviewThreadCommentObservation, len(rows))
	for index, row := range rows {
		rootNodeID := "COMMENT_NODE_" + row.commentID
		threadID := "THREAD_" + row.commentID
		line := row.line
		anchorRange, err := domain.NewLineRange(int(line), int(line))
		if err != nil {
			t.Fatal(err)
		}
		commentRows[index] = ports.ReviewCommentObservation{
			RESTID:    domain.KnownObservation(row.commentID),
			NodeID:    domain.KnownObservation(rootNodeID),
			Relation:  ports.ReviewCommentRelationRoot,
			Author:    domain.KnownObservation(reviewer),
			CreatedAt: domain.KnownObservation(base.Add(time.Duration(index+1) * time.Minute)),
			Anchor: ports.ReviewCommentAnchor{Fields: domain.AnchorObservation{
				OriginalCommit:    domain.MissingObservation[domain.SHA](),
				CommentCommit:     domain.KnownObservation(head),
				Path:              domain.KnownObservation(path),
				Side:              domain.KnownObservation(domain.SideRight),
				StartSide:         domain.KnownObservation(domain.SideRight),
				Subject:           domain.KnownObservation(domain.SubjectLine),
				OriginalLine:      domain.KnownObservation(line),
				OriginalStartLine: domain.KnownObservation(line),
				Range:             domain.KnownObservation(anchorRange),
			}, DiffHunk: domain.KnownObservation("raw-patch-canary\nsource-code-canary")},
		}
		threadRows[index] = ports.ReviewThreadObservation{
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
		graphComments[index] = ports.ReviewThreadCommentObservation{
			ThreadID:      domain.KnownObservation(threadID),
			NodeID:        domain.KnownObservation(rootNodeID),
			DatabaseID:    domain.KnownObservation(row.commentID),
			Author:        domain.KnownObservation(reviewer),
			CreatedAt:     domain.KnownObservation(base.Add(time.Duration(index+1) * time.Minute)),
			ReplyToNodeID: domain.NullObservation[string](),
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
		counts: ports.ReviewCommentCounts{
			AdmissionTracked: true, RawCommentObservations: int64(len(rows)), AdmittedCommentObservations: int64(len(rows)),
			NormalizedObservations: int64(len(rows)), UsableObservations: int64(len(rows)),
			KnownRoots: int64(len(rows)), RetainedObservations: int64(len(rows)),
		}, items: commentRows,
	}
	threads := &buildTestThreadsView{
		retained: true, provenance: provenance, coverage: threadsCoverage,
		outerCoverage: outerCoverage,
		counts: ports.ReviewThreadCounts{
			ThreadAdmissionTracked: true, RawThreadObservations: int64(len(rows)), AdmittedThreadObservations: int64(len(rows)),
			NormalizedThreadObservations: int64(len(rows)), UsableThreadObservations: int64(len(rows)),
			RetainedThreadObservations: int64(len(rows)), AdmissionTracked: true,
			RawCommentObservations: int64(len(rows)), AdmittedCommentObservations: int64(len(rows)),
			NormalizedObservations: int64(len(rows)), RetainedCommentObservations: int64(len(rows)),
			KnownRoots: int64(len(rows)), CompleteNestedConnections: int64(len(rows)),
		},
		threadRows: threadRows, comments: graphComments, nested: make([]ports.EnumerationCoverage, len(rows)),
		pr: []ports.PullRequestThreadObservation{{Page: 1, NodeID: domain.KnownObservation("PR_NODE"), HeadSHA: domain.KnownObservation(head)}},
	}
	for index := range threads.nested {
		threads.nested[index] = ports.EnumerationCoverageComplete
	}
	budget := &buildTestInvocation{
		deadline: time.Now().Add(5 * time.Minute),
		comments: ports.NewReviewCommentAdmission(),
		threads:  ports.NewReviewThreadAdmission(),
	}
	clock := &buildTestClock{now: base}
	finalAuthor := owner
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
			Comparisons:    buildTestComparisonSource{budget: budget}, Blobs: buildTestBlobSource{budget: budget},
			Admission: buildTestAdmission{}, Invocation: budget, Clock: clock,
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

type buildTestComparisonSource struct{ budget *buildTestInvocation }

func (source buildTestComparisonSource) Compare(context.Context, ports.PublicRepositoryIdentity, domain.SHA,
	domain.SHA) (ports.ComparisonView, error) {
	source.budget.request()
	return nil, nil
}

type buildTestBlobSource struct{ budget *buildTestInvocation }

func (source buildTestBlobSource) ReadFile(context.Context, ports.PublicRepositoryIdentity, domain.SHA,
	domain.RepoPath) (ports.FileVersion, error) {
	source.budget.request()
	return nil, nil
}

type buildTestCommentsView struct {
	ports.ReviewCommentsView
	retained   bool
	provenance ports.ReviewCollectionProvenance
	coverage   ports.CollectionCoverage
	counts     ports.ReviewCommentCounts
	items      []ports.ReviewCommentObservation
}

func (view *buildTestCommentsView) Retained() bool { return view.retained }
func (view *buildTestCommentsView) Provenance() ports.ReviewCollectionProvenance {
	return view.provenance
}
func (view *buildTestCommentsView) Coverage() ports.CollectionCoverage { return view.coverage }
func (view *buildTestCommentsView) Counts() ports.ReviewCommentCounts  { return view.counts }
func (view *buildTestCommentsView) Issues() []ports.CollectionIssue    { return nil }
func (view *buildTestCommentsView) ObservationCount() int              { return len(view.items) }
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
func (view *buildTestThreadsView) Issues() []ports.CollectionIssue  { return nil }
func (view *buildTestThreadsView) ThreadCount() int                 { return len(view.threadRows) }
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

type buildTestAdmission struct{}

func (buildTestAdmission) Reserve(bytes int64) (ports.ReconciliationLease, error) {
	if bytes < 0 {
		return nil, ports.ErrReconciliationAdmission
	}
	return &buildTestLease{size: bytes}, nil
}

type buildTestLease struct{ size int64 }

func (lease *buildTestLease) Grow(bytes int64) error {
	if lease == nil || bytes < 0 || bytes > int64(^uint64(0)>>1)-lease.size {
		return ports.ErrReconciliationAdmission
	}
	lease.size += bytes
	return nil
}
func (lease *buildTestLease) Release()    {}
func (lease *buildTestLease) Size() int64 { return lease.size }
