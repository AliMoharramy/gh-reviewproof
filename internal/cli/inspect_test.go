package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/github"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
	"github.com/AliMoharramy/gh-reviewproof/internal/report"
)

var syntheticGHExecutable string

func TestMain(m *testing.M) {
	directory, err := os.MkdirTemp("", "reviewproof-c19-gh-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not prepare synthetic gh executable")
		os.Exit(2)
	}
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	syntheticGHExecutable = filepath.Join(directory, name)
	build := exec.Command("go", "build", "-o", syntheticGHExecutable, "../github/testdata/gh-helper")
	build.Env = testBuildEnvironment()
	if output, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "could not build synthetic gh executable: %v\n%s", err, output)
		_ = os.RemoveAll(directory)
		os.Exit(2)
	}
	code := m.Run()
	_ = os.RemoveAll(directory)
	os.Exit(code)
}

func testBuildEnvironment() []string {
	var environment []string
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if upper == "GH_TOKEN" || upper == "GITHUB_TOKEN" || upper == "GH_ENTERPRISE_TOKEN" ||
			upper == "GITHUB_ENTERPRISE_TOKEN" || upper == "GOTOOLCHAIN" {
			continue
		}
		environment = append(environment, entry)
	}
	return append(environment, "GOTOOLCHAIN=local")
}

func TestRunContextRejectsInvalidInputBeforeAuthentication(t *testing.T) {
	runtime := testInspectRuntime()
	authCalls, composeCalls := 0, 0
	runtime.authenticate = func(context.Context) (github.Credential, error) {
		authCalls++
		return github.Credential{}, nil
	}
	runtime.compose = func(github.Credential, invocationBudgetOwner) (inspectionCoordinator, error) {
		composeCalls++
		return nil, nil
	}
	var stdout, stderr bytes.Buffer

	if got := runContextWithRuntime(context.Background(), []string{"inspect", "owner/repo#0"}, &stdout, &stderr, runtime); got != 2 {
		t.Fatalf("exit code = %d, want usage error 2", got)
	}
	if stdout.Len() != 0 || authCalls != 0 || composeCalls != 0 {
		t.Fatalf("invalid input caused side effects: stdout=%q auth=%d compose=%d", stdout.String(), authCalls, composeCalls)
	}
}

func TestHelpAndVersionDoNotAuthenticateOrCreateProviders(t *testing.T) {
	runtime := testInspectRuntime()
	authCalls, budgetCalls, composeCalls := 0, 0, 0
	runtime.authenticate = func(context.Context) (github.Credential, error) {
		authCalls++
		return github.Credential{}, errors.New("authentication should not run")
	}
	runtime.newBudget = func(time.Time) (invocationBudgetOwner, error) {
		budgetCalls++
		return nil, errors.New("budget should not be created")
	}
	runtime.compose = func(github.Credential, invocationBudgetOwner) (inspectionCoordinator, error) {
		composeCalls++
		return nil, errors.New("providers should not be constructed")
	}
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{name: "help", args: []string{"--help"}, want: helpText},
		{name: "version", args: []string{"--version"}, want: versionText},
	} {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := runContextWithRuntime(context.Background(), test.args, &stdout, &stderr, runtime); code != 0 {
				t.Fatalf("exit code = %d, want success; stderr=%q", code, stderr.String())
			}
			if stdout.String() != test.want || stderr.Len() != 0 {
				t.Fatalf("offline %s output = (%q, %q), want (%q, empty)", test.name, stdout.String(), stderr.String(), test.want)
			}
		})
	}
	if authCalls != 0 || budgetCalls != 0 || composeCalls != 0 {
		t.Fatalf("help/version caused network setup: auth=%d budget=%d composition=%d", authCalls, budgetCalls, composeCalls)
	}
}

func TestUnknownCommandDiagnosticEscapesBidiC1AndInvalidUTF8(t *testing.T) {
	input := string([]byte{'b', 'a', 'd', 0xE2, 0x80, 0xAE, 0xC2, 0x85, 0xFF})
	diagnostic := unknownCommandDiagnostic(input)
	if strings.Contains(diagnostic, "\u202e") || strings.Contains(diagnostic, "\u0085") || strings.ContainsRune(diagnostic, '\uFFFD') ||
		!strings.Contains(diagnostic, `\u202e`) || !strings.Contains(diagnostic, `\u0085`) || !strings.Contains(diagnostic, `\xff`) {
		t.Fatalf("unknown-command diagnostic did not visibly escape hostile UTF-8: %q", diagnostic)
	}
}

func TestRunContextStartsDeadlineBeforeAuthenticationAndKeepsCallerDeadline(t *testing.T) {
	parentDeadline := time.Now().Add(2 * time.Second)
	ctx, cancel := context.WithDeadline(context.Background(), parentDeadline)
	defer cancel()
	runtime := testInspectRuntime()
	var authenticatedDeadline time.Time
	var budgetDeadline time.Time
	runtime.authenticate = func(ctx context.Context) (github.Credential, error) {
		var ok bool
		authenticatedDeadline, ok = ctx.Deadline()
		if !ok {
			t.Fatal("authentication context has no deadline")
		}
		return github.Credential{}, nil
	}
	runtime.newBudget = func(deadline time.Time) (invocationBudgetOwner, error) {
		budgetDeadline = deadline
		return github.NewInvocationBudget(deadline)
	}
	runtime.compose = func(github.Credential, invocationBudgetOwner) (inspectionCoordinator, error) {
		return nil, nil
	}
	var stdout, stderr bytes.Buffer

	if got := runContextWithRuntime(ctx, []string{"inspect", "owner/repo#1"}, &stdout, &stderr, runtime); got != 1 {
		t.Fatalf("exit code = %d, want unavailable coordinator failure 1", got)
	}
	if !authenticatedDeadline.Equal(parentDeadline) || !budgetDeadline.Equal(parentDeadline) {
		t.Fatalf("deadline changed during setup: auth=%v budget=%v parent=%v", authenticatedDeadline, budgetDeadline, parentDeadline)
	}
	if stdout.Len() != 0 {
		t.Fatalf("failed inspection wrote stdout: %q", stdout.String())
	}
}

func TestRunContextCancellationDoesNotAuthenticate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runtime := testInspectRuntime()
	authCalls := 0
	runtime.authenticate = func(context.Context) (github.Credential, error) {
		authCalls++
		return github.Credential{}, nil
	}
	var stdout, stderr bytes.Buffer

	if got := runContextWithRuntime(ctx, []string{"inspect", "owner/repo#1"}, &stdout, &stderr, runtime); got != 1 {
		t.Fatalf("exit code = %d, want cancellation failure 1", got)
	}
	if authCalls != 0 || stdout.Len() != 0 {
		t.Fatalf("canceled invocation continued: auth=%d stdout=%q", authCalls, stdout.String())
	}
}

func TestRunContextCancellationDuringAuthenticationDoesNotCreateBudget(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	authenticationStarted := make(chan struct{})
	runtime := testInspectRuntime()
	budgetCalls, composeCalls := 0, 0
	runtime.authenticate = func(ctx context.Context) (github.Credential, error) {
		close(authenticationStarted)
		<-ctx.Done()
		return github.Credential{}, ctx.Err()
	}
	runtime.newBudget = func(time.Time) (invocationBudgetOwner, error) {
		budgetCalls++
		return nil, errors.New("budget should not be created")
	}
	runtime.compose = func(github.Credential, invocationBudgetOwner) (inspectionCoordinator, error) {
		composeCalls++
		return nil, errors.New("providers should not be constructed")
	}
	var stdout, stderr bytes.Buffer
	type result struct{ code int }
	finished := make(chan result, 1)
	go func() {
		finished <- result{code: runContextWithRuntime(ctx, []string{"inspect", "owner/repo#17"}, &stdout, &stderr, runtime)}
	}()
	select {
	case <-authenticationStarted:
		cancel()
	case <-time.After(time.Second):
		cancel()
		<-finished
		t.Fatal("authentication did not begin before cancellation")
	}
	if got := <-finished; got.code != 1 {
		t.Fatalf("exit code = %d, want canceled failure 1", got.code)
	}
	if stdout.Len() != 0 || stderr.String() != "inspection canceled\n" || budgetCalls != 0 || composeCalls != 0 {
		t.Fatalf("authentication cancellation continued into provider setup: stdout=%q stderr=%q budget=%d composition=%d",
			stdout.String(), stderr.String(), budgetCalls, composeCalls)
	}
}

func TestValidInspectDispatchesAuthenticationAndReturnsSafeFailure(t *testing.T) {
	runtime := testInspectRuntime()
	authCalls, budgetCalls, composeCalls := 0, 0, 0
	runtime.authenticate = func(ctx context.Context) (github.Credential, error) {
		authCalls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("authentication did not receive invocation deadline")
		}
		return github.Credential{}, github.ErrExecutableNotFound
	}
	runtime.newBudget = func(time.Time) (invocationBudgetOwner, error) {
		budgetCalls++
		return nil, nil
	}
	runtime.compose = func(github.Credential, invocationBudgetOwner) (inspectionCoordinator, error) {
		composeCalls++
		return nil, nil
	}
	var stdout, stderr bytes.Buffer

	if got := runContextWithRuntime(context.Background(), []string{"inspect", "owner/repo#17"}, &stdout, &stderr, runtime); got != 1 {
		t.Fatalf("exit code = %d, want auth failure 1", got)
	}
	if stdout.Len() != 0 || stderr.String() != "GitHub CLI was not found\n" {
		t.Fatalf("valid inspect output = (%q, %q), want empty stdout and safe auth diagnostic", stdout.String(), stderr.String())
	}
	if authCalls != 1 || budgetCalls != 0 || composeCalls != 0 {
		t.Fatalf("unexpected dispatch counts: auth=%d budget=%d compose=%d", authCalls, budgetCalls, composeCalls)
	}
}

func TestProductionConstructorFailureReleasesTheCreatedBudget(t *testing.T) {
	runtime := productionInspectRuntime()
	runtime.authenticate = func(context.Context) (github.Credential, error) {
		return github.Credential{}, nil
	}
	var created *github.InvocationBudget
	runtime.newBudget = func(deadline time.Time) (invocationBudgetOwner, error) {
		budget, err := github.NewInvocationBudget(deadline)
		created = budget
		return budget, err
	}
	var stdout, stderr bytes.Buffer
	if code := runContextWithRuntime(context.Background(), []string{"inspect", "owner/repo#17"}, &stdout, &stderr, runtime); code != 1 {
		t.Fatalf("exit code = %d, want construction failure 1", code)
	}
	if created == nil || stdout.Len() != 0 || stderr.String() != "inspection setup failed\n" {
		t.Fatalf("constructor failure result = (%v, %q, %q)", created != nil, stdout.String(), stderr.String())
	}
	if err := created.BeginNextAttempt(context.Background(), 0, 0); !github.HasErrorClass(err, github.ErrorResourceLimit) {
		t.Fatalf("created budget remained open after constructor failure: %v", err)
	}
}

func TestRequestFailureDiagnosticUsesTypedAllowlistedDetails(t *testing.T) {
	for _, test := range []struct {
		name       string
		diagnostic github.RequestDiagnostic
		want       string
	}{
		{
			name: "permission and HTTP details",
			diagnostic: github.RequestDiagnostic{
				Operation: github.OperationReviewThreads, StatusCode: 403, Retries: 2, ErrorClass: github.ErrorPermissionDenied,
			},
			want: "GitHub denied permission for the request during review thread collection (HTTP 403, 2 retries)\n",
		},
		{
			name: "unsupported API version",
			diagnostic: github.RequestDiagnostic{
				Operation: github.OperationCompare, Retries: 0, ErrorClass: github.ErrorUnsupportedAPIVersion,
			},
			want: "the GitHub API version is unsupported during commit comparison (0 retries)\n",
		},
		{
			name: "unsafe operation text is omitted",
			diagnostic: github.RequestDiagnostic{
				Operation:  github.Operation("review_comments\\nsource-code-canary"),
				Retries:    1,
				ErrorClass: github.ErrorInvalidResponse,
			},
			want: "GitHub returned an invalid response (1 retries)\n",
		},
		{
			name: "unknown class is not rendered",
			diagnostic: github.RequestDiagnostic{
				Operation:  github.Operation("provider-error-canary"),
				ErrorClass: github.ErrorClass("provider-error-canary"),
			},
			want: "",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := requestFailureDiagnostic(test.diagnostic); got != test.want {
				t.Fatalf("diagnostic = %q, want %q", got, test.want)
			}
			if strings.Contains(requestFailureDiagnostic(test.diagnostic), "canary") {
				t.Fatal("diagnostic leaked a provider-controlled value")
			}
		})
	}
}

func TestPrepareInspectionOutputSupportsEveryFormatAndStatus(t *testing.T) {
	for _, test := range []struct {
		fixture string
		status  report.ReportStatus
		code    int
	}{
		{fixture: "complete.json", status: report.ReportComplete, code: 0},
		{fixture: "partial.json", status: report.ReportPartial, code: 3},
	} {
		t.Run(test.fixture, func(t *testing.T) {
			value := readJSONOutputFixture(t, test.fixture)
			if value.Coverage.ReportStatus != test.status {
				t.Fatalf("fixture status = %q, want %q", value.Coverage.ReportStatus, test.status)
			}
			for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
				options := inspectOptions{format: format}
				encoded, code, err := prepareInspectionOutput(value, options, productionInspectRuntime())
				if err != nil {
					t.Fatalf("format %s: %v", format, err)
				}
				if code != test.code || len(encoded) == 0 || encoded[len(encoded)-1] != '\n' {
					t.Errorf("format %s output length/status = %d/%d, want nonempty newline-terminated output and status %d", format, len(encoded), code, test.code)
				}
				switch format {
				case formatJSON:
					decoded, err := report.Decode(encoded)
					if err != nil || len(decoded.Records) != len(value.Records) {
						t.Errorf("JSON report did not preserve the DTO: records=%d err=%v", len(decoded.Records), err)
					}
				case formatTerminal, formatMarkdown:
					if !bytes.Contains(encoded, []byte("Stable record ID")) ||
						!bytes.Contains(encoded, []byte(value.Records[0].RecordID)) {
						t.Errorf("format %s omitted the selected record facts", format)
					}
					if !strings.Contains(string(encoded), "Semantic verification") || !strings.Contains(string(encoded), "Human review required") {
						t.Errorf("format %s omitted limits", format)
					}
				}
			}
		})
	}
}

func TestProductionCompositionConstructsOfflineWithSyntheticCredential(t *testing.T) {
	// This verifies the actual constructors without invoking any adapter method.
	// The synthetic credential is obtained from a temporary, local fake gh executable.
	directory := filepath.Dir(syntheticGHExecutable)
	t.Setenv("PATH", directory)
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_ENTERPRISE_TOKEN", "")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "")
	credential, err := github.Authenticate(context.Background())
	if err != nil {
		t.Fatalf("synthetic authentication failed: %v", err)
	}
	budget, err := github.NewInvocationBudget(time.Now().Add(60 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer budget.Release()
	coordinator, err := composeProductionCoordinator(credential, budget)
	if err != nil || coordinator == nil {
		t.Fatalf("production composition failed: coordinator=%T error=%v", coordinator, err)
	}
	if budget.RequestCount() != 0 {
		t.Fatalf("offline constructor audit made %d HTTP attempts", budget.RequestCount())
	}
}

func TestPublishInspectionOutputHandlesShortAndFailingWriters(t *testing.T) {
	value := readJSONOutputFixture(t, "partial.json")
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		encoded, code, err := prepareInspectionOutput(value, inspectOptions{format: format}, productionInspectRuntime())
		if err != nil {
			t.Fatal(err)
		}
		t.Run(string(format)+" short writes", func(t *testing.T) {
			writer := &limitedWriter{maxPerWrite: 5}
			var stderr bytes.Buffer
			if got := publishInspectionOutput(encoded, code, writer, &stderr); got != 3 {
				t.Fatalf("exit code = %d, want partial status 3", got)
			}
			if !bytes.Equal(writer.data.Bytes(), encoded) || stderr.Len() != 0 {
				t.Fatalf("short writes were not completed: stdout bytes=%d want=%d stderr=%q", writer.data.Len(), len(encoded), stderr.String())
			}
		})
		t.Run(string(format)+" partial failure", func(t *testing.T) {
			writer := &limitedWriter{maxPerWrite: 5, failAt: 7, fail: errors.New("writer-secret-canary")}
			var stderr bytes.Buffer
			if got := publishInspectionOutput(encoded, code, writer, &stderr); got != 1 {
				t.Fatalf("exit code = %d, want output failure 1", got)
			}
			if writer.data.Len() != 7 || stderr.String() != "report output failed\ndiagnostic stage=output_writer invariant=output_writer_failed\n" ||
				bytes.Contains(stderr.Bytes(), []byte("writer-secret-canary")) {
				t.Fatalf("unsafe partial-write behavior: stdout=%d stderr=%q", writer.data.Len(), stderr.String())
			}
		})
	}
}

func TestSyntheticCoordinatorReportBuildAndRenderIntegration(t *testing.T) {
	var reports []report.Report
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.rows = syntheticMixedReviewRows()
			args := []string{"inspect", "owner/repo#17", "--format", string(format), "--unresolved"}
			var stdout, stderr bytes.Buffer
			if code := runContextWithRuntime(context.Background(), args, &stdout, &stderr, runtime); code != 3 {
				t.Fatalf("exit code = %d, want partial status 3 for the unknown resolved observation; stderr=%q", code, stderr.String())
			}
			if stderr.Len() != 0 || stdout.Len() == 0 || counters.auth.Load() != 1 ||
				counters.build.Load() != 1 || counters.compose.Load() != 1 || counters.budgetCreated.Load() != 1 ||
				counters.budgetReleased.Load() != 1 {
				t.Fatalf("integration lifecycle mismatch: stderr=%q auth=%d build=%d compose=%d budget-create=%d budget-release=%d",
					stderr.String(), counters.auth.Load(), counters.build.Load(), counters.compose.Load(),
					counters.budgetCreated.Load(), counters.budgetReleased.Load())
			}
			if len(counters.built) != 1 || !counters.built[0].Coverage.UnresolvedFilter ||
				len(counters.built[0].Records) != 2 || counters.built[0].Coverage.ObservedRecordCount != 3 ||
				counters.built[0].Coverage.SelectedRecordCount != 2 || counters.built[0].Coverage.OmittedRecordCount != 1 {
				t.Fatalf("report builder did not receive the parsed filter or preserve observed/selected counts: %+v", counters.built)
			}
			if comments := counters.provider.budget.comments.Admitted(); comments != 7 ||
				counters.provider.budget.threads.Admitted() != 3 {
				t.Fatalf("synthetic invocation admission totals = comments:%d threads:%d, want comments:7 threads:3",
					comments, counters.provider.budget.threads.Admitted())
			}
			reports = append(reports, counters.built[0])
			switch format {
			case formatJSON:
				decoded, err := report.Decode(stdout.Bytes())
				if err != nil || len(decoded.Records) != 2 || !decoded.Coverage.UnresolvedFilter ||
					decoded.Records[0].CommentID != report.Some("10") || decoded.Records[1].CommentID != report.Some("100") ||
					decoded.Records[0].PlatformState.Resolved != report.Some(false) || decoded.Records[1].PlatformState.Resolved.Known {
					t.Fatalf("JSON output differs from built report: decoded=%+v err=%v", decoded, err)
				}
			case formatTerminal, formatMarkdown:
				if !strings.Contains(stdout.String(), "Comment identity") ||
					!strings.Contains(stdout.String(), "10") || !strings.Contains(stdout.String(), "100") ||
					!strings.Contains(stdout.String(), "Observed false") || !strings.Contains(stdout.String(), "Unknown") ||
					!strings.Contains(stdout.String(), "Unresolved filter") ||
					!strings.Contains(stdout.String(), "Human review required") {
					t.Fatalf("human output omitted report facts: %s", stdout.String())
				}
			}
		})
	}
	if len(reports) != 3 || !reflect.DeepEqual(reports[0], reports[1]) || !reflect.DeepEqual(reports[0], reports[2]) {
		t.Fatalf("format selection changed the underlying report DTOs: %#v", reports)
	}
}

func TestSyntheticCoordinatorDefaultFormatIsTerminal(t *testing.T) {
	runtime, counters := syntheticInspectRuntime(t)
	counters.rows = syntheticKnownReviewRows()
	var stdout, stderr bytes.Buffer
	if code := runContextWithRuntime(context.Background(), []string{"inspect", "owner/repo#17"}, &stdout, &stderr, runtime); code != 3 {
		t.Fatalf("exit code = %d, want valid partial status 3; stderr=%q", code, stderr.String())
	}
	if stderr.Len() != 0 || !strings.HasPrefix(stdout.String(), "ReviewProof evidence report\n") ||
		!strings.Contains(stdout.String(), "Structural classification") || len(counters.built) != 1 ||
		counters.built[0].Coverage.UnresolvedFilter || len(counters.built[0].Records) != 2 {
		t.Fatalf("default inspect did not publish the terminal view with default filter: stdout=%q stderr=%q report=%+v",
			stdout.String(), stderr.String(), counters.built)
	}
}

func TestSyntheticCoordinatorPartialCollectionSurvivesAllRecordsOmitted(t *testing.T) {
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.rows = []syntheticReviewRow{
				{commentID: "21", resolved: domain.KnownObservation(true)},
				{commentID: "22", resolved: domain.KnownObservation(true)},
			}
			counters.partialCollections = true
			var stdout, stderr bytes.Buffer
			args := []string{"inspect", "owner/repo#17", "--format", string(format), "--unresolved"}
			if code := runContextWithRuntime(context.Background(), args, &stdout, &stderr, runtime); code != 3 {
				t.Fatalf("exit code = %d, want partial status 3; stderr=%q", code, stderr.String())
			}
			if len(counters.built) != 1 || len(counters.built[0].Records) != 0 ||
				counters.built[0].Coverage.ReportStatus != report.ReportPartial ||
				counters.built[0].Coverage.ObservedRecordCount != 2 ||
				counters.built[0].Coverage.OmittedRecordCount != 2 ||
				len(counters.built[0].Coverage.Reasons) == 0 {
				t.Fatalf("filter erased the collection limitation or counts: %+v", counters.built)
			}
			if stderr.Len() != 0 || stdout.Len() == 0 || counters.build.Load() != 1 || counters.budgetReleased.Load() != 1 {
				t.Fatalf("partial empty selection lifecycle mismatch: stderr=%q bytes=%d builder=%d budget-release=%d",
					stderr.String(), stdout.Len(), counters.build.Load(), counters.budgetReleased.Load())
			}
		})
	}
}

func TestSyntheticCoordinatorFatalVisibilityDoesNotBuildOrWriteReport(t *testing.T) {
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.failVisibility = true
			var stdout, stderr bytes.Buffer
			args := []string{"inspect", "owner/repo#17", "--format", string(format)}
			if code := runContextWithRuntime(context.Background(), args, &stdout, &stderr, runtime); code != 1 {
				t.Fatalf("exit code = %d, want fatal inspection failure 1", code)
			}
			if stdout.Len() != 0 || !strings.Contains(stderr.String(), "visibility") ||
				counters.build.Load() != 0 || counters.budgetReleased.Load() != 1 ||
				counters.finalized == nil || len(counters.finalized.Diagnostics()) != 0 {
				t.Fatalf("fatal privacy gate did not stop publication and release owners: stdout=%q stderr=%q build=%d budget-release=%d",
					stdout.String(), stderr.String(), counters.build.Load(), counters.budgetReleased.Load())
			}
		})
	}
}

func TestSyntheticCoordinatorChangedHeadPublishesPartialAcrossFormats(t *testing.T) {
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.changeHead = true
			var stdout, stderr bytes.Buffer
			args := []string{"inspect", "owner/repo#17", "--format", string(format)}
			if code := runContextWithRuntime(context.Background(), args, &stdout, &stderr, runtime); code != 3 {
				t.Fatalf("exit code = %d, want partial status 3; stderr=%q", code, stderr.String())
			}
			if stderr.Len() != 0 || counters.build.Load() != 1 || counters.budgetReleased.Load() != 1 {
				t.Fatalf("partial report lifecycle mismatch: stderr=%q builder=%d budget-release=%d", stderr.String(), counters.build.Load(), counters.budgetReleased.Load())
			}
			switch format {
			case formatJSON:
				decoded, err := report.Decode(stdout.Bytes())
				if err != nil || decoded.Coverage.ReportStatus != report.ReportPartial || decoded.Coverage.HeadConsistency != report.HeadChanged {
					t.Fatalf("JSON partial facts = %+v, %v", decoded.Coverage, err)
				}
			case formatTerminal, formatMarkdown:
				if !strings.Contains(stdout.String(), "Partial") || !strings.Contains(stdout.String(), "Changed") {
					t.Fatalf("human output omitted changed-head partial status: %s", stdout.String())
				}
			}
		})
	}
}

func TestSyntheticCoordinatorFailedHeadRecheckPublishesPartialAcrossFormats(t *testing.T) {
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.rows = syntheticMixedReviewRows()
			counters.failHeadRecheck = true
			var stdout, stderr bytes.Buffer
			args := []string{"inspect", "owner/repo#17", "--format", string(format)}
			if code := runContextWithRuntime(context.Background(), args, &stdout, &stderr, runtime); code != 3 {
				t.Fatalf("exit code = %d, want partial status 3; stderr=%q", code, stderr.String())
			}
			value := counters.built[0]
			if stderr.Len() != 0 || value.Coverage.ReportStatus != report.ReportPartial ||
				value.Coverage.HeadConsistency != report.HeadUnverified || value.RecheckedHeadSHA.Known {
				t.Fatalf("failed head recheck was not represented as partial/unverified: report=%+v stderr=%q", value.Coverage, stderr.String())
			}
		})
	}
}

func TestSyntheticCoordinatorSuccessfulRestartPublishesSecondAttempt(t *testing.T) {
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.allowRestart = true
			var stdout, stderr bytes.Buffer
			args := []string{"inspect", "owner/repo#17", "--format", string(format)}
			if code := runContextWithRuntime(context.Background(), args, &stdout, &stderr, runtime); code != 0 {
				t.Fatalf("exit code = %d, want complete status 0 after stable restart; report=%+v stderr=%q",
					code, counters.built, stderr.String())
			}
			value := counters.built[0]
			if stderr.Len() != 0 || counters.attemptCount != 2 || !counters.restartPerformed ||
				value.Coverage.HeadConsistency != report.HeadMatchedOnRecheck ||
				value.HeadSHA != "abcdefabcdefabcdefabcdefabcdefabcdefabcd" || len(value.Records) != 0 {
				t.Fatalf("report did not use the stable second attempt: attempts=%d restarted=%t report=%+v stderr=%q",
					counters.attemptCount, counters.restartPerformed, value.Coverage, stderr.String())
			}
		})
	}
}

func TestSyntheticCoordinatorCompleteStableEmptyReportAcrossFormats(t *testing.T) {
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			var stdout, stderr bytes.Buffer
			args := []string{"inspect", "owner/repo#17", "--format", string(format)}
			if code := runContextWithRuntime(context.Background(), args, &stdout, &stderr, runtime); code != 0 {
				t.Fatalf("exit code = %d, want complete status 0; stderr=%q", code, stderr.String())
			}
			if stderr.Len() != 0 || len(counters.built) != 1 || counters.built[0].Coverage.ReportStatus != report.ReportComplete ||
				counters.built[0].Coverage.HeadConsistency != report.HeadMatchedOnRecheck || len(counters.built[0].Records) != 0 {
				t.Fatalf("stable empty report was not complete and consistent: report=%+v stderr=%q",
					counters.built, stderr.String())
			}
		})
	}
}

func TestSyntheticCoordinatorPersistentHeadChangeAfterRestartPublishesSecondAttempt(t *testing.T) {
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.rows = syntheticKnownReviewRows()
			counters.allowRestart = true
			counters.persistentHeadChange = true
			var stdout, stderr bytes.Buffer
			args := []string{"inspect", "owner/repo#17", "--format", string(format)}
			if code := runContextWithRuntime(context.Background(), args, &stdout, &stderr, runtime); code != 3 {
				t.Fatalf("exit code = %d, want partial status 3 after persistent head change; stderr=%q", code, stderr.String())
			}
			value := counters.built[0]
			if stderr.Len() != 0 || counters.attemptCount != 2 || !counters.restartPerformed ||
				value.Coverage.HeadConsistency != report.HeadChanged ||
				value.HeadSHA != "abcdefabcdefabcdefabcdefabcdefabcdefabcd" ||
				value.RecheckedHeadSHA != report.Some("fedcbafedcbafedcbafedcbafedcbafedcbafedc") ||
				value.Records[0].Evidence.Classification != report.ClassificationUnknown {
				t.Fatalf("persistent change did not invalidate second-attempt evidence: attempts=%d report=%+v stderr=%q",
					counters.attemptCount, value, stderr.String())
			}
		})
	}
}

func TestSyntheticCoordinatorFatalInitialAcquisitionDoesNotBuildReport(t *testing.T) {
	for _, format := range []outputFormat{formatTerminal, formatJSON, formatMarkdown} {
		t.Run(string(format), func(t *testing.T) {
			runtime, counters := syntheticInspectRuntime(t)
			counters.failInitialAcquisition = true
			var stdout, stderr bytes.Buffer
			args := []string{"inspect", "owner/repo#17", "--format", string(format)}
			if code := runContextWithRuntime(context.Background(), args, &stdout, &stderr, runtime); code != 1 {
				t.Fatalf("exit code = %d, want fatal status 1; stderr=%q", code, stderr.String())
			}
			if stdout.Len() != 0 || counters.build.Load() != 0 || counters.budgetReleased.Load() != 1 ||
				counters.finalized == nil || counters.finalized.Reportable() {
				t.Fatalf("fatal initial acquisition reached report publication or leaked owners: stdout=%q build=%d budget-release=%d",
					stdout.String(), counters.build.Load(), counters.budgetReleased.Load())
			}
		})
	}
}

func TestSyntheticCoordinatorCancellationDuringAcquisitionReleasesOwners(t *testing.T) {
	runtime, counters := syntheticInspectRuntime(t)
	counters.cancelDuringInitialAcquisition = true
	counters.acquisitionStarted = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr bytes.Buffer
	type result struct{ code int }
	finished := make(chan result, 1)
	go func() {
		finished <- result{code: runContextWithRuntime(ctx, []string{"inspect", "owner/repo#17"}, &stdout, &stderr, runtime)}
	}()
	select {
	case <-counters.acquisitionStarted:
		cancel()
	case <-time.After(time.Second):
		cancel()
		<-finished
		t.Fatal("synthetic acquisition did not begin before cancellation")
	}
	if got := <-finished; got.code != 1 {
		t.Fatalf("exit code = %d, want canceled failure 1", got.code)
	}
	if stdout.Len() != 0 || stderr.String() != "inspection canceled\n" || counters.build.Load() != 0 ||
		counters.budgetCreated.Load() != 1 || counters.budgetReleased.Load() != 1 ||
		counters.finalized == nil || counters.provider.viewCreations.Load() != 0 {
		t.Fatalf("acquisition cancellation leaked output, work or owners: stdout=%q stderr=%q build=%d budget=%d/%d views=%d",
			stdout.String(), stderr.String(), counters.build.Load(), counters.budgetCreated.Load(),
			counters.budgetReleased.Load(), counters.provider.viewCreations.Load())
	}
}

func TestSyntheticCoordinatorReportBuildAndWriterFailuresReleaseOwners(t *testing.T) {
	t.Run("report build failure", func(t *testing.T) {
		runtime, counters := syntheticInspectRuntime(t)
		runtime.build = func(result *app.FinalizedResult, _ string, _ bool) (report.Report, error) {
			counters.build.Add(1)
			counters.finalized = result
			return report.Report{}, errors.New("report-build-secret-canary")
		}
		var stdout, stderr bytes.Buffer
		if code := runContextWithRuntime(context.Background(), []string{"inspect", "owner/repo#17"}, &stdout, &stderr, runtime); code != 1 {
			t.Fatalf("exit code = %d, want build failure 1", code)
		}
		if stdout.Len() != 0 || stderr.String() != "inspection report could not be prepared\ndiagnostic stage=report_mapping invariant=report_mapping_failed\n" ||
			strings.Contains(stderr.String(), "report-build-secret-canary") || counters.build.Load() != 1 ||
			counters.budgetReleased.Load() != 1 || counters.finalized == nil || len(counters.finalized.Diagnostics()) != 0 {
			t.Fatalf("build failure leaked output or ownership: stdout=%q stderr=%q counters=%+v", stdout.String(), stderr.String(), counters)
		}
	})
	t.Run("writer failure", func(t *testing.T) {
		runtime, counters := syntheticInspectRuntime(t)
		writer := &limitedWriter{maxPerWrite: 5, failAt: 7, fail: errors.New("stdout-secret-canary")}
		var stderr bytes.Buffer
		if code := runContextWithRuntime(context.Background(), []string{"inspect", "owner/repo#17"}, writer, &stderr, runtime); code != 1 {
			t.Fatalf("exit code = %d, want writer failure 1", code)
		}
		if writer.data.Len() != 7 || stderr.String() != "report output failed\ndiagnostic stage=output_writer invariant=output_writer_failed\n" ||
			strings.Contains(stderr.String(), "stdout-secret-canary") || counters.build.Load() != 1 ||
			counters.budgetReleased.Load() != 1 || counters.finalized == nil || len(counters.finalized.Diagnostics()) != 0 {
			t.Fatalf("writer failure leaked details or owners: stdout=%d stderr=%q counters=%+v", writer.data.Len(), stderr.String(), counters)
		}
	})
}

func TestCLIPreparationDiagnosticsClassifyAndSanitizeRendererAndSerializerFailures(t *testing.T) {
	t.Run("human renderer", func(t *testing.T) {
		runtime, counters := syntheticInspectRuntime(t)
		runtime.renderTerminal = func(report.Report) (string, error) {
			return "", errors.New("private-path-canary comment-body-canary")
		}
		stdout, stderr, code := runStructuralCLI(t, runtime, formatTerminal)
		want := "inspection report could not be prepared\n" +
			"diagnostic stage=human_rendering invariant=human_rendering_failed\n"
		if code != 1 || stdout != "" || stderr != want || strings.Contains(stderr, "canary") {
			t.Fatalf("renderer diagnostic leaked details or stdout: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		assertSyntheticOwnershipReleased(t, counters, true)
	})
	t.Run("serializer", func(t *testing.T) {
		runtime, counters := syntheticInspectRuntime(t)
		runtime.marshal = func(report.Report) ([]byte, error) {
			return nil, errors.New("header-canary raw-record-canary")
		}
		stdout, stderr, code := runStructuralCLI(t, runtime, formatJSON)
		want := "inspection report could not be prepared\n" +
			"diagnostic stage=serialization invariant=serialization_failed\n"
		if code != 1 || stdout != "" || stderr != want || strings.Contains(stderr, "canary") {
			t.Fatalf("serializer diagnostic leaked details or stdout: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		assertSyntheticOwnershipReleased(t, counters, true)
	})
}

type syntheticInspectCounters struct {
	auth                           atomic.Int32
	build                          atomic.Int32
	compose                        atomic.Int32
	budgetCreated                  atomic.Int32
	budgetReleased                 atomic.Int32
	built                          []report.Report
	reconciled                     []app.LogicalReviewRecord
	finalized                      *app.FinalizedResult
	attemptCount                   int
	restartPerformed               bool
	provider                       *syntheticProvider
	rows                           []syntheticReviewRow
	attemptRows                    [][]syntheticReviewRow
	requestDiagnostics             []github.RequestDiagnostic
	retained                       *syntheticRetainedLedger
	accounting                     app.InvocationRequestAccounting
	failVisibility                 bool
	failHeadRecheck                bool
	failFinalHeadCall              int
	failInitialAcquisition         bool
	initialAcquisitionFailure      ports.AcquisitionFailureKind
	initialFailureOperation        github.Operation
	priorRecoverableRequestCount   int
	invalidInitialIdentity         bool
	cancelDuringInitialAcquisition bool
	acquisitionStarted             chan struct{}
	partialCollections             bool
	changeHead                     bool
	allowRestart                   bool
	persistentHeadChange           bool
}

type syntheticReviewRow struct {
	commentID              string
	resolved               domain.Observation[bool]
	outdated               domain.Observation[bool]
	hasAuthorReply         bool
	hasUnknownParentReply  bool
	hasMissingParentReply  bool
	hasUnknownAuthorReply  bool
	replyParentNodeID      string
	useReplyNodeID         bool
	replyNodeID            domain.Observation[string]
	useReplyParent         bool
	replyParent            domain.Observation[string]
	rootIdentityConflict   bool
	useRootNodeID          bool
	rootNodeID             domain.Observation[string]
	graphRootAuthor        string
	useGraphAnchorLine     bool
	graphAnchorLine        int64
	extraGraphComments     []ports.ReviewThreadCommentObservation
	graphDBIDErrorAffected bool
	evidence               *syntheticEvidenceFixture
}

func syntheticMixedReviewRows() []syntheticReviewRow {
	return []syntheticReviewRow{
		{commentID: "2", resolved: domain.KnownObservation(true), outdated: domain.KnownObservation(false)},
		{commentID: "10", resolved: domain.KnownObservation(false), outdated: domain.KnownObservation(false), hasAuthorReply: true},
		{commentID: "100", resolved: domain.NullObservation[bool](), outdated: domain.KnownObservation(false)},
	}
}

func syntheticKnownReviewRows() []syntheticReviewRow {
	return []syntheticReviewRow{
		{commentID: "21", resolved: domain.KnownObservation(false), outdated: domain.KnownObservation(false)},
		{commentID: "22", resolved: domain.KnownObservation(true), outdated: domain.KnownObservation(false)},
	}
}

func syntheticInspectRuntime(t *testing.T) (inspectRuntime, *syntheticInspectCounters) {
	t.Helper()
	counters := &syntheticInspectCounters{retained: newSyntheticRetainedLedger(32 << 20)}
	runtime := testInspectRuntime()
	runtime.authenticate = func(ctx context.Context) (github.Credential, error) {
		counters.auth.Add(1)
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("synthetic authentication did not receive a deadline")
		}
		return github.Credential{}, nil
	}
	runtime.newBudget = func(deadline time.Time) (invocationBudgetOwner, error) {
		counters.budgetCreated.Add(1)
		return &syntheticInvocationBudget{
			deadline: deadline,
			comments: ports.NewReviewCommentAdmission(),
			threads:  ports.NewReviewThreadAdmission(),
			counters: counters, retained: counters.retained,
		}, nil
	}
	runtime.compose = func(_ github.Credential, budget invocationBudgetOwner) (inspectionCoordinator, error) {
		counters.compose.Add(1)
		shared, ok := budget.(*syntheticInvocationBudget)
		if !ok {
			return nil, errors.New("test budget type mismatch")
		}
		target, err := domain.NewTarget("owner", "repo", 17)
		if err != nil {
			return nil, err
		}
		provider, err := newSyntheticProvider(t, target, shared)
		if err != nil {
			return nil, err
		}
		provider.failVisibility = counters.failVisibility
		provider.changeHead = counters.changeHead
		provider.failHeadRecheck = counters.failHeadRecheck
		provider.failFinalHeadCall = counters.failFinalHeadCall
		provider.failInitialAcquisition = counters.failInitialAcquisition
		provider.initialAcquisitionFailure = counters.initialAcquisitionFailure
		provider.initialFailureOperation = counters.initialFailureOperation
		provider.priorRecoverableRequestCount = counters.priorRecoverableRequestCount
		provider.invalidInitialIdentity = counters.invalidInitialIdentity
		provider.cancelDuringInitialAcquisition = counters.cancelDuringInitialAcquisition
		provider.acquisitionStarted = counters.acquisitionStarted
		provider.partialCollections = counters.partialCollections
		provider.allowRestart = counters.allowRestart
		provider.persistentHeadChange = counters.persistentHeadChange
		provider.rows = append([]syntheticReviewRow(nil), counters.rows...)
		provider.attemptRows = cloneSyntheticAttemptRows(counters.attemptRows)
		if len(provider.attemptRows) == 0 {
			provider.attemptRows = [][]syntheticReviewRow{provider.rows, provider.rows}
		}
		counters.provider = provider
		shared.provider = provider
		dependencies := app.InspectDependencies{
			PRSource: provider, ReviewComments: provider, ReviewThreads: provider,
			Comparisons: provider, Blobs: provider,
			Admission:  syntheticReconciliationAdmission{ledger: counters.retained},
			Invocation: shared, Clock: &syntheticInspectClock{},
		}
		coordinator, err := app.NewConsistencyCoordinator(app.ConsistencyDependencies{Inspect: dependencies, FinalSource: provider})
		if err != nil {
			return nil, err
		}
		return syntheticTrackingCoordinator{coordinator: coordinator, counters: counters}, nil
	}
	runtime.build = func(result *app.FinalizedResult, version string, unresolved bool) (report.Report, error) {
		counters.build.Add(1)
		counters.finalized = result
		for index := 0; index < result.RecordCount(); index++ {
			attemptRecord, exists := result.RecordAt(index)
			if !exists {
				return report.Report{}, errors.New("synthetic result record is unavailable")
			}
			counters.reconciled = append(counters.reconciled, attemptRecord.Review())
		}
		value, err := report.Build(result, version, unresolved)
		if err == nil {
			counters.built = append(counters.built, value)
		}
		return value, err
	}
	runtime.renderTerminal = report.RenderTerminal
	runtime.renderMarkdown = report.RenderMarkdown
	return runtime, counters
}

type syntheticInvocationBudget struct {
	deadline time.Time
	requests atomic.Int64
	comments ports.ReviewCommentAdmission
	threads  ports.ReviewThreadAdmission
	attempt  atomic.Int32
	provider *syntheticProvider
	counters *syntheticInspectCounters
	retained *syntheticRetainedLedger
	released atomic.Bool
}

func (budget *syntheticInvocationBudget) Deadline() time.Time { return budget.deadline }
func (budget *syntheticInvocationBudget) RequestCount() int   { return int(budget.requests.Load()) }
func (budget *syntheticInvocationBudget) ReviewCommentAdmission() ports.ReviewCommentAdmission {
	return budget.comments
}
func (budget *syntheticInvocationBudget) ReviewThreadAdmission() ports.ReviewThreadAdmission {
	return budget.threads
}
func (budget *syntheticInvocationBudget) AttemptIndex() int { return int(budget.attempt.Load()) }
func (budget *syntheticInvocationBudget) RestartFits(ctx context.Context, _ int, _ time.Duration) bool {
	return ctx.Err() == nil && budget.counters.allowRestart && budget.AttemptIndex() == 0
}
func (budget *syntheticInvocationBudget) BeginNextAttempt(ctx context.Context, _ int, _ time.Duration) error {
	if ctx.Err() != nil || !budget.counters.allowRestart || !budget.attempt.CompareAndSwap(0, 1) {
		return errors.New("synthetic restart is unavailable")
	}
	return nil
}
func (budget *syntheticInvocationBudget) Diagnostics() []github.RequestDiagnostic {
	return append([]github.RequestDiagnostic(nil), budget.counters.requestDiagnostics...)
}
func (budget *syntheticInvocationBudget) Release() {
	if budget == nil || !budget.released.CompareAndSwap(false, true) {
		return
	}
	used, reservations, releases, peak := budget.retained.snapshot()
	if budget.provider == nil || budget.provider.viewReleases.Load() != budget.provider.viewCreations.Load() ||
		budget.comments.Admitted() != budget.provider.expectedCommentAdmissions.Load() ||
		budget.threads.Admitted() != budget.provider.expectedThreadAdmissions.Load() ||
		used != 0 || reservations != releases || budget.counters.finalized == nil ||
		budget.counters.finalized.Reportable() || budget.counters.finalized.Finalization() != app.FinalizationUnknown ||
		budget.counters.accounting.Total != int(budget.requests.Load()) || peak > budget.retained.limit {
		budget.counters.budgetReleased.Add(-1000)
		return
	}
	budget.counters.budgetReleased.Add(1)
}

type syntheticInspectClock struct{ calls atomic.Int64 }

func (clock *syntheticInspectClock) Now() time.Time {
	return time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC).Add(time.Duration(clock.calls.Add(1)) * time.Second)
}

type syntheticTrackingCoordinator struct {
	coordinator *app.ConsistencyCoordinator
	counters    *syntheticInspectCounters
}

func (coordinator syntheticTrackingCoordinator) Inspect(ctx context.Context, target domain.Target) *app.FinalizedResult {
	result := coordinator.coordinator.Inspect(ctx, target)
	coordinator.counters.finalized = result
	coordinator.counters.attemptCount = result.AttemptCount()
	coordinator.counters.restartPerformed = result.RestartPerformed()
	coordinator.counters.accounting = result.InvocationRequests()
	return result
}

type syntheticProvider struct {
	t                              testing.TB
	target                         domain.Target
	repository                     ports.PublicRepositoryIdentity
	identity                       ports.PRIdentity
	restartIdentity                ports.PRIdentity
	budget                         *syntheticInvocationBudget
	viewCreations                  atomic.Int32
	viewReleases                   atomic.Int32
	finalHeadCalls                 atomic.Int32
	rows                           []syntheticReviewRow
	attemptRows                    [][]syntheticReviewRow
	expectedCommentAdmissions      atomic.Uint64
	expectedThreadAdmissions       atomic.Uint64
	comparisonCalls                atomic.Int32
	fileCalls                      atomic.Int32
	failVisibility                 bool
	failHeadRecheck                bool
	failFinalHeadCall              int
	failInitialAcquisition         bool
	initialAcquisitionFailure      ports.AcquisitionFailureKind
	initialFailureOperation        github.Operation
	priorRecoverableRequestCount   int
	invalidInitialIdentity         bool
	cancelDuringInitialAcquisition bool
	acquisitionStarted             chan struct{}
	partialCollections             bool
	changeHead                     bool
	allowRestart                   bool
	persistentHeadChange           bool
}

func newSyntheticProvider(t *testing.T, target domain.Target, budget *syntheticInvocationBudget) (*syntheticProvider, error) {
	t.Helper()
	repository, err := ports.NewPublicRepositoryIdentity(target)
	if err != nil {
		return nil, err
	}
	sha, err := domain.ParseSHA("0123456789abcdef0123456789abcdef01234567")
	if err != nil {
		return nil, err
	}
	author, err := ports.NewAuthorLogin("owner")
	if err != nil {
		return nil, err
	}
	observed := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	pr, err := ports.NewPRObservation(target, ports.PRStateOpen, author, sha, observed)
	if err != nil {
		return nil, err
	}
	identity, err := ports.NewPRIdentity(repository, pr)
	if err != nil {
		return nil, err
	}
	restartSHA, err := domain.ParseSHA("abcdefabcdefabcdefabcdefabcdefabcdefabcd")
	if err != nil {
		return nil, err
	}
	restartPR, err := ports.NewPRObservation(target, ports.PRStateOpen, author, restartSHA, observed.Add(time.Second))
	if err != nil {
		return nil, err
	}
	restartIdentity, err := ports.NewPRIdentity(repository, restartPR)
	if err != nil {
		return nil, err
	}
	return &syntheticProvider{
		t: t, target: target, repository: repository, identity: identity, restartIdentity: restartIdentity, budget: budget,
	}, nil
}

func (provider *syntheticProvider) GetPR(ctx context.Context, target domain.Target) (ports.PRIdentity, error) {
	if target != provider.target {
		provider.budget.requests.Add(1)
		return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
	}
	if provider.cancelDuringInitialAcquisition {
		close(provider.acquisitionStarted)
		<-ctx.Done()
		return ports.PRIdentity{}, ports.NewAcquisitionError(ports.FailureCanceled)
	}
	if provider.failInitialAcquisition {
		failure := provider.initialAcquisitionFailure
		if failure == "" {
			failure = ports.FailureAuthenticationRejected
		}
		if provider.initialFailureOperation == github.OperationPullRequest {
			provider.budget.requests.Add(2)
		} else {
			provider.budget.requests.Add(1)
		}
		return ports.PRIdentity{}, ports.NewAcquisitionError(failure)
	}
	if provider.priorRecoverableRequestCount > 0 {
		provider.budget.requests.Add(int64(provider.priorRecoverableRequestCount))
	}
	provider.budget.requests.Add(2)
	if provider.invalidInitialIdentity {
		return ports.PRIdentity{}, nil
	}
	if provider.budget.AttemptIndex() == 1 {
		return provider.restartIdentity, nil
	}
	return provider.identity, nil
}
func (provider *syntheticProvider) GetFinalPR(_ context.Context, target domain.Target) (ports.PRObservation, error) {
	provider.budget.requests.Add(1)
	if target != provider.target {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
	}
	call := provider.finalHeadCalls.Add(1)
	if provider.failHeadRecheck || provider.failFinalHeadCall > 0 && int(call) == provider.failFinalHeadCall {
		return ports.PRObservation{}, ports.NewAcquisitionError(ports.FailureTransientTransport)
	}
	finalHead := provider.identity.HeadSHA()
	if provider.allowRestart {
		if call == 1 {
			finalHead = provider.restartIdentity.HeadSHA()
		} else if provider.persistentHeadChange {
			finalHead, _ = domain.ParseSHA("fedcbafedcbafedcbafedcbafedcbafedcbafedc")
		} else {
			finalHead = provider.restartIdentity.HeadSHA()
		}
	} else if provider.changeHead {
		finalHead = provider.restartIdentity.HeadSHA()
	}
	return ports.NewPRObservation(target, ports.PRStateOpen, provider.identity.Author(), finalHead,
		provider.identity.ObservedAt().Add(2*time.Second))
}
func (provider *syntheticProvider) GetFinalRepository(_ context.Context, target domain.Target) (ports.PublicRepositoryIdentity, error) {
	provider.budget.requests.Add(1)
	if target != provider.target {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailureInvalidTarget)
	}
	if provider.failVisibility {
		return ports.PublicRepositoryIdentity{}, ports.NewAcquisitionError(ports.FailurePrivateRepository)
	}
	return provider.repository, nil
}
func (provider *syntheticProvider) ListReviewComments(_ context.Context, identity ports.PRIdentity) (ports.ReviewCommentsView, error) {
	return provider.commentsView(identity)
}
func (provider *syntheticProvider) ListReviewCommentsWithAdmission(_ context.Context, identity ports.PRIdentity, admission ports.ReviewCommentAdmission) (ports.ReviewCommentsView, error) {
	provider.budget.requests.Add(1)
	rows := provider.rowsFor(identity)
	for range rows {
		if admission.Admit() != ports.ReviewCommentAdmissionAdmitted {
			view, err := provider.commentsView(identity)
			if err != nil {
				return nil, err
			}
			return view, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
		provider.expectedCommentAdmissions.Add(1)
	}
	return provider.commentsView(identity)
}
func (provider *syntheticProvider) ListReviewThreads(_ context.Context, identity ports.PRIdentity) (ports.ReviewThreadsView, error) {
	return provider.threadsView(identity)
}
func (provider *syntheticProvider) ListReviewThreadsWithAdmission(_ context.Context, identity ports.PRIdentity, _ ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
	return provider.threadsView(identity)
}
func (provider *syntheticProvider) ListReviewThreadsWithAdmissions(_ context.Context, identity ports.PRIdentity,
	threadAdmission ports.ReviewThreadAdmission, commentAdmission ports.ReviewCommentAdmission) (ports.ReviewThreadsView, error) {
	provider.budget.requests.Add(1)
	for _, row := range provider.rowsFor(identity) {
		if threadAdmission.Admit() != ports.ReviewThreadAdmissionAdmitted {
			view, err := provider.threadsView(identity)
			if err != nil {
				return nil, err
			}
			return view, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
		}
		provider.expectedThreadAdmissions.Add(1)
		commentCount := 1 + len(row.extraGraphComments)
		for _, included := range []bool{row.hasAuthorReply, row.hasUnknownParentReply, row.hasMissingParentReply,
			row.hasUnknownAuthorReply, row.replyParentNodeID != "", row.rootIdentityConflict} {
			if included {
				commentCount++
			}
		}
		for range commentCount {
			if commentAdmission.Admit() != ports.ReviewCommentAdmissionAdmitted {
				view, err := provider.threadsView(identity)
				if err != nil {
					return nil, err
				}
				return view, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
			}
			provider.expectedCommentAdmissions.Add(1)
		}
	}
	return provider.threadsView(identity)
}

func (provider *syntheticProvider) collectionProvenance(identity ports.PRIdentity) ports.ReviewCollectionProvenance {
	started := identity.ObservedAt()
	return ports.ReviewCollectionProvenance{
		Identity: identity, PinnedHead: domain.KnownObservation(identity.HeadSHA()),
		PinnedObservedAt: identity.ObservedAt(), CaptureStartedAt: started, CaptureFinishedAt: started.Add(time.Second),
	}
}
func (provider *syntheticProvider) commentsView(identity ports.PRIdentity) (*syntheticCommentsView, error) {
	reviewer, _ := ports.NewAuthorLogin("reviewer")
	rows := provider.rowsFor(identity)
	items := make([]ports.ReviewCommentObservation, 0, len(rows))
	for index, row := range rows {
		anchor := syntheticReviewAnchor(identity, row, index)
		items = append(items, ports.ReviewCommentObservation{
			RESTID:    domain.KnownObservation(row.commentID),
			NodeID:    domain.KnownObservation("COMMENT_NODE_" + row.commentID),
			Relation:  ports.ReviewCommentRelationRoot,
			Author:    domain.KnownObservation(reviewer),
			CreatedAt: domain.KnownObservation(identity.ObservedAt().Add(time.Duration(index+1) * time.Minute)),
			Anchor:    anchor,
		})
	}
	lease, err := provider.reserveSyntheticView(int64(128 + len(items)*256))
	if err != nil {
		return nil, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
	}
	provider.viewCreations.Add(1)
	return &syntheticCommentsView{provider: provider, identity: identity, items: items, lease: lease}, nil
}
func (provider *syntheticProvider) threadsView(identity ports.PRIdentity) (*syntheticThreadsView, error) {
	reviewer, _ := ports.NewAuthorLogin("reviewer")
	owner, _ := ports.NewAuthorLogin("owner")
	rows := provider.rowsFor(identity)
	threads := make([]ports.ReviewThreadObservation, 0, len(rows))
	comments := make([]ports.ReviewThreadCommentObservation, 0, len(rows)*2)
	for index, row := range rows {
		anchor := syntheticReviewAnchor(identity, row, index)
		fields := anchor.Fields
		threadID := "THREAD_" + row.commentID
		rootNodeID := "COMMENT_NODE_" + row.commentID
		if row.useRootNodeID && row.rootNodeID.Known() {
			rootNodeID = row.rootNodeID.Value
		}
		rootNodeObservation := domain.KnownObservation(rootNodeID)
		if row.useRootNodeID {
			rootNodeObservation = row.rootNodeID
		}
		threads = append(threads, ports.ReviewThreadObservation{
			NodeID:            domain.KnownObservation(threadID),
			Resolved:          row.resolved,
			Outdated:          row.outdated,
			Path:              fields.Path,
			SubjectType:       domain.KnownObservation("LINE"),
			DiffSide:          domain.KnownObservation("RIGHT"),
			StartDiffSide:     domain.KnownObservation("RIGHT"),
			OriginalLine:      fields.OriginalLine,
			OriginalStartLine: fields.OriginalStartLine,
		})
		if row.useGraphAnchorLine {
			threads[len(threads)-1].OriginalLine = domain.KnownObservation(row.graphAnchorLine)
			threads[len(threads)-1].OriginalStartLine = domain.KnownObservation(row.graphAnchorLine)
		}
		createdAt := identity.ObservedAt().Add(time.Duration(index+1) * time.Minute)
		rootAuthor := reviewer
		if row.graphRootAuthor != "" {
			var err error
			rootAuthor, err = ports.NewAuthorLogin(row.graphRootAuthor)
			if err != nil {
				return nil, ports.NewReviewCollectionError(ports.CollectionFailureInvalidResponse, "", false)
			}
		}
		comments = append(comments, ports.ReviewThreadCommentObservation{
			ThreadID:      domain.KnownObservation(threadID),
			NodeID:        rootNodeObservation,
			DatabaseID:    domain.KnownObservation(row.commentID),
			Author:        domain.KnownObservation(rootAuthor),
			CreatedAt:     domain.KnownObservation(createdAt),
			ReplyToNodeID: domain.NullObservation[string](),
		})
		if row.graphDBIDErrorAffected {
			comments[len(comments)-1].DatabaseID = domain.ErrorAffectedObservation[string]()
		}
		if row.rootIdentityConflict {
			conflict := comments[len(comments)-1]
			conflict.DatabaseID = domain.KnownObservation("8" + row.commentID)
			comments = append(comments, conflict)
		}
		if row.hasAuthorReply {
			replyNodeID := domain.KnownObservation("REPLY_NODE_" + row.commentID)
			replyParent := domain.KnownObservation(rootNodeID)
			if row.useReplyNodeID {
				replyNodeID = row.replyNodeID
			}
			if row.useReplyParent {
				replyParent = row.replyParent
			}
			comments = append(comments, ports.ReviewThreadCommentObservation{
				ThreadID:      domain.KnownObservation(threadID),
				NodeID:        replyNodeID,
				DatabaseID:    domain.KnownObservation("9" + row.commentID),
				Author:        domain.KnownObservation(owner),
				CreatedAt:     domain.KnownObservation(createdAt.Add(time.Second)),
				ReplyToNodeID: replyParent,
			})
		}
		if row.hasUnknownParentReply {
			comments = append(comments, ports.ReviewThreadCommentObservation{
				ThreadID:      domain.KnownObservation(threadID),
				NodeID:        domain.KnownObservation("UNKNOWN_REPLY_NODE_" + row.commentID),
				DatabaseID:    domain.KnownObservation("8" + row.commentID),
				Author:        domain.KnownObservation(owner),
				CreatedAt:     domain.KnownObservation(createdAt.Add(2 * time.Second)),
				ReplyToNodeID: domain.ErrorAffectedObservation[string](),
			})
		}
		if row.hasMissingParentReply {
			comments = append(comments, ports.ReviewThreadCommentObservation{
				ThreadID:      domain.KnownObservation(threadID),
				NodeID:        domain.KnownObservation("MISSING_REPLY_NODE_" + row.commentID),
				DatabaseID:    domain.KnownObservation("7" + row.commentID),
				Author:        domain.KnownObservation(owner),
				CreatedAt:     domain.KnownObservation(createdAt.Add(3 * time.Second)),
				ReplyToNodeID: domain.MissingObservation[string](),
			})
		}
		if row.hasUnknownAuthorReply {
			comments = append(comments, ports.ReviewThreadCommentObservation{
				ThreadID:      domain.KnownObservation(threadID),
				NodeID:        domain.KnownObservation("UNKNOWN_AUTHOR_REPLY_NODE_" + row.commentID),
				DatabaseID:    domain.KnownObservation("6" + row.commentID),
				Author:        domain.UnknownObservation[ports.AuthorLogin](),
				CreatedAt:     domain.KnownObservation(createdAt.Add(4 * time.Second)),
				ReplyToNodeID: domain.KnownObservation(rootNodeID),
			})
		}
		if row.replyParentNodeID != "" {
			comments = append(comments, ports.ReviewThreadCommentObservation{
				ThreadID:      domain.KnownObservation(threadID),
				NodeID:        domain.KnownObservation("CROSS_THREAD_REPLY_NODE_" + row.commentID),
				DatabaseID:    domain.KnownObservation("5" + row.commentID),
				Author:        domain.KnownObservation(owner),
				CreatedAt:     domain.KnownObservation(createdAt.Add(5 * time.Second)),
				ReplyToNodeID: domain.KnownObservation(row.replyParentNodeID),
			})
		}
		comments = append(comments, row.extraGraphComments...)
	}
	lease, err := provider.reserveSyntheticView(int64(128 + len(threads)*256 + len(comments)*192))
	if err != nil {
		return nil, ports.NewReviewCollectionError(ports.CollectionFailureResourceLimit, "", false)
	}
	provider.viewCreations.Add(1)
	return &syntheticThreadsView{provider: provider, identity: identity, threads: threads, comments: comments, lease: lease}, nil
}

type syntheticCommentsView struct {
	provider *syntheticProvider
	identity ports.PRIdentity
	released atomic.Bool
	items    []ports.ReviewCommentObservation
	lease    ports.ReconciliationLease
}

func (view *syntheticCommentsView) Retained() bool { return !view.released.Load() }
func (view *syntheticCommentsView) Provenance() ports.ReviewCollectionProvenance {
	return view.provider.collectionProvenance(view.identity)
}
func (view *syntheticCommentsView) Coverage() ports.CollectionCoverage {
	if view.provider.partialCollections {
		return ports.CollectionCoveragePartial
	}
	return ports.CollectionCoverageComplete
}
func (view *syntheticCommentsView) Counts() ports.ReviewCommentCounts {
	count := int64(len(view.items))
	return ports.ReviewCommentCounts{
		AdmissionTracked: true, RawCommentObservations: count, AdmittedCommentObservations: count,
		NormalizedObservations: count, UsableObservations: count, RetainedObservations: count, KnownRoots: count,
	}
}
func (view *syntheticCommentsView) Issues() []ports.CollectionIssue { return nil }
func (view *syntheticCommentsView) ObservationCount() int           { return len(view.items) }
func (view *syntheticCommentsView) ObservationAt(index int) (ports.ReviewCommentObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.items) {
		return ports.ReviewCommentObservation{}, false
	}
	return view.items[index], true
}
func (view *syntheticCommentsView) Release() {
	if view.released.CompareAndSwap(false, true) {
		view.items = nil
		view.lease.Release()
		view.provider.viewReleases.Add(1)
	}
}

type syntheticThreadsView struct {
	provider *syntheticProvider
	identity ports.PRIdentity
	released atomic.Bool
	threads  []ports.ReviewThreadObservation
	comments []ports.ReviewThreadCommentObservation
	lease    ports.ReconciliationLease
}

func (view *syntheticThreadsView) Retained() bool { return !view.released.Load() }
func (view *syntheticThreadsView) Provenance() ports.ReviewCollectionProvenance {
	return view.provider.collectionProvenance(view.identity)
}
func (view *syntheticThreadsView) Coverage() ports.CollectionCoverage {
	if view.provider.partialCollections {
		return ports.CollectionCoveragePartial
	}
	return ports.CollectionCoverageComplete
}
func (view *syntheticThreadsView) OuterCoverage() ports.EnumerationCoverage {
	if view.provider.partialCollections {
		return ports.EnumerationCoveragePartial
	}
	return ports.EnumerationCoverageComplete
}
func (view *syntheticThreadsView) Counts() ports.ReviewThreadCounts {
	threadCount := int64(len(view.threads))
	commentCount := int64(len(view.comments))
	replyCount := max(int64(0), commentCount-threadCount)
	return ports.ReviewThreadCounts{
		ThreadAdmissionTracked: true, RawThreadObservations: threadCount,
		AdmittedThreadObservations: threadCount, NormalizedThreadObservations: threadCount,
		UsableThreadObservations: threadCount, RetainedThreadObservations: threadCount,
		AdmissionTracked: true, RawCommentObservations: commentCount, AdmittedCommentObservations: commentCount,
		NormalizedObservations: commentCount, RetainedCommentObservations: commentCount,
		KnownRoots: threadCount, KnownReplies: replyCount, CompleteNestedConnections: threadCount,
	}
}
func (view *syntheticThreadsView) Issues() []ports.CollectionIssue { return nil }
func (view *syntheticThreadsView) ThreadCount() int                { return len(view.threads) }
func (view *syntheticThreadsView) ThreadAt(index int) (ports.ReviewThreadObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.threads) {
		return ports.ReviewThreadObservation{}, false
	}
	return view.threads[index], true
}
func (view *syntheticThreadsView) NestedCoverage(int) ports.EnumerationCoverage {
	if view.provider.partialCollections {
		return ports.EnumerationCoveragePartial
	}
	return ports.EnumerationCoverageComplete
}
func (view *syntheticThreadsView) CommentCount() int { return len(view.comments) }
func (view *syntheticThreadsView) CommentAt(index int) (ports.ReviewThreadCommentObservation, bool) {
	if !view.Retained() || index < 0 || index >= len(view.comments) {
		return ports.ReviewThreadCommentObservation{}, false
	}
	return view.comments[index], true
}
func (view *syntheticThreadsView) PRObservationCount() int { return 1 }
func (view *syntheticThreadsView) PRObservationAt(index int) (ports.PullRequestThreadObservation, bool) {
	if index != 0 {
		return ports.PullRequestThreadObservation{}, false
	}
	return ports.PullRequestThreadObservation{
		Page: 1, NodeID: domain.KnownObservation("PULL_REQUEST_NODE"),
		HeadSHA: domain.KnownObservation(view.identity.HeadSHA()),
	}, true
}
func (view *syntheticThreadsView) Release() {
	if view.released.CompareAndSwap(false, true) {
		view.threads = nil
		view.comments = nil
		view.lease.Release()
		view.provider.viewReleases.Add(1)
	}
}

type syntheticReconciliationAdmission struct{ ledger *syntheticRetainedLedger }

func (admission syntheticReconciliationAdmission) Reserve(size int64) (ports.ReconciliationLease, error) {
	if admission.ledger == nil {
		return nil, ports.ErrReconciliationAdmission
	}
	return admission.ledger.Reserve(size)
}

func TestOfflineExecutableEntryPoint(t *testing.T) {
	directory := t.TempDir()
	name := "reviewproof"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	executable := filepath.Join(directory, name)
	build := exec.Command("go", "build", "-o", executable, "../..")
	build.Env = testBuildEnvironment()
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("offline executable build failed: %v\n%s", err, output)
	}
	t.Logf("offline executable built: path=%s OS/architecture=%s/%s", executable, runtime.GOOS, runtime.GOARCH)
	path := t.TempDir()
	run := func(args ...string) (int, string, string) {
		command := exec.Command(executable, args...)
		command.Env = offlineProcessEnvironment(path)
		var stdout, stderr bytes.Buffer
		command.Stdout, command.Stderr = &stdout, &stderr
		err := command.Run()
		if err == nil {
			return 0, stdout.String(), stderr.String()
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("could not execute offline binary: %v", err)
		}
		return exit.ExitCode(), stdout.String(), stderr.String()
	}
	for _, test := range []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "help", args: []string{"--help"}, wantStdout: helpText},
		{name: "version", args: []string{"--version"}, wantStdout: versionText},
		{name: "invalid target", args: []string{"inspect", "owner/repo#0"}, wantCode: 2, wantStderr: inspectUsageDiagnostic},
		{name: "safe authentication failure", args: []string{"inspect", "owner/repo#17"}, wantCode: 1, wantStderr: "GitHub CLI was not found\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			code, stdout, stderr := run(test.args...)
			t.Logf("command=reviewproof %s expected=(%d,%q,%q) actual=(%d,%q,%q)",
				strings.Join(test.args, " "), test.wantCode, test.wantStdout, test.wantStderr, code, stdout, stderr)
			if code != test.wantCode || stdout != test.wantStdout || stderr != test.wantStderr {
				t.Fatalf("process result = (%d, %q, %q), want (%d, %q, %q)", code, stdout, stderr, test.wantCode, test.wantStdout, test.wantStderr)
			}
		})
	}
}

func offlineProcessEnvironment(path string) []string {
	var environment []string
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "GH_") || upper == "GITHUB_TOKEN" ||
			upper == "GITHUB_ENTERPRISE_TOKEN" || upper == "PATH" || upper == "GOTOOLCHAIN" {
			continue
		}
		environment = append(environment, entry)
	}
	return append(environment, "PATH="+path, "GOTOOLCHAIN=local")
}

func testInspectRuntime() inspectRuntime {
	return inspectRuntime{
		now:          time.Now,
		authenticate: github.Authenticate,
		newBudget:    newProductionInvocationBudget,
		compose: func(github.Credential, invocationBudgetOwner) (inspectionCoordinator, error) {
			return nil, nil
		},
		build:          report.Build,
		marshal:        report.Marshal,
		renderTerminal: report.RenderTerminal,
		renderMarkdown: report.RenderMarkdown,
	}
}

type unusedInspectionCoordinator struct{}

func (unusedInspectionCoordinator) Inspect(context.Context, domain.Target) *app.FinalizedResult {
	return nil
}
