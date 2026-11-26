package cli

import (
	"bytes"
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
			name: "without target",
			args: []string{"inspect"},
		},
		{
			name: "with target",
			args: []string{"inspect", "owner/repo#1"},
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
