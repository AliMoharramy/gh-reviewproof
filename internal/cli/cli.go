package cli

import (
	"fmt"
	"io"
)

const helpText = "Usage: gh-reviewproof <command>\n\nCommands:\n  inspect   Not implemented\n\nOptions:\n  --help    Show this help\n  --version Show version\n"

const versionText = "gh-reviewproof 0.1.0-alpha (development)\n"

const (
	maxUnknownCommandBytes           = 64
	maxUnknownCommandDiagnosticBytes = 320
	unknownCommandTooLongDiagnostic  = "unknown command: input is too long\n"
)

// Run dispatches the supported CLI behavior and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, "a command is required (use --help)\n")
		return 2
	}

	if len(args) == 1 && args[0] == "--help" {
		if _, err := io.WriteString(stdout, helpText); err != nil {
			_, _ = io.WriteString(stderr, "failed to write command output\n")
			return 1
		}
		return 0
	}
	if len(args) == 1 && args[0] == "--version" {
		if _, err := io.WriteString(stdout, versionText); err != nil {
			_, _ = io.WriteString(stderr, "failed to write command output\n")
			return 1
		}
		return 0
	}
	if args[0] == "inspect" {
		if _, err := parseInspectArgs(args[1:]); err != nil {
			_, _ = io.WriteString(stderr, inspectUsageDiagnostic)
			return 2
		}
		_, _ = io.WriteString(stderr, "inspect is not implemented yet\n")
		return 1
	}

	_, _ = io.WriteString(stderr, unknownCommandDiagnostic(args[0]))
	return 2
}

func unknownCommandDiagnostic(command string) string {
	if len(command) > maxUnknownCommandBytes {
		return unknownCommandTooLongDiagnostic
	}

	diagnostic := fmt.Sprintf("unknown command: %q\n", command)
	if len(diagnostic) > maxUnknownCommandDiagnosticBytes {
		return unknownCommandTooLongDiagnostic
	}
	return diagnostic
}
