package cli

import (
	"bytes"
	"errors"
	"testing"
)

func TestHelpWritesUsageToStdout(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer

	code := Run([]string{"--help"}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("Run() exit code = %d, want 0", code)
	}
	if got, want := stdout.String(), "Usage: gh-reviewproof <command>\n\nCommands:\n  inspect   Not implemented\n\nOptions:\n  --help    Show this help\n  --version Show version\n"; got != want {
		t.Errorf("Run() stdout = %q, want %q", got, want)
	}
	if got := stderr.String(); got != "" {
		t.Errorf("Run() stderr = %q, want empty", got)
	}
}

func TestVersionWritesDevelopmentVersionToStdout(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer

	code := Run([]string{"--version"}, &stdout, &stderr)

	if code != 0 {
		t.Fatalf("Run() exit code = %d, want 0", code)
	}
	if got, want := stdout.String(), "gh-reviewproof 0.1.0-alpha (development)\n"; got != want {
		t.Errorf("Run() stdout = %q, want %q", got, want)
	}
	if got := stderr.String(); got != "" {
		t.Errorf("Run() stderr = %q, want empty", got)
	}
}

func TestMissingAndUnknownCommandsWriteDiagnosticsToStderr(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{
			name:       "missing command",
			args:       nil,
			wantStderr: "a command is required (use --help)\n",
		},
		{
			name:       "unknown command",
			args:       []string{"not-a-command"},
			wantStderr: "unknown command: \"not-a-command\"\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout bytes.Buffer
			var stderr bytes.Buffer

			code := Run(test.args, &stdout, &stderr)

			if code != 2 {
				t.Errorf("Run() exit code = %d, want 2", code)
			}
			if got := stdout.String(); got != "" {
				t.Errorf("Run() stdout = %q, want empty", got)
			}
			if got := stderr.String(); got != test.wantStderr {
				t.Errorf("Run() stderr = %q, want %q", got, test.wantStderr)
			}
		})
	}
}

func TestInspectIsExplicitlyNotImplemented(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{
			name: "target with default options",
			args: []string{"inspect", "owner/repo#1"},
		},
		{
			name: "target with options",
			args: []string{"inspect", "owner/repo#1", "--format", "json", "--unresolved"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout bytes.Buffer
			var stderr bytes.Buffer

			code := Run(test.args, &stdout, &stderr)

			if code != 1 {
				t.Errorf("Run() exit code = %d, want 1", code)
			}
			if got := stdout.String(); got != "" {
				t.Errorf("Run() stdout = %q, want empty", got)
			}
			if got, want := stderr.String(), "inspect is not implemented yet\n"; got != want {
				t.Errorf("Run() stderr = %q, want %q", got, want)
			}
		})
	}
}

func TestInspectRejectsInvalidArguments(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "missing target", args: []string{"inspect"}},
		{name: "invalid target", args: []string{"inspect", "owner/repo#0"}},
		{name: "options before target", args: []string{"inspect", "--format", "json", "owner/repo#1"}},
		{name: "duplicate format", args: []string{"inspect", "owner/repo#1", "--format", "json", "--format", "terminal"}},
		{name: "duplicate unresolved", args: []string{"inspect", "owner/repo#1", "--unresolved", "--unresolved"}},
		{name: "missing format value", args: []string{"inspect", "owner/repo#1", "--format"}},
		{name: "format value is another option", args: []string{"inspect", "owner/repo#1", "--format", "--unresolved"}},
		{name: "invalid format value", args: []string{"inspect", "owner/repo#1", "--format", "text"}},
		{name: "format value is case sensitive", args: []string{"inspect", "owner/repo#1", "--format", "JSON"}},
		{name: "unknown option", args: []string{"inspect", "owner/repo#1", "--verbose"}},
		{name: "subcommand help is unsupported", args: []string{"inspect", "--help"}},
		{name: "equals syntax", args: []string{"inspect", "owner/repo#1", "--format=json"}},
		{name: "short alias", args: []string{"inspect", "owner/repo#1", "-f", "json"}},
		{name: "short unresolved alias", args: []string{"inspect", "owner/repo#1", "-u"}},
		{name: "separator", args: []string{"inspect", "owner/repo#1", "--", "--unresolved"}},
		{name: "extra positional", args: []string{"inspect", "owner/repo#1", "extra"}},
		{name: "unresolved equals syntax", args: []string{"inspect", "owner/repo#1", "--unresolved=true"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseInspectArgs(test.args[1:]); err == nil {
				t.Errorf("parseInspectArgs() error = nil, want rejection")
			}
			var stdout bytes.Buffer
			var stderr bytes.Buffer

			code := Run(test.args, &stdout, &stderr)

			if code != 2 {
				t.Errorf("Run() exit code = %d, want 2", code)
			}
			if got := stdout.String(); got != "" {
				t.Errorf("Run() stdout = %q, want empty", got)
			}
			if got := stderr.String(); got == "" || !bytes.Contains([]byte(got), []byte("usage")) {
				t.Errorf("Run() stderr = %q, want a safe usage diagnostic", got)
			}
		})
	}
}

func TestInspectInvalidInputDiagnosticIsBoundedAndDoesNotEchoInput(t *testing.T) {
	raw := "owner/" + string([]byte{0x1b}) + "[2J" + string(bytes.Repeat([]byte{'x'}, 1<<20))
	var stdout bytes.Buffer
	var stderr bytes.Buffer

	code := Run([]string{"inspect", raw}, &stdout, &stderr)

	if code != 2 {
		t.Errorf("Run() exit code = %d, want 2", code)
	}
	if got := stdout.String(); got != "" {
		t.Errorf("Run() stdout = %q, want empty", got)
	}
	if got := stderr.String(); got == "" || len(got) > 256 || bytes.Contains([]byte(got), []byte(raw)) {
		t.Errorf("Run() stderr is not a bounded safe diagnostic: length=%d", len(got))
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("destination unavailable")
}

func TestHelpOutputWriterFailureReturnsSafeFailure(t *testing.T) {
	var stderr bytes.Buffer

	code := Run([]string{"--help"}, failingWriter{}, &stderr)

	if code != 1 {
		t.Errorf("Run() exit code = %d, want 1", code)
	}
	if got := stderr.String(); got != "failed to write command output\n" {
		t.Errorf("Run() stderr = %q, want safe writer diagnostic", got)
	}
}

func TestVersionOutputWriterFailureReturnsSafeFailure(t *testing.T) {
	var stderr bytes.Buffer

	code := Run([]string{"--version"}, failingWriter{}, &stderr)

	if code != 1 {
		t.Errorf("Run() exit code = %d, want 1", code)
	}
	if got := stderr.String(); got != "failed to write command output\n" {
		t.Errorf("Run() stderr = %q, want safe writer diagnostic", got)
	}
}
