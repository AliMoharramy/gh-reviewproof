package report

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

func TestBuildUsesOnlySecondAttemptAfterAdmittedRestart(t *testing.T) {
	original := structuralTestSHA(t, strings.Repeat("a", 40))
	headOne := structuralTestSHA(t, strings.Repeat("1", 40))
	headTwo := structuralTestSHA(t, strings.Repeat("2", 40))
	path := structuralTestPath(t, "src/main.go")
	oldContent := []byte("before\nold\nafter\n")
	headOneContent := []byte("before\nnew\nafter\n")
	headTwoContent := []byte("ONE\nold\nafter\n")
	firstFixture := structuralModifiedFixture(original, headOne, path, oldContent, headOneContent,
		"@@ -2 +2 @@\n-old\n+new\n")
	secondFixture := structuralModifiedFixture(original, headTwo, path, oldContent, headTwoContent,
		"@@ -1 +1 @@\n-before\n+ONE\n")
	options := buildTestFinalOptions{
		attemptHeads: []domain.SHA{headOne, headTwo}, finalHeads: []domain.SHA{headTwo, headTwo},
		allowRestart: true, attemptResolved: []domain.Observation[bool]{
			domain.KnownObservation(true), domain.KnownObservation(false),
		}, extraEvidence: []*buildTestStructuralFixture{secondFixture},
	}
	execution := buildTestExecutionWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(true), line: 2, anchorPath: &path, evidence: firstFixture,
	}}, options)
	defer execution.finalized.Release()
	finalized := execution.finalized
	if !finalized.Reportable() || finalized.Outcome() != app.AttemptComplete || finalized.AttemptCount() != 2 ||
		!finalized.RestartPerformed() || finalized.RestartAdmission().State != app.RestartPerformed ||
		finalized.HeadConsistency() != app.ConsistencyMatchedOnRecheck || finalized.PinnedHead() != headTwo ||
		!finalized.RecheckedHead().Known() || finalized.RecheckedHead().Value != headTwo {
		t.Fatalf("restart did not retain the matched second attempt: reportable=%t outcome=%v attempts=%d restart=%t consistency=%v pinned=%s rechecked=%#v",
			finalized.Reportable(), finalized.Outcome(), finalized.AttemptCount(), finalized.RestartPerformed(),
			finalized.HeadConsistency(), finalized.PinnedHead(), finalized.RecheckedHead())
	}
	if len(finalized.GlobalConsistencyReasons()) != 0 || finalized.RecordCount() != 1 {
		t.Fatalf("obsolete first-attempt reasons or records survived: global=%v records=%d",
			finalized.GlobalConsistencyReasons(), finalized.RecordCount())
	}
	appRecord, ok := finalized.RecordAt(0)
	resolved, resolvedKnown := appRecord.Review().Platform.Resolved.Value()
	if !ok || appRecord.Review().Anchor.CommentCommit.Value != headTwo || resolved || !resolvedKnown {
		t.Fatalf("retained record does not contain only second-attempt state: review=%#v exists=%t",
			appRecord.Review(), ok)
	}
	reportValue, _ := buildAndRoundTripStructuralReport(t, finalized)
	if reportValue.Coverage.ReportStatus != ReportComplete || reportValue.HeadSHA != headTwo.String() ||
		!reportValue.RecheckedHeadSHA.Known || reportValue.RecheckedHeadSHA.Value != headTwo.String() ||
		len(reportValue.Records) != 1 || reportValue.Records[0].PlatformState.Resolved != Some(false) ||
		reportValue.Records[0].Evidence.Classification != ClassificationChangeElsewhere ||
		reportValue.Records[0].Provenance.HeadSHA != headTwo.String() ||
		reportValue.Records[0].Provenance.HeadBlob.Value != testGitBlobSHA(headTwoContent).String() ||
		containsReason(reportValue.Coverage.Reasons, ReasonHeadChanged) ||
		containsReason(reportValue.Records[0].Coverage.Reasons, ReasonHeadChanged) {
		t.Fatalf("report mixed obsolete first-attempt facts into the second attempt: %#v", reportValue)
	}
	assertBuildTestInvocationAccounting(t, execution, 2)
	if execution.budget.comments.Admitted() != 4 || execution.budget.threads.Admitted() != 2 ||
		execution.budget.AttemptIndex() != 1 || execution.budget.commentViews.Load() != 2 ||
		execution.budget.threadViews.Load() != 2 {
		t.Fatalf("restart reset quotas, reused a view, or attempted a third run: comments=%d threads=%d attempt=%d views=%d/%d",
			execution.budget.comments.Admitted(), execution.budget.threads.Admitted(), execution.budget.AttemptIndex(),
			execution.budget.commentViews.Load(), execution.budget.threadViews.Load())
	}
	finalized.Release()
	finalized.Release()
	assertBuildTestExecutionReleased(t, execution)
}

func TestBuildPersistentSecondAttemptMismatchClearsStructuralVerdicts(t *testing.T) {
	original := structuralTestSHA(t, strings.Repeat("a", 40))
	headOne := structuralTestSHA(t, strings.Repeat("1", 40))
	headTwo := structuralTestSHA(t, strings.Repeat("2", 40))
	headThree := structuralTestSHA(t, strings.Repeat("3", 40))
	path := structuralTestPath(t, "src/main.go")
	oldContent := []byte("before\nold\nafter\n")
	firstFixture := structuralModifiedFixture(original, headOne, path, oldContent,
		[]byte("before\nnew\nafter\n"), "@@ -2 +2 @@\n-old\n+new\n")
	secondFixture := structuralModifiedFixture(original, headTwo, path, oldContent,
		[]byte("ONE\nold\nafter\n"), "@@ -1 +1 @@\n-before\n+ONE\n")
	execution := buildTestExecutionWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, anchorPath: &path, evidence: firstFixture,
	}}, buildTestFinalOptions{
		attemptHeads: []domain.SHA{headOne, headTwo}, finalHeads: []domain.SHA{headTwo, headThree},
		allowRestart: true, attemptResolved: []domain.Observation[bool]{
			domain.KnownObservation(true), domain.KnownObservation(false),
		}, extraEvidence: []*buildTestStructuralFixture{secondFixture},
	})
	defer execution.finalized.Release()
	finalized := execution.finalized
	if !finalized.Reportable() || finalized.AttemptCount() != 2 || !finalized.RestartPerformed() ||
		finalized.HeadConsistency() != app.ConsistencyChanged || finalized.PinnedHead() != headTwo ||
		!finalized.RecheckedHead().Known() || finalized.RecheckedHead().Value != headThree {
		t.Fatalf("persistent mismatch finalization = reportable:%t attempts:%d restart:%t consistency:%v pinned:%s rechecked:%#v",
			finalized.Reportable(), finalized.AttemptCount(), finalized.RestartPerformed(), finalized.HeadConsistency(),
			finalized.PinnedHead(), finalized.RecheckedHead())
	}
	reportValue, _ := buildAndRoundTripStructuralReport(t, finalized)
	record := reportValue.Records[0]
	if reportValue.Coverage.ReportStatus != ReportPartial || reportValue.Coverage.HeadConsistency != HeadChanged ||
		reportValue.HeadSHA != headTwo.String() || !reportValue.RecheckedHeadSHA.Known ||
		reportValue.RecheckedHeadSHA.Value != headThree.String() || record.Evidence.Classification != ClassificationUnknown ||
		record.Evidence.FileChanged.Known || record.Evidence.DirectOverlap.Known ||
		record.Evidence.NearestChangedOldLineDistance.Known || record.Evidence.NearestChangedOldLines.Known ||
		record.Evidence.ChangedOldRanges.Known || record.Evidence.InsertionBoundaries.Known ||
		record.Evidence.AdjacentInsertion.Known || !containsReason(record.Coverage.Reasons, ReasonHeadChanged) ||
		!containsReason(reportValue.Coverage.Reasons, ReasonHeadChanged) {
		t.Fatalf("persistent mismatch retained structural verdicts or lost consistency scope: %#v", reportValue)
	}
	assertBuildTestInvocationAccounting(t, execution, 2)
	finalized.Release()
	finalized.Release()
	assertBuildTestExecutionReleased(t, execution)
}

func TestBuildRecoverableSecondFinalHeadFailureKeepsPublicVisibility(t *testing.T) {
	original := structuralTestSHA(t, strings.Repeat("a", 40))
	headOne := structuralTestSHA(t, strings.Repeat("1", 40))
	headTwo := structuralTestSHA(t, strings.Repeat("2", 40))
	path := structuralTestPath(t, "src/main.go")
	oldContent := []byte("before\nold\nafter\n")
	firstFixture := structuralModifiedFixture(original, headOne, path, oldContent,
		[]byte("before\nnew\nafter\n"), "@@ -2 +2 @@\n-old\n+new\n")
	secondFixture := structuralModifiedFixture(original, headTwo, path, oldContent,
		[]byte("ONE\nold\nafter\n"), "@@ -1 +1 @@\n-before\n+ONE\n")
	execution := buildTestExecutionWithOptions(t, []buildTestRow{{
		commentID: "42", resolved: domain.KnownObservation(false), line: 2, anchorPath: &path, evidence: firstFixture,
	}}, buildTestFinalOptions{
		attemptHeads: []domain.SHA{headOne, headTwo}, finalHeads: []domain.SHA{headTwo, headTwo},
		finalHeadFailures: []ports.AcquisitionFailureKind{"", ports.FailureTransientTransport},
		allowRestart:      true, attemptResolved: []domain.Observation[bool]{
			domain.KnownObservation(true), domain.KnownObservation(false),
		}, extraEvidence: []*buildTestStructuralFixture{secondFixture},
	})
	defer execution.finalized.Release()
	finalized := execution.finalized
	if !finalized.Reportable() || finalized.AttemptCount() != 2 || !finalized.RestartPerformed() ||
		!finalized.FinalPublicVisibilityConfirmed() || finalized.HeadConsistency() != app.ConsistencyUnverified ||
		finalized.RecheckedHead().Known() {
		t.Fatalf("recoverable second final-head failure lost safe finalization: reportable=%t attempts=%d restart=%t public=%t consistency=%v head=%#v diagnostics=%#v",
			finalized.Reportable(), finalized.AttemptCount(), finalized.RestartPerformed(),
			finalized.FinalPublicVisibilityConfirmed(), finalized.HeadConsistency(), finalized.RecheckedHead(), finalized.Diagnostics())
	}
	reportValue, _ := buildAndRoundTripStructuralReport(t, finalized)
	if reportValue.Coverage.ReportStatus != ReportPartial || reportValue.Coverage.HeadConsistency != HeadUnverified ||
		reportValue.RecheckedHeadSHA.Known || !containsReason(reportValue.Coverage.Reasons, ReasonHeadRecheckFailed) ||
		!containsReason(reportValue.Records[0].Coverage.Reasons, ReasonHeadRecheckFailed) ||
		reportValue.Records[0].Evidence.Classification != ClassificationUnknown {
		t.Fatalf("failed second recheck did not clear evidence and mark consistency unverified: %#v", reportValue)
	}
	if execution.finalSource.visibilityCalls.Load() != 2 {
		t.Fatalf("final public-visibility reads = %d, want one for each attempt", execution.finalSource.visibilityCalls.Load())
	}
	assertBuildTestInvocationAccounting(t, execution, 2)
	finalized.Release()
	finalized.Release()
	assertBuildTestExecutionReleased(t, execution)
}

func TestBuildRejectsFatalCoordinatorResultsBeforeProducingJSON(t *testing.T) {
	original := structuralTestSHA(t, strings.Repeat("a", 40))
	headOne := structuralTestSHA(t, strings.Repeat("1", 40))
	headTwo := structuralTestSHA(t, strings.Repeat("2", 40))
	path := structuralTestPath(t, "src/main.go")
	invalidFileVersion := structuralModifiedFixture(original, headOne, path,
		[]byte("before\nold\nafter\n"), []byte("before\nnew\nafter\n"), "@@ -2 +2 @@\n-old\n+new\n")
	invalidFileVersion.fileVersionsSet = true
	invalidOriginal := newBuildTestRegularVersionFixture(original, path, []byte("before\nold\nafter\n"))
	invalidOriginal.observations.returnedCommit = domain.InvalidObservation[domain.SHA]()
	invalidFileVersion.fileVersions = []buildTestFileVersionFixture{
		invalidOriginal, newBuildTestRegularVersionFixture(headOne, path, []byte("before\nnew\nafter\n")),
	}
	baseOptions := buildTestFinalOptions{
		attemptHeads: []domain.SHA{headOne, headTwo}, finalHeads: []domain.SHA{headTwo, headTwo},
		allowRestart: true, allowNonreportable: true,
	}
	cases := []struct {
		name     string
		options  buildTestFinalOptions
		attempt  int
		evidence *buildTestStructuralFixture
	}{
		{name: "fatal initial identity", options: buildTestFinalOptions{
			initialFailures: []ports.AcquisitionFailureKind{ports.FailurePullRequestIdentity}, allowNonreportable: true,
		}},
		{name: "fatal initial authentication", options: buildTestFinalOptions{
			initialFailures: []ports.AcquisitionFailureKind{ports.FailureAuthenticationRejected}, allowNonreportable: true,
		}},
		{name: "fatal final visibility", options: buildTestFinalOptions{
			finalVisibilityFailures: []ports.AcquisitionFailureKind{ports.FailureTransportSecurity}, allowNonreportable: true,
		}},
		{name: "fatal second initial identity", options: func() buildTestFinalOptions {
			value := baseOptions
			value.initialFailures = []ports.AcquisitionFailureKind{"", ports.FailurePullRequestIdentity}
			return value
		}(), attempt: 2},
		{name: "fatal second final visibility", options: func() buildTestFinalOptions {
			value := baseOptions
			value.finalVisibilityFailures = []ports.AcquisitionFailureKind{"", ports.FailureTransportSecurity}
			return value
		}(), attempt: 2},
		{name: "invalid file-version observation", options: buildTestFinalOptions{
			attemptHeads: []domain.SHA{headOne}, finalHeads: []domain.SHA{headOne}, allowNonreportable: true,
		}, evidence: invalidFileVersion},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			execution := buildTestExecutionWithOptions(t, []buildTestRow{{
				commentID: "42", resolved: domain.KnownObservation(false), line: 2, evidence: test.evidence,
			}}, test.options)
			finalized := execution.finalized
			if finalized.Reportable() || finalized.Outcome() != app.AttemptFatal {
				t.Fatalf("fatal fixture was reportable: outcome=%v diagnostics=%#v", finalized.Outcome(), finalized.Diagnostics())
			}
			if test.attempt != 0 && finalized.AttemptCount() != test.attempt {
				t.Fatalf("fatal attempt count = %d, want %d", finalized.AttemptCount(), test.attempt)
			}
			var stdout bytes.Buffer
			built, err := Build(finalized, "0.1.0-test", false)
			if err == nil {
				encoded, marshalErr := Marshal(built)
				if marshalErr != nil {
					t.Fatal(marshalErr)
				}
				_, _ = stdout.Write(encoded)
			}
			if !errors.Is(err, ErrBuildNotReportable) || stdout.Len() != 0 {
				t.Fatalf("fatal result reached JSON publication: err=%v bytes=%q", err, stdout.Bytes())
			}
			if finalized.InvocationRequests().Total != execution.budget.RequestCount() {
				t.Fatalf("fatal request accounting total=%d actual=%d", finalized.InvocationRequests().Total,
					execution.budget.RequestCount())
			}
			finalized.Release()
			assertBuildTestExecutionReleased(t, execution)
		})
	}
}

func assertBuildTestInvocationAccounting(t *testing.T, execution *buildTestExecution, attempts int) {
	t.Helper()
	accounting := execution.finalized.InvocationRequests()
	if accounting.Count != attempts || accounting.Total != execution.budget.RequestCount() || accounting.Total <= 0 {
		t.Fatalf("invocation request totals differ: accounting=%#v actual=%d", accounting, execution.budget.RequestCount())
	}
	var expectedStart int
	for index := 0; index < attempts; index++ {
		attempt := accounting.Attempts[index]
		if attempt.AttemptNumber != index+1 || attempt.RequestCountAtStart != expectedStart ||
			attempt.OrdinaryRequests <= 0 || attempt.FinalHeadInvocations != 1 ||
			attempt.FinalVisibilityInvocations != 1 || attempt.FinalVisibilityRequests != 1 {
			t.Fatalf("attempt %d request accounting = %#v", index+1, attempt)
		}
		expectedStart += attempt.OrdinaryRequests + attempt.FinalHeadRequests + attempt.FinalVisibilityRequests
	}
	if expectedStart != accounting.Total {
		t.Fatalf("attempt request components total=%d, invocation total=%d", expectedStart, accounting.Total)
	}
}

func assertBuildTestExecutionReleased(t *testing.T, execution *buildTestExecution) {
	t.Helper()
	used, reservations, releases := execution.admission.ledger.snapshot()
	if used != 0 || reservations != releases {
		t.Fatalf("reconciliation admission did not balance after final release: used=%d reservations=%d releases=%d",
			used, reservations, releases)
	}
	if execution.budget.commentViews.Load() != execution.budget.commentReleases.Load() ||
		execution.budget.threadViews.Load() != execution.budget.threadReleases.Load() ||
		execution.budget.fileVersions.Load() != execution.budget.fileVersionReleases.Load() ||
		execution.budget.comparisonViews.Load() != execution.budget.comparisonReleases.Load() {
		t.Fatalf("provider-owned test views were not released exactly once: comments=%d/%d threads=%d/%d files=%d/%d comparisons=%d/%d",
			execution.budget.commentViews.Load(), execution.budget.commentReleases.Load(),
			execution.budget.threadViews.Load(), execution.budget.threadReleases.Load(),
			execution.budget.fileVersions.Load(), execution.budget.fileVersionReleases.Load(),
			execution.budget.comparisonViews.Load(), execution.budget.comparisonReleases.Load())
	}
}
