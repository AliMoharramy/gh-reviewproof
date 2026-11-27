package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	helpSyntheticToken  = "synthetic-helper-credential"
	helpSyntheticCanary = "synthetic-output-canary"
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

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--hold-pipe" {
		holdPipeUntilReleased()
		return
	}
	stdin, _ := io.ReadAll(os.Stdin)
	if reportPath := os.Getenv("RP_TEST_REPORT_PATH"); reportPath != "" {
		report := helperReport{
			Args:                      append([]string(nil), os.Args[1:]...),
			PromptDisabled:            hasOneEnvironmentValue("GH_PROMPT_DISABLED", "1"),
			GitHubDebugPresent:        hasEnvironmentKey("GH_DEBUG"),
			LegacyDebugPresent:        hasEnvironmentKey("DEBUG"),
			UpdateNotifierDisabled:    hasOneEnvironmentValue("GH_NO_UPDATE_NOTIFIER", "1"),
			ExtensionNotifierDisabled: hasOneEnvironmentValue("GH_NO_EXTENSION_UPDATE_NOTIFIER", "1"),
			TelemetryDisabled:         hasOneEnvironmentValue("GH_TELEMETRY", "false"),
			TokenEnvironmentNames:     tokenEnvironmentNames(),
			StdinBytes:                len(stdin),
		}
		if encoded, err := json.Marshal(report); err == nil {
			_ = os.WriteFile(reportPath, encoded, 0o600)
		}
	}

	mode := os.Getenv("RP_TEST_MODE")
	var exitCode int
	switch mode {
	case "sleep":
		time.Sleep(time.Duration(integerEnvironment("RP_TEST_SLEEP_MS")) * time.Millisecond)
	case "stderr-flood":
		writeRepeated(os.Stderr, integerEnvironment("RP_TEST_STDERR_BYTES"), 'x')
		_, _ = io.WriteString(os.Stderr, helpSyntheticCanary)
		writeOutput([]byte(helpSyntheticToken))
	case "output-flood":
		writeRepeated(os.Stdout, integerEnvironment("RP_TEST_OUTPUT_BYTES"), 'x')
	case "pipe-holder":
		holder := exec.Command(os.Args[0], "--hold-pipe")
		holder.Stdout = os.Stdout
		holder.Stderr = os.Stderr
		holder.Env = os.Environ()
		if err := holder.Start(); err != nil {
			exitCode = 23
		} else {
			writeOutput([]byte(helpSyntheticToken))
		}
	case "size":
		writeRepeated(os.Stdout, integerEnvironment("RP_TEST_OUTPUT_BYTES"), 'x')
		writeTerminator()
	case "lf":
		writeOutput([]byte(helpSyntheticToken + "\n"))
	case "crlf":
		writeOutput([]byte(helpSyntheticToken + "\r\n"))
	case "empty":
	case "canary":
		writeOutput([]byte(helpSyntheticCanary))
	case "partial-failure":
		writeOutput([]byte(helpSyntheticToken + "\n"))
		_, _ = io.WriteString(os.Stderr, helpSyntheticCanary)
		exitCode = 23
	case "unsupported-flag":
		writeOutput([]byte(helpSyntheticToken))
		if hasArgument("--no-refresh") {
			exitCode = 23
		}
	default:
		writeOutput([]byte(helpSyntheticToken))
	}
	if configured := integerEnvironment("RP_TEST_EXIT_CODE"); configured != 0 {
		exitCode = configured
	}
	if exitCode != 0 {
		os.Exit(exitCode)
	}
}

func holdPipeUntilReleased() {
	readyPath := os.Getenv("RP_TEST_HOLDER_READY")
	releasePath := os.Getenv("RP_TEST_HOLDER_RELEASE")
	exitedPath := os.Getenv("RP_TEST_HOLDER_EXITED")
	_ = os.WriteFile(readyPath, []byte("ready"), 0o600)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(releasePath); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = os.WriteFile(exitedPath, []byte("exited"), 0o600)
}

func writeOutput(value []byte) {
	_, _ = os.Stdout.Write(value)
}

func writeTerminator() {
	switch os.Getenv("RP_TEST_TERMINATOR") {
	case "lf":
		_, _ = io.WriteString(os.Stdout, "\n")
	case "crlf":
		_, _ = io.WriteString(os.Stdout, "\r\n")
	}
}

func writeRepeated(writer io.Writer, size int, value byte) {
	if size < 0 {
		return
	}
	var chunk [32 * 1024]byte
	for index := range chunk {
		chunk[index] = value
	}
	for size > 0 {
		count := size
		if count > len(chunk) {
			count = len(chunk)
		}
		if _, err := writer.Write(chunk[:count]); err != nil {
			return
		}
		size -= count
	}
}

func integerEnvironment(key string) int {
	value, _ := strconv.Atoi(os.Getenv(key))
	return value
}

func hasOneEnvironmentValue(want, value string) bool {
	count := 0
	for _, entry := range os.Environ() {
		key, current, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, want) {
			count++
			if current != value {
				return false
			}
		}
	}
	return count == 1
}

func hasEnvironmentKey(want string) bool {
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(key, want) {
			return true
		}
	}
	return false
}

func hasArgument(want string) bool {
	for _, argument := range os.Args[1:] {
		if argument == want {
			return true
		}
	}
	return false
}

func tokenEnvironmentNames() []string {
	var names []string
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(key) {
		case "GH_TOKEN", "GITHUB_TOKEN":
			names = append(names, strings.ToUpper(key))
		}
	}
	return names
}
