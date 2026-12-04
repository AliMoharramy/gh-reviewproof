package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/AliMoharramy/gh-reviewproof/internal/app"
	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/github"
	"github.com/AliMoharramy/gh-reviewproof/internal/report"
)

const invocationLimit = 60 * time.Second

type inspectionCoordinator interface {
	Inspect(context.Context, domain.Target) *app.FinalizedResult
}

type invocationBudgetOwner interface {
	app.InvocationBudget
	Release()
}

type inspectRuntime struct {
	now            func() time.Time
	authenticate   func(context.Context) (github.Credential, error)
	newBudget      func(time.Time) (invocationBudgetOwner, error)
	compose        func(github.Credential, invocationBudgetOwner) (inspectionCoordinator, error)
	build          func(*app.FinalizedResult, string, bool) (report.Report, error)
	marshal        func(report.Report) ([]byte, error)
	renderTerminal func(report.Report) (string, error)
	renderMarkdown func(report.Report) (string, error)
}

func productionInspectRuntime() inspectRuntime {
	return inspectRuntime{
		now:          time.Now,
		authenticate: github.Authenticate,
		newBudget:    newProductionInvocationBudget,
		compose: func(credential github.Credential, budget invocationBudgetOwner) (inspectionCoordinator, error) {
			return composeProductionCoordinator(credential, budget)
		},
		build:          report.Build,
		marshal:        report.Marshal,
		renderTerminal: report.RenderTerminal,
		renderMarkdown: report.RenderMarkdown,
	}
}

type systemInspectClock struct{}

func (systemInspectClock) Now() time.Time { return time.Now() }

func newProductionInvocationBudget(deadline time.Time) (invocationBudgetOwner, error) {
	return github.NewInvocationBudget(deadline)
}

func composeProductionCoordinator(credential github.Credential, budget invocationBudgetOwner) (inspectionCoordinator, error) {
	githubBudget, ok := budget.(*github.InvocationBudget)
	if !ok || githubBudget == nil {
		return nil, errors.New("invalid invocation budget")
	}
	client, err := github.NewClient(credential, ToolVersion, githubBudget)
	credential = github.Credential{}
	if err != nil {
		return nil, err
	}
	identity, err := github.NewIdentitySource(client)
	if err != nil {
		return nil, err
	}
	comparison, err := github.NewComparisonAdapter(client)
	if err != nil {
		return nil, err
	}
	blobs, err := github.NewBlobAdapter(client)
	if err != nil {
		return nil, err
	}
	dependencies := app.InspectDependencies{
		PRSource:       identity,
		ReviewComments: identity,
		ReviewThreads:  identity,
		Comparisons:    comparison,
		Blobs:          blobs,
		Admission:      identity.ReconciliationAdmission(),
		Invocation:     githubBudget,
		Clock:          systemInspectClock{},
	}
	return app.NewConsistencyCoordinator(app.ConsistencyDependencies{
		Inspect:     dependencies,
		FinalSource: identity,
	})
}

func runInspection(parent context.Context, target domain.Target, options inspectOptions, stdout, stderr io.Writer, runtime inspectRuntime) int {
	if runtime.now == nil || runtime.authenticate == nil || runtime.newBudget == nil ||
		runtime.compose == nil || runtime.build == nil || runtime.marshal == nil ||
		runtime.renderTerminal == nil || runtime.renderMarkdown == nil {
		writeDiagnostic(stderr, "inspection setup failed\n")
		return 1
	}
	started := runtime.now()
	deadline := started.Add(invocationLimit)
	if callerDeadline, ok := parent.Deadline(); ok && callerDeadline.Before(deadline) {
		deadline = callerDeadline
	}
	invocation, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	if err := invocation.Err(); err != nil {
		writeDiagnostic(stderr, contextDiagnostic(err))
		return 1
	}

	credential, err := runtime.authenticate(invocation)
	if err != nil {
		credential = github.Credential{}
		writeDiagnostic(stderr, authenticationDiagnostic(err, invocation.Err()))
		return 1
	}
	if err := invocation.Err(); err != nil {
		credential = github.Credential{}
		writeDiagnostic(stderr, contextDiagnostic(err))
		return 1
	}

	budget, err := runtime.newBudget(deadline)
	if err != nil || budget == nil {
		credential = github.Credential{}
		writeDiagnostic(stderr, "inspection setup failed\n")
		return 1
	}
	defer budget.Release()

	coordinator, err := runtime.compose(credential, budget)
	credential = github.Credential{}
	if err != nil || coordinator == nil {
		writeDiagnostic(stderr, "inspection setup failed\n")
		return 1
	}
	finalized := coordinator.Inspect(invocation, target)
	coordinator = nil
	if finalized == nil {
		writeDiagnostic(stderr, "inspection failed; no report produced\n")
		return 1
	}
	defer finalized.Release()
	if err := invocation.Err(); err != nil {
		writeDiagnostic(stderr, contextDiagnostic(err))
		return 1
	}
	if !finalized.Reportable() || !finalized.FinalPublicVisibilityConfirmed() {
		writeDiagnostic(stderr, finalizedFailureDiagnostic(finalized, budget, invocation.Err()))
		return 1
	}

	value, err := runtime.build(finalized, ToolVersion, options.unresolved)
	if err != nil {
		writeDiagnostic(stderr, "inspection report could not be prepared\n")
		writeReportDiagnostic(stderr, err, report.DiagnosticInfo{Stage: report.DiagnosticStageReportMapping,
			InvariantID: report.DiagnosticIDReportMappingFailed})
		return 1
	}
	if err := invocation.Err(); err != nil {
		writeDiagnostic(stderr, contextDiagnostic(err))
		return 1
	}
	encoded, exitCode, err := prepareInspectionOutput(value, options, runtime)
	if err != nil {
		writeDiagnostic(stderr, "inspection report could not be prepared\n")
		writeReportDiagnostic(stderr, err, report.DiagnosticInfo{Stage: report.DiagnosticStageReportValidation,
			InvariantID: report.DiagnosticIDReportValidationFailed})
		return 1
	}
	if err := invocation.Err(); err != nil {
		writeDiagnostic(stderr, contextDiagnostic(err))
		return 1
	}
	return publishInspectionOutput(encoded, exitCode, stdout, stderr)
}

func publishInspectionOutput(encoded []byte, exitCode int, stdout, stderr io.Writer) int {
	if err := writeAll(stdout, encoded); err != nil {
		writeDiagnostic(stderr, "report output failed\n")
		writeDiagnostic(stderr, report.FormatDiagnostic(report.DiagnosticInfo{Stage: report.DiagnosticStageOutputWriter,
			InvariantID: report.DiagnosticIDOutputWriterFailed}))
		return 1
	}
	return exitCode
}

func prepareInspectionOutput(value report.Report, options inspectOptions, runtime inspectRuntime) ([]byte, int, error) {
	if err := value.Validate(); err != nil {
		return nil, 0, withReportDiagnostic(err, report.DiagnosticInfo{Stage: report.DiagnosticStageReportValidation,
			InvariantID: report.DiagnosticIDReportValidationFailed})
	}
	var output []byte
	var err error
	switch options.format {
	case formatTerminal:
		var rendered string
		rendered, err = runtime.renderTerminal(value)
		if err == nil {
			output = []byte(rendered)
		} else {
			err = withReportDiagnostic(err, report.DiagnosticInfo{Stage: report.DiagnosticStageHumanRendering,
				InvariantID: report.DiagnosticIDHumanRenderingFailed})
		}
	case formatMarkdown:
		var rendered string
		rendered, err = runtime.renderMarkdown(value)
		if err == nil {
			output = []byte(rendered)
		} else {
			err = withReportDiagnostic(err, report.DiagnosticInfo{Stage: report.DiagnosticStageHumanRendering,
				InvariantID: report.DiagnosticIDHumanRenderingFailed})
		}
	case formatJSON:
		var encoded []byte
		encoded, err = runtime.marshal(value)
		if err == nil {
			output = append(encoded, '\n')
		} else {
			err = withReportDiagnostic(err, report.DiagnosticInfo{Stage: report.DiagnosticStageSerialization,
				InvariantID: report.DiagnosticIDSerializationFailed})
		}
	default:
		return nil, 0, errors.New("unsupported report format")
	}
	if err != nil {
		return nil, 0, err
	}
	if len(output) == 0 || output[len(output)-1] != '\n' {
		output = append(output, '\n')
	}
	switch value.Coverage.ReportStatus {
	case report.ReportComplete:
		return output, 0, nil
	case report.ReportPartial:
		return output, 3, nil
	default:
		return nil, 0, errors.New("unsupported report status")
	}
}

func withReportDiagnostic(err error, fallback report.DiagnosticInfo) error {
	if err == nil {
		return nil
	}
	if info, ok := report.DiagnosticFromError(err); ok {
		return report.NewDiagnosticError(info, err)
	}
	return report.NewDiagnosticError(fallback, err)
}

func writeReportDiagnostic(writer io.Writer, err error, fallback report.DiagnosticInfo) {
	if info, ok := report.DiagnosticFromError(err); ok {
		writeDiagnostic(writer, report.FormatDiagnostic(info))
		return
	}
	writeDiagnostic(writer, report.FormatDiagnostic(fallback))
}

func authenticationDiagnostic(err, contextErr error) string {
	if contextErr != nil {
		return contextDiagnostic(contextErr)
	}
	switch {
	case errors.Is(err, github.ErrExecutableNotFound):
		return "GitHub CLI was not found\n"
	case errors.Is(err, github.ErrUnsafeExecutable):
		return "GitHub CLI executable could not be safely resolved\n"
	case errors.Is(err, github.ErrAuthenticationCanceled):
		return "GitHub CLI authentication was canceled\n"
	case errors.Is(err, github.ErrAuthenticationDeadline):
		return "GitHub CLI authentication timed out\n"
	case errors.Is(err, github.ErrAuthenticationExecution), errors.Is(err, github.ErrAuthenticationOutputSize):
		return "GitHub CLI authentication failed\n"
	case errors.Is(err, github.ErrEmptyCredential), errors.Is(err, github.ErrMalformedCredential):
		return "GitHub CLI did not provide a usable credential\n"
	case errors.Is(err, context.Canceled):
		return "inspection canceled\n"
	case errors.Is(err, context.DeadlineExceeded):
		return "inspection deadline exceeded\n"
	default:
		return "GitHub authentication failed\n"
	}
}

func contextDiagnostic(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "inspection deadline exceeded\n"
	}
	return "inspection canceled\n"
}

func finalizedFailureDiagnostic(finalized *app.FinalizedResult, budget invocationBudgetOwner, contextErr error) string {
	if contextErr != nil {
		return contextDiagnostic(contextErr)
	}
	if finalized != nil {
		diagnostics := finalized.Diagnostics()
		for _, diagnostic := range diagnostics {
			switch diagnostic.Code {
			case app.ConsistencyIssueFinalVisibilityUnavailable, app.ConsistencyIssueFinalVisibilityMismatch:
				return "public visibility could not be confirmed; no report produced\n"
			case app.ConsistencyIssueFinalHeadUnavailable, app.ConsistencyIssueFinalHeadObservationInvalid:
				return "final pull request head could not be confirmed; no report produced\n"
			case app.ConsistencyIssueFinalIdentityMismatch:
				return "final pull request identity was inconsistent; no report produced\n"
			}
		}
		if len(diagnostics) == 1 && diagnostics[0].Code == app.ConsistencyIssueInvalidAttempt {
			if request, ok := terminalInitialIdentityRequestFailure(finalized, budget); ok {
				if message := requestFailureDiagnostic(request); message != "" {
					return message
				}
			}
		}
	}
	return "inspection failed; no report produced\n"
}

func terminalInitialIdentityRequestFailure(finalized *app.FinalizedResult, budget invocationBudgetOwner) (github.RequestDiagnostic, bool) {
	if finalized == nil || budget == nil || finalized.Reportable() || finalized.Finalization() != app.FinalizationFatal {
		return github.RequestDiagnostic{}, false
	}
	accounting := finalized.InvocationRequests()
	if accounting.Count != 1 || accounting.Total < 1 || accounting.Total != budget.RequestCount() {
		return github.RequestDiagnostic{}, false
	}
	attempt := accounting.Attempts[0]
	if attempt.AttemptNumber != 1 || attempt.OrdinaryRequests != accounting.Total ||
		attempt.FinalHeadInvocations != 0 || attempt.FinalHeadRequests != 0 ||
		attempt.FinalVisibilityInvocations != 0 || attempt.FinalVisibilityRequests != 0 {
		return github.RequestDiagnostic{}, false
	}
	diagnosticSource, ok := budget.(interface {
		Diagnostics() []github.RequestDiagnostic
	})
	if !ok {
		return github.RequestDiagnostic{}, false
	}
	diagnostics := diagnosticSource.Diagnostics()
	if len(diagnostics) != 1 {
		return github.RequestDiagnostic{}, false
	}
	value := diagnostics[0]
	if value.Retries != 0 || (value.Operation != github.OperationRepository && value.Operation != github.OperationPullRequest) {
		return github.RequestDiagnostic{}, false
	}
	switch value.ErrorClass {
	case github.ErrorAuthenticationMissing, github.ErrorAuthenticationRejected, github.ErrorPermissionDenied,
		github.ErrorNotFoundOrHidden, github.ErrorUnsupportedAPIVersion, github.ErrorUnsafeDestination,
		github.ErrorUnsafeRedirect, github.ErrorTransportSecurity:
		return value, true
	default:
		return github.RequestDiagnostic{}, false
	}
}

func requestFailureDiagnostic(value github.RequestDiagnostic) string {
	message := ""
	switch value.ErrorClass {
	case github.ErrorAuthenticationMissing:
		message = "GitHub authentication is unavailable"
	case github.ErrorAuthenticationRejected:
		message = "GitHub rejected authentication"
	case github.ErrorPermissionDenied:
		message = "GitHub denied permission for the request"
	case github.ErrorNotFoundOrHidden:
		message = "the requested GitHub resource was not found or is hidden"
	case github.ErrorRateLimited:
		message = "GitHub rate limit prevented the request"
	case github.ErrorTransientTransport:
		message = "a transient GitHub transport failure prevented the request"
	case github.ErrorUnsupportedAPIVersion:
		message = "the GitHub API version is unsupported"
	case github.ErrorInvalidResponse:
		message = "GitHub returned an invalid response"
	case github.ErrorResourceLimit:
		message = "an inspection resource limit was reached"
	case github.ErrorCanceled:
		message = "inspection canceled"
	case github.ErrorDeadline:
		message = "inspection deadline exceeded"
	case github.ErrorUnsafeDestination, github.ErrorUnsafeRedirect, github.ErrorTransportSecurity:
		message = "a GitHub request failed a transport security check"
	case github.ErrorInvalidInput:
		message = "a GitHub request could not be formed safely"
	default:
		return ""
	}
	if operation := requestOperationLabel(value.Operation); operation != "" {
		message += " during " + operation
	}
	if value.StatusCode >= 100 && value.StatusCode <= 599 {
		message += fmt.Sprintf(" (HTTP %d", value.StatusCode)
		if value.Retries >= 0 {
			message += fmt.Sprintf(", %d retries", value.Retries)
		}
		message += ")"
	} else if value.Retries >= 0 {
		message += fmt.Sprintf(" (%d retries)", value.Retries)
	}
	return message + "\n"
}

func requestOperationLabel(value github.Operation) string {
	switch value {
	case github.OperationRepository:
		return "repository lookup"
	case github.OperationPullRequest:
		return "pull request lookup"
	case github.OperationReviewComments:
		return "review comment collection"
	case github.OperationCompare:
		return "commit comparison"
	case github.OperationContents:
		return "file content lookup"
	case github.OperationCommit:
		return "Git commit lookup"
	case github.OperationTree:
		return "Git tree lookup"
	case github.OperationBlob:
		return "Git blob lookup"
	case github.OperationReviewThreads:
		return "review thread collection"
	case github.OperationThreadComments:
		return "thread reply collection"
	case github.OperationBudget:
		return "invocation budget"
	default:
		return ""
	}
}

var _ app.InspectClock = systemInspectClock{}
