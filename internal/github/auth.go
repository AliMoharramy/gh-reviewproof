package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	defaultAuthTimeout = 5 * time.Second
	maxAuthOutput      = 4096
	processWaitDelay   = 100 * time.Millisecond
)

var (
	ErrExecutableNotFound       = errors.New("GitHub CLI executable was not found")
	ErrUnsafeExecutable         = errors.New("GitHub CLI executable resolution was unsafe")
	ErrAuthenticationExecution  = errors.New("GitHub CLI authentication failed")
	ErrAuthenticationCanceled   = errors.New("GitHub CLI authentication was canceled")
	ErrAuthenticationDeadline   = errors.New("GitHub CLI authentication deadline exceeded")
	ErrAuthenticationOutputSize = errors.New("GitHub CLI authentication output exceeded its limit")
	ErrEmptyCredential          = errors.New("GitHub CLI returned an empty credential")
	ErrMalformedCredential      = errors.New("GitHub CLI returned a malformed credential")
)

// Credential keeps the token out of normal formatting and serialization.
// Callers can use it synchronously without receiving a general-purpose getter.
type Credential struct {
	value string
}

// WithValue passes the credential to a consumer for the duration of the call.
func (c Credential) WithValue(consume func(string)) {
	if consume != nil {
		consume(c.value)
	}
}

func (Credential) String() string { return "Credential(<redacted>)" }

func (Credential) GoString() string { return "Credential(<redacted>)" }

func (Credential) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "Credential(<redacted>)")
}

type executableResolver func() (string, error)

type processRunner interface {
	Run(context.Context, string, []string, []string, io.Writer) error
}

type authAdapter struct {
	resolveExecutable executableResolver
	runner            processRunner
	environment       func() []string
	timeout           time.Duration
}

// Authenticate retrieves the user's existing github.com credential with gh's
// non-refreshing token command. Its context has a five-second maximum or the
// caller's earlier deadline. It relies on a trusted gh installation and
// responsive local OS operations; the deadline cannot interrupt every blocked
// syscall or guarantee termination of arbitrary child processes.
func Authenticate(ctx context.Context) (Credential, error) {
	return (authAdapter{
		resolveExecutable: resolveGitHubCLI,
		runner:            execProcessRunner{},
		environment:       os.Environ,
		timeout:           defaultAuthTimeout,
	}).authenticate(ctx)
}

func (a authAdapter) authenticate(callerCtx context.Context) (Credential, error) {
	timeout := a.timeout
	if timeout <= 0 || timeout > defaultAuthTimeout {
		timeout = defaultAuthTimeout
	}
	authCtx, cancel := context.WithTimeout(callerCtx, timeout)
	defer cancel()

	if err := authContextError(callerCtx, authCtx); err != nil {
		return Credential{}, err
	}

	resolve := a.resolveExecutable
	if resolve == nil {
		resolve = resolveGitHubCLI
	}
	executable, err := resolve()
	if err != nil {
		if contextErr := authContextError(callerCtx, authCtx); contextErr != nil {
			return Credential{}, contextErr
		}
		return Credential{}, classifyResolutionError(err)
	}
	if err := authContextError(callerCtx, authCtx); err != nil {
		return Credential{}, err
	}
	if err := validateExecutablePath(executable, runtime.GOOS == "windows"); err != nil {
		return Credential{}, err
	}

	runner := a.runner
	if runner == nil {
		runner = execProcessRunner{}
	}
	environment := a.environment
	if environment == nil {
		environment = os.Environ
	}
	childEnv := childEnvironment(environment(), runtime.GOOS == "windows")

	var output boundedCapture
	output.data = make([]byte, 0, maxAuthOutput)
	output.cancel = cancel
	args := []string{"auth", "token", "--hostname", "github.com", "--no-refresh"}
	if err := authContextError(callerCtx, authCtx); err != nil {
		return Credential{}, err
	}
	if err := runner.Run(authCtx, executable, args, childEnv, &output); err != nil {
		defer clearBytes(output.data)
		if output.overflow {
			return Credential{}, ErrAuthenticationOutputSize
		}
		if contextErr := authContextError(callerCtx, authCtx); contextErr != nil {
			return Credential{}, contextErr
		}
		return Credential{}, ErrAuthenticationExecution
	}
	defer clearBytes(output.data)
	if output.overflow {
		return Credential{}, ErrAuthenticationOutputSize
	}
	if err := authContextError(callerCtx, authCtx); err != nil {
		return Credential{}, err
	}

	value, err := parseCredential(output.data)
	if err != nil {
		return Credential{}, err
	}
	return Credential{value: value}, nil
}

type execProcessRunner struct{}

func (execProcessRunner) Run(ctx context.Context, executable string, args, env []string, stdout io.Writer) error {
	command := exec.CommandContext(ctx, executable, args...)
	command.Env = env
	command.Stdin = nil
	command.Stdout = stdout
	command.Stderr = io.Discard
	// WaitDelay configures pipe cleanup; it is not an absolute wall-clock bound.
	// Context cancellation terminates the direct gh process but does not
	// guarantee termination of arbitrary descendants, especially on Windows.
	command.WaitDelay = processWaitDelay
	return command.Run()
}

func resolveGitHubCLI() (string, error) {
	return resolveGitHubCLIWith(exec.LookPath, runtime.GOOS == "windows")
}

func resolveGitHubCLIWith(lookPath func(string) (string, error), windows bool) (string, error) {
	program := "gh"
	if windows {
		program = "gh.exe"
	}
	executable, err := lookPath(program)
	if err != nil {
		return "", classifyResolutionError(err)
	}
	if err := validateExecutablePath(executable, windows); err != nil {
		return "", err
	}
	return executable, nil
}

func classifyResolutionError(err error) error {
	switch {
	case errors.Is(err, ErrUnsafeExecutable), errors.Is(err, exec.ErrDot):
		return ErrUnsafeExecutable
	case errors.Is(err, ErrExecutableNotFound), errors.Is(err, exec.ErrNotFound), errors.Is(err, os.ErrNotExist):
		return ErrExecutableNotFound
	default:
		return ErrAuthenticationExecution
	}
}

func validateExecutablePath(executable string, windows bool) error {
	if executable == "" || !filepath.IsAbs(executable) {
		return ErrUnsafeExecutable
	}
	if windows && isWindowsBatchOrCommand(executable) {
		return ErrUnsafeExecutable
	}
	return nil
}

func isWindowsBatchOrCommand(path string) bool {
	extension := strings.ToLower(filepath.Ext(path))
	return extension == ".bat" || extension == ".cmd"
}

func childEnvironment(parent []string, windows bool) []string {
	result := make([]string, 0, len(parent)+4)
	indexes := make(map[string]int, len(parent))
	for _, entry := range parent {
		key, _, ok := splitEnvironmentEntry(entry, windows)
		if !ok || isControlledEnvironmentKey(key, windows) {
			continue
		}
		indexKey := key
		if windows {
			indexKey = strings.ToUpper(key)
		}
		if index, exists := indexes[indexKey]; exists {
			result[index] = entry
			continue
		}
		indexes[indexKey] = len(result)
		result = append(result, entry)
	}
	result = append(result,
		"GH_PROMPT_DISABLED=1",
		"GH_NO_UPDATE_NOTIFIER=1",
		"GH_NO_EXTENSION_UPDATE_NOTIFIER=1",
		"GH_TELEMETRY=false",
	)
	return result
}

func splitEnvironmentEntry(entry string, windows bool) (string, string, bool) {
	separator := strings.IndexByte(entry, '=')
	if windows && separator == 0 {
		if next := strings.IndexByte(entry[1:], '='); next >= 0 {
			separator = next + 1
		}
	}
	if separator <= 0 {
		return "", "", false
	}
	return entry[:separator], entry[separator+1:], true
}

func isControlledEnvironmentKey(key string, windows bool) bool {
	if windows {
		key = strings.ToUpper(key)
	}
	switch key {
	case "GH_DEBUG", "DEBUG", "GH_PROMPT_DISABLED", "GH_NO_UPDATE_NOTIFIER", "GH_NO_EXTENSION_UPDATE_NOTIFIER", "GH_TELEMETRY":
		return true
	default:
		return false
	}
}

type boundedCapture struct {
	data     []byte
	overflow bool
	cancel   context.CancelFunc
}

func (capture *boundedCapture) Write(p []byte) (int, error) {
	remaining := maxAuthOutput - len(capture.data)
	if len(p) > remaining {
		if remaining > 0 {
			capture.data = append(capture.data, p[:remaining]...)
		}
		if !capture.overflow {
			capture.overflow = true
			if capture.cancel != nil {
				capture.cancel()
			}
		}
		return len(p), nil
	}
	capture.data = append(capture.data, p...)
	return len(p), nil
}

func parseCredential(raw []byte) (string, error) {
	if len(raw) > maxAuthOutput {
		return "", ErrAuthenticationOutputSize
	}
	end := len(raw)
	if end >= 2 && raw[end-2] == '\r' && raw[end-1] == '\n' {
		end -= 2
	} else if end >= 1 && raw[end-1] == '\n' {
		end--
	}
	if end == 0 {
		return "", ErrEmptyCredential
	}
	for _, value := range raw[:end] {
		if value < 0x21 || value > 0x7e {
			return "", ErrMalformedCredential
		}
	}
	return string(raw[:end]), nil
}

func authContextError(callerCtx, authCtx context.Context) error {
	if errors.Is(callerCtx.Err(), context.Canceled) {
		return ErrAuthenticationCanceled
	}
	if errors.Is(callerCtx.Err(), context.DeadlineExceeded) || errors.Is(authCtx.Err(), context.DeadlineExceeded) {
		return ErrAuthenticationDeadline
	}
	if authCtx.Err() != nil {
		return ErrAuthenticationCanceled
	}
	return nil
}

func clearBytes(values []byte) {
	for index := range values {
		values[index] = 0
	}
}
