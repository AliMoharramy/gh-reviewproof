package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

type helperReport struct {
	Args                      []string `json:"args"`
	PromptDisabled            bool     `json:"prompt_disabled"`
	GitHubDebugPresent        bool     `json:"github_debug_present"`
	LegacyDebugPresent        bool     `json:"legacy_debug_present"`
	UpdateNotifierDisabled    bool     `json:"update_notifier_disabled"`
	ExtensionNotifierDisabled bool     `json:"extension_notifier_disabled"`
	TelemetryDisabled         bool     `json:"telemetry_disabled"`
	TokenEnvironmentNames     []string `json:"token_environment_names"`
	StdinBytes                int      `json:"stdin_bytes"`
}

type runnerFunc func(context.Context, string, []string, []string, io.Writer) error

func (f runnerFunc) Run(ctx context.Context, executable string, args, env []string, stdout io.Writer) error {
	return f(ctx, executable, args, env, stdout)
}

var helperExecutable string

func TestMain(m *testing.M) {
	directory, err := os.MkdirTemp("", "reviewproof-auth-helper-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not create authentication helper directory")
		os.Exit(2)
	}
	helpDirectory := filepath.Join(directory, "Program Files", "GitHub CLI")
	if err := os.MkdirAll(helpDirectory, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "could not create authentication helper path")
		_ = os.RemoveAll(directory)
		os.Exit(2)
	}
	name := "gh-helper"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	helperExecutable = filepath.Join(helpDirectory, name)
	build := exec.Command("go", "build", "-o", helperExecutable, "./testdata/gh-helper")
	build.Env = helperBuildEnvironment()
	output, err := build.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "could not build controlled authentication helper: %v\n%s", err, output)
		_ = os.RemoveAll(directory)
		os.Exit(2)
	}
	code := m.Run()
	_ = os.RemoveAll(directory)
	os.Exit(code)
}

func TestAuthenticateUsesFixedCommandAndNoninteractiveEnvironment(t *testing.T) {
	canary := "synthetic-parent-token"
	parentEnv := []string{
		"PATH=trusted-path",
		"GH_PROMPT_DISABLED=0",
		"GH_DEBUG=api",
		"DEBUG=api",
		"GH_NO_UPDATE_NOTIFIER=0",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER=0",
		"GH_TELEMETRY=true",
		"GH_TOKEN=" + canary,
	}
	before := append([]string(nil), parentEnv...)
	executable := filepath.Join(t.TempDir(), "Program Files", "GitHub CLI", "gh.exe")
	var gotExecutable string
	var gotArgs, gotEnv []string
	auth := authAdapter{
		resolveExecutable: func() (string, error) { return executable, nil },
		environment:       func() []string { return parentEnv },
		timeout:           defaultAuthTimeout,
		runner: runnerFunc(func(_ context.Context, path string, args, env []string, stdout io.Writer) error {
			gotExecutable = path
			gotArgs = append([]string(nil), args...)
			gotEnv = append([]string(nil), env...)
			_, err := io.WriteString(stdout, "synthetic-credential-01\n")
			return err
		}),
	}

	credential, err := auth.authenticate(context.Background())
	if err != nil {
		t.Fatalf("Authenticate() returned an error: %v", err)
	}
	var gotCredential string
	credential.WithValue(func(value string) { gotCredential = value })
	if gotCredential != "synthetic-credential-01" {
		t.Fatalf("Authenticate() returned an unexpected credential")
	}
	if gotExecutable != executable {
		t.Fatalf("runner executable path = %q, want the resolved path", gotExecutable)
	}
	if want := []string{"auth", "token", "--hostname", "github.com", "--no-refresh"}; !reflect.DeepEqual(gotArgs, want) {
		t.Fatalf("runner args = %#v, want %#v", gotArgs, want)
	}
	if countTestEnvKey(gotEnv, "GH_PROMPT_DISABLED") != 1 || testEnvValue(gotEnv, "GH_PROMPT_DISABLED") != "1" {
		t.Fatalf("child environment did not force GH_PROMPT_DISABLED=1")
	}
	if countTestEnvKey(gotEnv, "GH_DEBUG") != 0 || countTestEnvKey(gotEnv, "DEBUG") != 0 {
		t.Fatalf("child environment retained a debug control")
	}
	if testEnvValue(gotEnv, "GH_NO_UPDATE_NOTIFIER") != "1" || testEnvValue(gotEnv, "GH_NO_EXTENSION_UPDATE_NOTIFIER") != "1" {
		t.Fatalf("child environment did not disable GitHub CLI update notifications")
	}
	if testEnvValue(gotEnv, "GH_TOKEN") != canary {
		t.Fatalf("child environment did not preserve existing gh authentication environment")
	}
	if countTestEnvKey(gotEnv, "GH_TELEMETRY") != 1 || testEnvValue(gotEnv, "GH_TELEMETRY") != "false" {
		t.Fatalf("child environment did not force GH_TELEMETRY=false exactly once")
	}
	if !reflect.DeepEqual(parentEnv, before) {
		t.Fatalf("parent environment input changed")
	}
}

func TestAuthenticationInvokesRunnerExactlyOnceAndFailsClosedOnUnsupportedFlag(t *testing.T) {
	wantArgs := []string{"auth", "token", "--hostname", "github.com", "--no-refresh"}
	tests := []struct {
		name      string
		runErr    error
		wantError error
	}{
		{name: "success"},
		{name: "unsupported flag", runErr: errors.New("unknown flag --no-refresh; synthetic-output-canary"), wantError: ErrAuthenticationExecution},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			var gotArgs []string
			auth := authAdapter{
				resolveExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "gh.exe"), nil },
				environment:       func() []string { return nil },
				timeout:           defaultAuthTimeout,
				runner: runnerFunc(func(_ context.Context, _ string, args, _ []string, stdout io.Writer) error {
					calls++
					gotArgs = append([]string(nil), args...)
					if _, err := io.WriteString(stdout, "synthetic-plausible-token"); err != nil {
						return err
					}
					return test.runErr
				}),
			}
			credential, err := auth.authenticate(context.Background())
			if calls != 1 {
				t.Fatalf("runner calls = %d, want exactly one", calls)
			}
			if !reflect.DeepEqual(gotArgs, wantArgs) {
				t.Errorf("runner args = %#v, want %#v", gotArgs, wantArgs)
			}
			if test.wantError != nil {
				if !errors.Is(err, test.wantError) || credentialValue(t, credential) != "" {
					t.Errorf("unsupported flag returned a credential or the wrong safe error category")
				}
				if err != nil && strings.Contains(err.Error(), "synthetic-output-canary") {
					t.Errorf("unsupported flag error exposed a synthetic canary")
				}
				return
			}
			if err != nil || credentialValue(t, credential) != "synthetic-plausible-token" {
				t.Errorf("successful single runner invocation did not return its credential")
			}
		})
	}
}

func TestRunnerOutputAfterCancellationOrDeadlineIsRejected(t *testing.T) {
	t.Run("cancellation", func(t *testing.T) {
		callerCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		auth := authAdapter{
			resolveExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "gh.exe"), nil },
			environment:       func() []string { return nil },
			timeout:           defaultAuthTimeout,
			runner: runnerFunc(func(_ context.Context, _ string, _ []string, _ []string, stdout io.Writer) error {
				cancel()
				_, err := io.WriteString(stdout, "synthetic-plausible-token")
				return err
			}),
		}
		credential, err := auth.authenticate(callerCtx)
		if !errors.Is(err, ErrAuthenticationCanceled) || credentialValue(t, credential) != "" {
			t.Fatalf("runner output after cancellation was accepted")
		}
	})

	t.Run("deadline", func(t *testing.T) {
		auth := authAdapter{
			resolveExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "gh.exe"), nil },
			environment:       func() []string { return nil },
			timeout:           20 * time.Millisecond,
			runner: runnerFunc(func(ctx context.Context, _ string, _ []string, _ []string, stdout io.Writer) error {
				<-ctx.Done()
				_, err := io.WriteString(stdout, "synthetic-plausible-token")
				return err
			}),
		}
		credential, err := auth.authenticate(context.Background())
		if !errors.Is(err, ErrAuthenticationDeadline) || credentialValue(t, credential) != "" {
			t.Fatalf("runner output after deadline was accepted")
		}
	})
}

func TestProductionRunnerExecutesResolvedBinaryWithoutInheritedStdin(t *testing.T) {
	extraEnvironment := []string{"GH_DEBUG=synthetic-debug-setting", "DEBUG=synthetic-legacy-debug-setting", "GH_TELEMETRY=true"}
	if runtime.GOOS == "windows" {
		extraEnvironment = append(extraEnvironment, "gH_dEbUg=synthetic-case-debug-setting", "dEbUg=synthetic-case-legacy-debug-setting", "gH_tElEmEtRy=true")
	}
	auth, reportPath := helperAuthenticator(t, "", extraEnvironment...)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create synthetic parent stdin: %v", err)
	}
	if _, err := io.WriteString(writer, "synthetic-parent-terminal-input"); err != nil {
		t.Fatalf("write synthetic parent stdin: %v", err)
	}
	_ = writer.Close()
	previousStdin := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() {
		os.Stdin = previousStdin
		_ = reader.Close()
	})

	credential, err := auth.authenticate(context.Background())
	if err != nil {
		t.Fatalf("controlled helper authentication failed: %v", err)
	}
	if got := credentialValue(t, credential); got != "synthetic-helper-credential" {
		t.Fatalf("controlled helper returned an unexpected credential")
	}
	if !strings.Contains(helperExecutable, "Program Files") {
		t.Fatalf("controlled helper path did not exercise a path containing spaces")
	}
	report := readHelperReport(t, reportPath)
	if want := []string{"auth", "token", "--hostname", "github.com", "--no-refresh"}; !reflect.DeepEqual(report.Args, want) {
		t.Fatalf("helper argv = %#v, want %#v", report.Args, want)
	}
	if report.StdinBytes != 0 {
		t.Fatalf("helper received inherited stdin bytes")
	}
	if !report.PromptDisabled {
		t.Fatalf("helper prompt environment was not forced safely")
	}
	if report.GitHubDebugPresent || report.LegacyDebugPresent {
		t.Fatalf("helper environment retained a debug control")
	}
	if !report.UpdateNotifierDisabled || !report.ExtensionNotifierDisabled || !report.TelemetryDisabled {
		t.Fatalf("helper update notifications were not disabled")
	}
	if len(report.TokenEnvironmentNames) != 0 {
		t.Fatalf("retrieved credential was added to the child environment")
	}
	encodedReport, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatalf("read safe helper report: %v", err)
	}
	if bytes.Contains(encodedReport, []byte("synthetic-helper-credential")) || bytes.Contains(encodedReport, []byte("synthetic-output-canary")) {
		t.Fatalf("helper report persisted a synthetic credential")
	}
	if bytes.Contains(encodedReport, []byte("synthetic-debug-setting")) || bytes.Contains(encodedReport, []byte("synthetic-legacy-debug-setting")) {
		t.Fatalf("helper report serialized a raw debug value")
	}
}

func TestCredentialOutputGrammar(t *testing.T) {
	valid := []struct {
		name string
		raw  []byte
		want string
	}{
		{name: "no terminator", raw: []byte("opaque-token"), want: "opaque-token"},
		{name: "one LF", raw: []byte("opaque-token\n"), want: "opaque-token"},
		{name: "one CRLF", raw: []byte("opaque-token\r\n"), want: "opaque-token"},
		{name: "token may contain punctuation", raw: []byte("!#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"), want: "!#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"},
	}
	for _, test := range valid {
		t.Run(test.name, func(t *testing.T) {
			credential, err := authenticateOutput(test.raw, nil)
			if err != nil {
				t.Fatalf("valid output was rejected: %v", err)
			}
			if got := credentialValue(t, credential); got != test.want {
				t.Fatalf("credential value did not match the synthetic input")
			}
		})
	}
	invalid := []struct {
		name string
		raw  []byte
		kind error
	}{
		{name: "empty", raw: []byte{}, kind: ErrEmptyCredential},
		{name: "single blank line", raw: []byte("\n"), kind: ErrEmptyCredential},
		{name: "spaces only", raw: []byte("   "), kind: ErrMalformedCredential},
		{name: "multiple lines", raw: []byte("token\nother"), kind: ErrMalformedCredential},
		{name: "multiple trailing newlines", raw: []byte("token\n\n"), kind: ErrMalformedCredential},
		{name: "bare CR", raw: []byte("token\r"), kind: ErrMalformedCredential},
		{name: "embedded space", raw: []byte("tok en"), kind: ErrMalformedCredential},
		{name: "embedded tab", raw: []byte("tok\ten"), kind: ErrMalformedCredential},
		{name: "leading space", raw: []byte(" token"), kind: ErrMalformedCredential},
		{name: "trailing space", raw: []byte("token "), kind: ErrMalformedCredential},
		{name: "NUL", raw: []byte{'t', 0, 'k'}, kind: ErrMalformedCredential},
		{name: "escape", raw: []byte{'t', 0x1b, 'k'}, kind: ErrMalformedCredential},
		{name: "DEL", raw: []byte{'t', 0x7f, 'k'}, kind: ErrMalformedCredential},
		{name: "C1 control", raw: []byte{'t', 0x80, 'k'}, kind: ErrMalformedCredential},
		{name: "non-ASCII", raw: []byte("tøk"), kind: ErrMalformedCredential},
	}
	for _, test := range invalid {
		t.Run(test.name, func(t *testing.T) {
			credential, err := authenticateOutput(test.raw, nil)
			if !errors.Is(err, test.kind) {
				t.Fatalf("invalid output returned the wrong safe error category")
			}
			if got := credentialValue(t, credential); got != "" {
				t.Fatalf("invalid output returned a credential")
			}
		})
	}
}

func TestCredentialOutputLimitIncludesTerminator(t *testing.T) {
	maxToken := strings.Repeat("x", 4095)
	if _, err := authenticateOutput([]byte(maxToken+"\n"), nil); err != nil {
		t.Fatalf("4096 raw bytes including LF were rejected: %v", err)
	}
	if _, err := authenticateOutput([]byte(strings.Repeat("x", 4095)+"\r\n"), nil); !errors.Is(err, ErrAuthenticationOutputSize) {
		t.Fatalf("4097 raw bytes including CRLF did not exceed the limit")
	}
}

func TestChildEnvironmentDeduplicatesWindowsKeysAndPreservesExistingToken(t *testing.T) {
	canary := "synthetic-existing-token"
	parent := []string{
		"Path=first",
		"PATH=last",
		"gh_prompt_disabled=0",
		"Gh_Prompt_Disabled=unsafe",
		"Gh_DeBuG=api",
		"DeBuG=legacy",
		"dEbUg=other-legacy",
		"gh_no_update_notifier=0",
		"GH_NO_UPDATE_NOTIFIER=0",
		"Gh_No_Extension_Update_Notifier=0",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER=0",
		"Gh_TeLeMeTrY=true",
		"GH_TELEMETRY=true",
		"GH_TOKEN=" + canary,
	}
	before := append([]string(nil), parent...)
	child := childEnvironment(parent, true)
	if countTestEnvKeyFold(child, "GH_PROMPT_DISABLED") != 1 || testEnvValueFold(child, "GH_PROMPT_DISABLED") != "1" {
		t.Fatalf("Windows child environment retained conflicting prompt settings")
	}
	if countTestEnvKeyFold(child, "GH_DEBUG") != 0 || countTestEnvKeyFold(child, "DEBUG") != 0 {
		t.Fatalf("Windows child environment retained a case-variant debug key")
	}
	if countTestEnvKeyFold(child, "GH_NO_UPDATE_NOTIFIER") != 1 || testEnvValueFold(child, "GH_NO_UPDATE_NOTIFIER") != "1" {
		t.Fatalf("Windows child environment retained conflicting update settings")
	}
	if countTestEnvKeyFold(child, "GH_NO_EXTENSION_UPDATE_NOTIFIER") != 1 || testEnvValueFold(child, "GH_NO_EXTENSION_UPDATE_NOTIFIER") != "1" {
		t.Fatalf("Windows child environment retained conflicting extension update settings")
	}
	if countTestEnvKeyFold(child, "GH_TELEMETRY") != 1 || testEnvValueFold(child, "GH_TELEMETRY") != "false" {
		t.Fatalf("Windows child environment retained a case-variant telemetry setting")
	}
	if countTestEnvKeyFold(child, "PATH") != 1 || testEnvValueFold(child, "PATH") != "last" {
		t.Fatalf("Windows child environment did not deduplicate other case-variant keys")
	}
	if testEnvValueFold(child, "GH_TOKEN") != canary || countTestEnvKeyFold(child, "GH_TOKEN") != 1 {
		t.Fatalf("existing token environment was not preserved exactly once")
	}
	if !reflect.DeepEqual(parent, before) {
		t.Fatalf("building the child environment changed the parent input")
	}
}

func TestChildEnvironmentForcesMissingTelemetryOptOut(t *testing.T) {
	child := childEnvironment([]string{"PATH=synthetic-path"}, false)
	if countTestEnvKey(child, "GH_TELEMETRY") != 1 || testEnvValue(child, "GH_TELEMETRY") != "false" {
		t.Fatalf("child environment did not add GH_TELEMETRY=false when missing")
	}
}

func TestAuthenticationDoesNotMutateParentProcessEnvironment(t *testing.T) {
	t.Setenv("GH_PROMPT_DISABLED", "synthetic-parent-prompt-value")
	t.Setenv("GH_DEBUG", "synthetic-parent-debug-value")
	t.Setenv("DEBUG", "synthetic-parent-legacy-debug-value")
	t.Setenv("GH_TELEMETRY", "true")
	beforePrompt := os.Getenv("GH_PROMPT_DISABLED")
	beforeDebug := os.Getenv("GH_DEBUG")
	beforeLegacyDebug := os.Getenv("DEBUG")
	beforeTelemetry := os.Getenv("GH_TELEMETRY")
	auth, _ := helperAuthenticator(t, "")
	if _, err := auth.authenticate(context.Background()); err != nil {
		t.Fatalf("controlled helper authentication failed: %v", err)
	}
	if os.Getenv("GH_PROMPT_DISABLED") != beforePrompt || os.Getenv("GH_DEBUG") != beforeDebug || os.Getenv("DEBUG") != beforeLegacyDebug || os.Getenv("GH_TELEMETRY") != beforeTelemetry {
		t.Fatalf("authentication changed parent process environment")
	}
}

func TestExecutableResolutionFailuresAreSanitizedAndDoNotRun(t *testing.T) {
	tests := []struct {
		name string
		path string
		err  error
		want error
	}{
		{name: "relative current-directory name", path: "gh.exe", want: ErrUnsafeExecutable},
		{name: "relative path", path: ".\\gh.exe", want: ErrUnsafeExecutable},
		{name: "exec dot error", err: exec.ErrDot, want: ErrUnsafeExecutable},
		{name: "missing executable", err: exec.ErrNotFound, want: ErrExecutableNotFound},
		{name: "inaccessible executable", err: os.ErrPermission, want: ErrAuthenticationExecution},
		{name: "untrusted resolver error", err: errors.New("synthetic-output-canary\r\npath detail"), want: ErrAuthenticationExecution},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runs := 0
			auth := authAdapter{
				resolveExecutable: func() (string, error) { return test.path, test.err },
				environment:       func() []string { return nil },
				timeout:           defaultAuthTimeout,
				runner: runnerFunc(func(context.Context, string, []string, []string, io.Writer) error {
					runs++
					return nil
				}),
			}
			_, err := auth.authenticate(context.Background())
			if !errors.Is(err, test.want) {
				t.Fatalf("resolver failure returned the wrong safe error category")
			}
			if strings.Contains(err.Error(), "synthetic-output-canary") || strings.ContainsAny(err.Error(), "\r\n") {
				t.Fatalf("resolver error exposed untrusted details")
			}
			if runs != 0 {
				t.Fatalf("runner executed after unsafe or failed resolution")
			}
		})
	}
}

func TestWindowsExecutableValidationRejectsBatchAndCommandFiles(t *testing.T) {
	for _, extension := range []string{".bat", ".BAT", ".cmd", ".CMD"} {
		path := filepath.Join(t.TempDir(), "trusted install", "gh"+extension)
		if err := validateExecutablePath(path, true); !errors.Is(err, ErrUnsafeExecutable) {
			t.Fatalf("Windows executable extension %q was not rejected", extension)
		}
	}
	path := filepath.Join(t.TempDir(), "trusted install", "gh.exe")
	if err := validateExecutablePath(path, true); err != nil {
		t.Fatalf("native executable path with spaces was rejected: %v", err)
	}
}

func TestExecutableResolverPrefersNativeWindowsExecutable(t *testing.T) {
	tests := []struct {
		name        string
		windows     bool
		wantProgram string
	}{
		{name: "Windows", windows: true, wantProgram: "gh.exe"},
		{name: "non-Windows", windows: false, wantProgram: "gh"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var gotProgram string
			path := filepath.Join(t.TempDir(), "trusted install", "gh.exe")
			gotPath, err := resolveGitHubCLIWith(func(program string) (string, error) {
				gotProgram = program
				return path, nil
			}, test.windows)
			if err != nil {
				t.Fatalf("trusted executable path was rejected: %v", err)
			}
			if gotProgram != test.wantProgram || gotPath != path {
				t.Fatalf("resolver did not request the native executable name")
			}
		})
	}
}

func TestAuthenticationContextUsesMaximumAndCallerDeadline(t *testing.T) {
	deadlineSeen := func(ctx context.Context) time.Time {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("runner context has no deadline")
		}
		return deadline
	}
	makeAuth := func(timeout time.Duration, seen *time.Time) authAdapter {
		return authAdapter{
			resolveExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "gh.exe"), nil },
			environment:       func() []string { return nil },
			timeout:           timeout,
			runner: runnerFunc(func(ctx context.Context, _ string, _ []string, _ []string, stdout io.Writer) error {
				*seen = deadlineSeen(ctx)
				_, err := io.WriteString(stdout, "synthetic-credential")
				return err
			}),
		}
	}

	var defaultDeadline time.Time
	if _, err := makeAuth(0, &defaultDeadline).authenticate(context.Background()); err != nil {
		t.Fatalf("default deadline authentication failed: %v", err)
	}
	remaining := time.Until(defaultDeadline)
	if remaining <= 4*time.Second || remaining > 5*time.Second {
		t.Fatalf("default authentication deadline was not bounded to five seconds")
	}

	callerDeadline := time.Now().Add(150 * time.Millisecond)
	callerCtx, cancel := context.WithDeadline(context.Background(), callerDeadline)
	defer cancel()
	var observedCallerDeadline time.Time
	if _, err := makeAuth(defaultAuthTimeout, &observedCallerDeadline).authenticate(callerCtx); err != nil {
		t.Fatalf("short caller-deadline authentication failed: %v", err)
	}
	if !observedCallerDeadline.Equal(callerDeadline) {
		t.Fatalf("authentication extended or replaced the caller deadline")
	}

	var cappedDeadline time.Time
	if _, err := makeAuth(defaultAuthTimeout+time.Second, &cappedDeadline).authenticate(context.Background()); err != nil {
		t.Fatalf("capped timeout authentication failed: %v", err)
	}
	remaining = time.Until(cappedDeadline)
	if remaining <= 4*time.Second || remaining > 5*time.Second {
		t.Fatalf("injected authentication timeout exceeded the five-second production maximum")
	}
}

func TestResolverReturningAfterDeadlineDoesNotRun(t *testing.T) {
	for _, test := range []struct {
		name       string
		resolveErr error
	}{
		{name: "successful resolution"},
		{name: "failed resolution", resolveErr: errors.New("synthetic resolver detail")},
	} {
		t.Run(test.name, func(t *testing.T) {
			callerCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			resolveCalls, runnerCalls := 0, 0
			auth := authAdapter{
				resolveExecutable: func() (string, error) {
					resolveCalls++
					<-callerCtx.Done()
					return filepath.Join(t.TempDir(), "gh.exe"), test.resolveErr
				},
				environment: func() []string { return nil },
				timeout:     defaultAuthTimeout,
				runner: runnerFunc(func(context.Context, string, []string, []string, io.Writer) error {
					runnerCalls++
					return nil
				}),
			}
			_, err := auth.authenticate(callerCtx)
			if !errors.Is(err, ErrAuthenticationDeadline) || resolveCalls != 1 || runnerCalls != 0 {
				t.Fatalf("expired resolver outcome was not returned before process execution")
			}
		})
	}
}

func TestEnvironmentPreparationDeadlineAndCancellationDoNotRun(t *testing.T) {
	t.Run("deadline during preparation", func(t *testing.T) {
		callerCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		runnerCalls := 0
		auth := authAdapter{
			resolveExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "gh.exe"), nil },
			environment:       func() []string { <-callerCtx.Done(); return nil },
			timeout:           defaultAuthTimeout,
			runner: runnerFunc(func(context.Context, string, []string, []string, io.Writer) error {
				runnerCalls++
				return nil
			}),
		}
		_, err := auth.authenticate(callerCtx)
		if !errors.Is(err, ErrAuthenticationDeadline) || runnerCalls != 0 {
			t.Fatalf("deadline during environment preparation did not stop runner invocation")
		}
	})

	t.Run("caller cancellation during preparation", func(t *testing.T) {
		callerCtx, cancel := context.WithCancel(context.Background())
		defer cancel()
		runnerCalls := 0
		auth := authAdapter{
			resolveExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "gh.exe"), nil },
			environment:       func() []string { cancel(); return nil },
			timeout:           defaultAuthTimeout,
			runner: runnerFunc(func(context.Context, string, []string, []string, io.Writer) error {
				runnerCalls++
				return nil
			}),
		}
		_, err := auth.authenticate(callerCtx)
		if !errors.Is(err, ErrAuthenticationCanceled) || runnerCalls != 0 {
			t.Fatalf("caller cancellation during environment preparation did not stop runner invocation")
		}
	})
}

func TestAlreadyCanceledContextDoesNotResolveOrRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	resolved, ran := false, false
	auth := authAdapter{
		resolveExecutable: func() (string, error) { resolved = true; return "", nil },
		environment:       func() []string { return nil },
		timeout:           defaultAuthTimeout,
		runner: runnerFunc(func(context.Context, string, []string, []string, io.Writer) error {
			ran = true
			return nil
		}),
	}
	_, err := auth.authenticate(ctx)
	if !errors.Is(err, ErrAuthenticationCanceled) || resolved || ran {
		t.Fatalf("already-canceled context was not returned before resolution")
	}
}

func TestCancellationDuringResolutionIsNotMaskedByResolverFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ran := false
	auth := authAdapter{
		resolveExecutable: func() (string, error) {
			cancel()
			return "", errors.New("synthetic-output-canary\r\npath detail")
		},
		environment: func() []string { return nil },
		timeout:     defaultAuthTimeout,
		runner: runnerFunc(func(context.Context, string, []string, []string, io.Writer) error {
			ran = true
			return nil
		}),
	}
	_, err := auth.authenticate(ctx)
	if !errors.Is(err, ErrAuthenticationCanceled) || ran {
		t.Fatalf("caller cancellation was masked by a resolver failure")
	}
	if strings.Contains(err.Error(), "synthetic-output-canary") || strings.ContainsAny(err.Error(), "\r\n") {
		t.Fatalf("cancellation error exposed resolver details")
	}
}

func TestProductionRunnerBoundsOutputAndCancelsDirectChild(t *testing.T) {
	auth, _ := helperAuthenticator(t, "size", "RP_TEST_OUTPUT_BYTES=4096")
	credential, err := auth.authenticate(context.Background())
	if err != nil {
		t.Fatalf("exact-limit synthetic credential was rejected: %v", err)
	}
	if got := credentialValue(t, credential); len(got) != 4096 || got[0] != 'x' {
		t.Fatalf("exact-limit credential had an unexpected value")
	}

	tooLarge, _ := helperAuthenticator(t, "size", "RP_TEST_OUTPUT_BYTES=4096", "RP_TEST_TERMINATOR=lf")
	if _, err := tooLarge.authenticate(context.Background()); !errors.Is(err, ErrAuthenticationOutputSize) {
		t.Fatalf("one-byte-over-limit output was not rejected safely")
	}

	flood, _ := helperAuthenticator(t, "output-flood", "RP_TEST_OUTPUT_BYTES=1000000000")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started := time.Now()
	if _, err := flood.authenticate(ctx); !errors.Is(err, ErrAuthenticationOutputSize) {
		t.Fatalf("very large output was not rejected as oversized")
	}
	if time.Since(started) >= 3*time.Second {
		t.Fatalf("output overflow did not stop the direct helper within the caller deadline")
	}
}

func TestProductionRunnerBoundsStderrAndDoesNotLeakFailureDetails(t *testing.T) {
	auth, _ := helperAuthenticator(t, "stderr-flood", "RP_TEST_STDERR_BYTES=2097152")
	credential, err := auth.authenticate(context.Background())
	if err != nil {
		t.Fatalf("stderr flood affected valid stdout credential: %v", err)
	}
	if got := credentialValue(t, credential); got != "synthetic-helper-credential" {
		t.Fatalf("stderr flood changed the returned credential")
	}

	failed, _ := helperAuthenticator(t, "partial-failure")
	credential, err = failed.authenticate(context.Background())
	if !errors.Is(err, ErrAuthenticationExecution) || credentialValue(t, credential) != "" {
		t.Fatalf("nonzero exit returned a partial credential or the wrong error")
	}
	if strings.Contains(err.Error(), "synthetic-output-canary") || strings.Contains(err.Error(), "synthetic-helper-credential") {
		t.Fatalf("execution error exposed subprocess output")
	}
}

func TestProductionRunnerFailsClosedWhenNoRefreshFlagIsUnsupported(t *testing.T) {
	auth, reportPath := helperAuthenticator(t, "unsupported-flag")
	credential, err := auth.authenticate(context.Background())
	if !errors.Is(err, ErrAuthenticationExecution) || credentialValue(t, credential) != "" {
		t.Fatalf("unsupported no-refresh flag returned a plausible stdout credential")
	}
	if report := readHelperReport(t, reportPath); !reflect.DeepEqual(report.Args, []string{"auth", "token", "--hostname", "github.com", "--no-refresh"}) {
		t.Fatalf("synthetic unsupported-flag helper observed unexpected argv")
	}
}

func TestProductionRunnerBoundsWaitForInheritedDescendantPipes(t *testing.T) {
	directory := t.TempDir()
	readyPath := filepath.Join(directory, "pipe-holder-ready")
	releasePath := filepath.Join(directory, "pipe-holder-release")
	exitedPath := filepath.Join(directory, "pipe-holder-exited")
	t.Cleanup(func() { _ = os.WriteFile(releasePath, []byte("release"), 0o600) })
	auth, _ := helperAuthenticator(t, "pipe-holder",
		"RP_TEST_HOLDER_READY="+readyPath,
		"RP_TEST_HOLDER_RELEASE="+releasePath,
		"RP_TEST_HOLDER_EXITED="+exitedPath,
	)
	started := time.Now()
	if _, err := auth.authenticate(context.Background()); !errors.Is(err, ErrAuthenticationExecution) {
		t.Fatalf("inherited descendant pipes did not produce a bounded execution failure")
	}
	if time.Since(started) >= time.Second {
		t.Fatalf("runner waited indefinitely for descendant-held pipes")
	}
	waitForFile(t, readyPath)
	if err := os.WriteFile(releasePath, []byte("release"), 0o600); err != nil {
		t.Fatalf("release synthetic pipe-holder process")
	}
	waitForFile(t, exitedPath)
}

func TestProductionRunnerRespectsCancellationAndAuthenticationTimeout(t *testing.T) {
	cancelAuth, reportPath := helperAuthenticator(t, "sleep", "RP_TEST_SLEEP_MS=5000")
	ctx, cancel := context.WithCancel(context.Background())
	type authenticationResult struct {
		credential Credential
		err        error
	}
	done := make(chan authenticationResult, 1)
	go func() {
		credential, err := cancelAuth.authenticate(ctx)
		done <- authenticationResult{credential: credential, err: err}
	}()
	waitForFile(t, reportPath)
	cancel()
	select {
	case result := <-done:
		if !errors.Is(result.err, ErrAuthenticationCanceled) || credentialValue(t, result.credential) != "" {
			t.Fatalf("caller cancellation returned the wrong safe error category")
		}
	case <-time.After(time.Second):
		t.Fatalf("direct helper did not stop after caller cancellation")
	}

	callerDeadlineAuth, _ := helperAuthenticator(t, "sleep", "RP_TEST_SLEEP_MS=5000")
	callerDeadline, callerDeadlineCancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	started := time.Now()
	credential, err := callerDeadlineAuth.authenticate(callerDeadline)
	if !errors.Is(err, ErrAuthenticationDeadline) || credentialValue(t, credential) != "" {
		t.Fatalf("short caller deadline returned the wrong safe error category")
	}
	callerDeadlineCancel()
	if time.Since(started) >= time.Second {
		t.Fatalf("short caller deadline did not bound direct child execution")
	}

	timeoutAuth, _ := helperAuthenticator(t, "sleep", "RP_TEST_SLEEP_MS=5000")
	timeoutAuth.timeout = 60 * time.Millisecond
	started = time.Now()
	credential, err = timeoutAuth.authenticate(context.Background())
	if !errors.Is(err, ErrAuthenticationDeadline) || credentialValue(t, credential) != "" {
		t.Fatalf("authentication timeout returned the wrong safe error category")
	}
	if time.Since(started) >= time.Second {
		t.Fatalf("authentication timeout did not bound direct child execution")
	}
}

func TestCredentialFormattingAndExecutionErrorsRedactCanaries(t *testing.T) {
	canary := []byte("synthetic-output-canary")
	credential, err := authenticateOutput(canary, nil)
	if err != nil {
		t.Fatalf("synthetic canary output was not accepted as an opaque token: %v", err)
	}
	formatted := fmt.Sprintf("%v|%+v|%#v|%s|%q", credential, credential, credential, credential, credential)
	if strings.Contains(formatted, string(canary)) {
		t.Fatalf("credential formatting exposed a synthetic canary")
	}
	encoded, err := json.Marshal(credential)
	if err != nil || bytes.Contains(encoded, canary) {
		t.Fatalf("credential serialization exposed a synthetic canary")
	}

	failure := errors.New("synthetic-output-canary\r\nraw subprocess detail")
	auth := authAdapter{
		resolveExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "gh.exe"), nil },
		environment:       func() []string { return nil },
		timeout:           defaultAuthTimeout,
		runner: runnerFunc(func(_ context.Context, _ string, _ []string, _ []string, stdout io.Writer) error {
			_, _ = stdout.Write(canary)
			return failure
		}),
	}
	partial, err := auth.authenticate(context.Background())
	if !errors.Is(err, ErrAuthenticationExecution) || credentialValue(t, partial) != "" {
		t.Fatalf("injected process failure returned a partial credential")
	}
	if strings.Contains(err.Error(), string(canary)) || strings.ContainsAny(err.Error(), "\r\n") {
		t.Fatalf("sanitized execution error exposed subprocess detail")
	}

	overflow := authAdapter{
		resolveExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "gh.exe"), nil },
		environment:       func() []string { return nil },
		timeout:           defaultAuthTimeout,
		runner: runnerFunc(func(_ context.Context, _ string, _ []string, _ []string, stdout io.Writer) error {
			_, _ = stdout.Write(bytes.Repeat(canary, 256))
			return nil
		}),
	}
	if _, err := overflow.authenticate(context.Background()); !errors.Is(err, ErrAuthenticationOutputSize) || strings.Contains(err.Error(), string(canary)) {
		t.Fatalf("oversized synthetic output was not safely rejected")
	}
}

func authenticateOutput(value []byte, runErr error) (Credential, error) {
	executable := filepath.Join(os.TempDir(), "trusted-test-gh")
	return (authAdapter{
		resolveExecutable: func() (string, error) { return executable, nil },
		environment:       func() []string { return nil },
		timeout:           defaultAuthTimeout,
		runner: runnerFunc(func(_ context.Context, _ string, _ []string, _ []string, stdout io.Writer) error {
			_, err := stdout.Write(value)
			if err != nil {
				return err
			}
			return runErr
		}),
	}).authenticate(context.Background())
}

func helperAuthenticator(t *testing.T, mode string, extra ...string) (authAdapter, string) {
	t.Helper()
	reportPath := filepath.Join(t.TempDir(), "helper-report.json")
	environment := helperEnvironment(append([]string{
		"RP_TEST_MODE=" + mode,
		"RP_TEST_REPORT_PATH=" + reportPath,
	}, extra...)...)
	return authAdapter{
		resolveExecutable: func() (string, error) { return helperExecutable, nil },
		runner:            execProcessRunner{},
		environment:       func() []string { return environment },
		timeout:           defaultAuthTimeout,
	}, reportPath
}

func helperEnvironment(extra ...string) []string {
	var environment []string
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "GH_") || upper == "GITHUB_TOKEN" || upper == "GITHUB_ENTERPRISE_TOKEN" {
			continue
		}
		environment = append(environment, entry)
	}
	return append(environment, extra...)
}

func helperBuildEnvironment() []string {
	var environment []string
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(key) {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GOTOOLCHAIN":
			continue
		}
		environment = append(environment, entry)
	}
	return append(environment, "GOTOOLCHAIN=local")
}

func readHelperReport(t *testing.T, path string) helperReport {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read helper report: %v", err)
	}
	var report helperReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("decode helper report: %v", err)
	}
	return report
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("controlled helper did not create its readiness report")
}

func credentialValue(t *testing.T, credential Credential) string {
	t.Helper()
	var value string
	credential.WithValue(func(secret string) { value = secret })
	return value
}

func countTestEnvKey(env []string, want string) int {
	count := 0
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && key == want {
			count++
		}
	}
	return count
}

func testEnvValue(env []string, want string) string {
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok && key == want {
			return value
		}
	}
	return ""
}

func countTestEnvKeyFold(env []string, want string) int {
	count := 0
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, want) {
			count++
		}
	}
	return count
}

func testEnvValueFold(env []string, want string) string {
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, want) {
			return value
		}
	}
	return ""
}
