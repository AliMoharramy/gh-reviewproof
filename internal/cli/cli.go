package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
)

const ToolVersion = "0.1.0-alpha"

const helpText = "Usage: gh-reviewproof <command>\n\nCommands:\n  inspect   Inspect pull request review evidence\n\nInspect usage:\n  gh-reviewproof inspect TARGET [--format terminal|json|markdown] [--unresolved]\n\nOptions:\n  --help    Show this help\n  --version Show version\n"

// The candidate workflow sets buildChannel with the Go linker's -X flag.
// Unknown values retain the development label. Never print linker input.
var buildChannel string

var versionText = versionForChannel(buildChannel)

func versionForChannel(channel string) string {
	if channel == "alpha" {
		return "gh-reviewproof " + ToolVersion + "\n"
	}
	return "gh-reviewproof " + ToolVersion + " (development)\n"
}

const (
	maxUnknownCommandBytes           = 64
	maxUnknownCommandDiagnosticBytes = 320
	unknownCommandTooLongDiagnostic  = "unknown command: input is too long\n"
)

// Run dispatches the supported CLI behavior and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	return RunContext(context.Background(), args, stdout, stderr)
}

// RunContext dispatches CLI behavior using the caller's cancellation and
// deadline. The compatibility Run entry point supplies its own background
// context for existing callers.
func RunContext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runContextWithRuntime(ctx, args, stdout, stderr, productionInspectRuntime())
}

func runContextWithRuntime(ctx context.Context, args []string, stdout, stderr io.Writer, runtime inspectRuntime) int {
	if ctx == nil {
		writeDiagnostic(stderr, "invalid invocation context\n")
		return 1
	}
	if len(args) == 0 {
		writeDiagnostic(stderr, "a command is required (use --help)\n")
		return 2
	}

	if len(args) == 1 && args[0] == "--help" {
		if err := writeAll(stdout, []byte(helpText)); err != nil {
			writeDiagnostic(stderr, "failed to write command output\n")
			return 1
		}
		return 0
	}
	if len(args) == 1 && args[0] == "--version" {
		if err := writeAll(stdout, []byte(versionText)); err != nil {
			writeDiagnostic(stderr, "failed to write command output\n")
			return 1
		}
		return 0
	}
	if args[0] == "inspect" {
		parsed, err := parseInspectArgs(args[1:])
		if err != nil {
			writeDiagnostic(stderr, inspectUsageDiagnostic)
			return 2
		}
		target, err := domain.NewTarget(parsed.target.owner, parsed.target.repository, int64(parsed.target.number))
		if err != nil {
			writeDiagnostic(stderr, inspectUsageDiagnostic)
			return 2
		}
		return runInspection(ctx, target, parsed.options, stdout, stderr, runtime)
	}

	writeDiagnostic(stderr, unknownCommandDiagnostic(args[0]))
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

func writeDiagnostic(writer io.Writer, diagnostic string) {
	_ = writeAll(writer, []byte(diagnostic))
}
