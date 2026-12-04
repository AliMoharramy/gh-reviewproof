package cli

import (
	"bytes"
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/AliMoharramy/gh-reviewproof/internal/github"
)

var (
	fuzzOwnerPattern = regexp.MustCompile(`^([A-Za-z0-9]|[A-Za-z0-9][A-Za-z0-9-]{0,37}[A-Za-z0-9])$`)
	fuzzRepoPattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
)

func TestInspectAcceptsSupportedTargetForms(t *testing.T) {
	maxOwner := strings.Repeat("a", 39)
	maxRepo := strings.Repeat("r", 100)
	maxNumber := "2147483647"
	maxURL := "https://github.com/" + maxOwner + "/" + maxRepo + "/pull/" + maxNumber + "/"
	maxShorthand := maxOwner + "/" + maxRepo + "#" + maxNumber
	if len(maxURL) != 176 || len(maxShorthand) != 151 {
		t.Fatalf("maximum target fixture lengths = URL:%d shorthand:%d, want URL:176 shorthand:151", len(maxURL), len(maxShorthand))
	}
	tests := []struct {
		name string
		args []string
	}{
		{name: "shorthand", args: []string{"inspect", "owner/repo#1"}},
		{name: "URL", args: []string{"inspect", "https://github.com/owner/repo/pull/1"}},
		{name: "URL trailing slash", args: []string{"inspect", "https://github.com/owner/repo/pull/1/"}},
		{name: "format terminal", args: []string{"inspect", "owner/repo#1", "--format", "terminal"}},
		{name: "format JSON", args: []string{"inspect", "owner/repo#1", "--format", "json"}},
		{name: "format Markdown", args: []string{"inspect", "owner/repo#1", "--format", "markdown"}},
		{name: "both option orders A", args: []string{"inspect", "owner/repo#1", "--format", "json", "--unresolved"}},
		{name: "both option orders B", args: []string{"inspect", "owner/repo#1", "--unresolved", "--format", "markdown"}},
		{name: "single character names", args: []string{"inspect", "a/r#1"}},
		{name: "maximum name lengths", args: []string{"inspect", maxOwner + "/" + maxRepo + "#1"}},
		{name: "maximum PR number", args: []string{"inspect", "owner/repo#2147483647"}},
		{name: "maximum-length URL with trailing slash", args: []string{"inspect", maxURL}},
		{name: "maximum-length shorthand", args: []string{"inspect", maxShorthand}},
		{name: "repository punctuation", args: []string{"inspect", "a--b/.repo_2.#1"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseInspectArgs(test.args[1:]); err != nil {
				t.Fatalf("parseInspectArgs() error = %v, want nil", err)
			}
			var stdout bytes.Buffer
			var stderr bytes.Buffer

			runtime := testInspectRuntime()
			runtime.authenticate = func(context.Context) (github.Credential, error) {
				return github.Credential{}, github.ErrExecutableNotFound
			}
			code := runContextWithRuntime(context.Background(), test.args, &stdout, &stderr, runtime)

			if code != 1 {
				t.Errorf("Run() exit code = %d, want 1", code)
			}
			if got := stdout.String(); got != "" {
				t.Errorf("Run() stdout = %q, want empty", got)
			}
			if got, want := stderr.String(), "GitHub CLI was not found\n"; got != want {
				t.Errorf("inspect dispatch stderr = %q, want safe authentication diagnostic %q", got, want)
			}
		})
	}
}

func TestInspectRejectsMalformedTargets(t *testing.T) {
	maxOwner := strings.Repeat("a", 40)
	maxRepo := strings.Repeat("r", 101)
	validMaxOwner := strings.Repeat("a", 39)
	validMaxRepo := strings.Repeat("r", 100)
	maxURL := "https://github.com/" + validMaxOwner + "/" + validMaxRepo + "/pull/2147483647/"
	maxShorthand := validMaxOwner + "/" + validMaxRepo + "#2147483647"
	if len(maxURL) != 176 || len(maxShorthand) != 151 {
		t.Fatalf("maximum target fixture lengths = URL:%d shorthand:%d, want URL:176 shorthand:151", len(maxURL), len(maxShorthand))
	}
	tests := []struct {
		name   string
		target string
	}{
		{name: "missing target", target: ""},
		{name: "HTTP scheme", target: "http://github.com/owner/repo/pull/1"},
		{name: "other scheme", target: "ftp://github.com/owner/repo/pull/1"},
		{name: "non-GitHub host", target: "https://gitlab.com/owner/repo/pull/1"},
		{name: "deceptive host suffix", target: "https://github.com.evil/owner/repo/pull/1"},
		{name: "host subdomain", target: "https://www.github.com/owner/repo/pull/1"},
		{name: "host casing", target: "https://GitHub.com/owner/repo/pull/1"},
		{name: "scheme casing", target: "HTTPS://github.com/owner/repo/pull/1"},
		{name: "userinfo", target: "https://user@github.com/owner/repo/pull/1"},
		{name: "explicit port", target: "https://github.com:443/owner/repo/pull/1"},
		{name: "query", target: "https://github.com/owner/repo/pull/1?x=1"},
		{name: "fragment", target: "https://github.com/owner/repo/pull/1#fragment"},
		{name: "percent escape", target: "owner/repo%20name#1"},
		{name: "encoded slash", target: "owner/repo%2Fname#1"},
		{name: "encoded dot", target: "https://github.com/owner/%2e%2e/pull/1"},
		{name: "backslash", target: `owner/repo\name#1`},
		{name: "URL backslash", target: `https://github.com/owner/repo\pull/1`},
		{name: "repeated shorthand slash", target: "owner//repo#1"},
		{name: "repeated URL slash", target: "https://github.com/owner//repo/pull/1"},
		{name: "double trailing URL slash", target: "https://github.com/owner/repo/pull/1//"},
		{name: "extra URL path component", target: "https://github.com/owner/repo/pull/1/extra"},
		{name: "missing owner", target: "/repo#1"},
		{name: "missing URL owner", target: "https://github.com/pull/1"},
		{name: "missing repository", target: "owner/#1"},
		{name: "missing number", target: "owner/repo#"},
		{name: "missing URL repository", target: "https://github.com/owner/pull/1"},
		{name: "missing URL number", target: "https://github.com/owner/repo/pull/"},
		{name: "URL dot segment", target: "https://github.com/owner/./pull/1"},
		{name: "URL dotdot segment", target: "https://github.com/owner/../pull/1"},
		{name: "malformed hash", target: "owner/repo##1"},
		{name: "extra hash", target: "owner/repo#1#2"},
		{name: "non-ASCII owner", target: "øwner/repo#1"},
		{name: "non-ASCII repository", target: "owner/répo#1"},
		{name: "Unicode decimal digit", target: "owner/repo#١"},
		{name: "owner whitespace", target: "own er/repo#1"},
		{name: "repository whitespace", target: "owner/re po#1"},
		{name: "number whitespace", target: "owner/repo#1 "},
		{name: "leading whitespace", target: " owner/repo#1"},
		{name: "owner control", target: "owner\x00/repo#1"},
		{name: "repository control", target: "owner/repo\x1b#1"},
		{name: "number control", target: "owner/repo#1\n"},
		{name: "zero number", target: "owner/repo#0"},
		{name: "negative number", target: "owner/repo#-1"},
		{name: "positive sign", target: "owner/repo#+1"},
		{name: "leading zero", target: "owner/repo#01"},
		{name: "overflow number", target: "owner/repo#2147483648"},
		{name: "very long number", target: "owner/repo#999999999999999999999999999999999999"},
		{name: "owner begins with hyphen", target: "-owner/repo#1"},
		{name: "owner ends with hyphen", target: "owner-/repo#1"},
		{name: "owner underscore", target: "own_er/repo#1"},
		{name: "repository unsupported punctuation", target: "owner/repo!name#1"},
		{name: "repository dot", target: "owner/.#1"},
		{name: "repository dotdot", target: "owner/..#1"},
		{name: "owner length over limit", target: maxOwner + "/repo#1"},
		{name: "repository length over limit", target: "owner/" + maxRepo + "#1"},
		{name: "URL one byte beyond target limit", target: maxURL + "x"},
		{name: "shorthand one byte beyond target limit", target: maxShorthand + "x"},
		{name: "very long slash-heavy malformed URL", target: "https://github.com/" + strings.Repeat("/", 1<<16)},
		{name: "very long malformed shorthand", target: "owner/" + strings.Repeat("/", 1<<16) + "#1"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseTarget(test.target); err == nil {
				t.Errorf("parseTarget(%q) error = nil, want rejection", test.target)
			}
			var stdout bytes.Buffer
			var stderr bytes.Buffer

			code := Run([]string{"inspect", test.target}, &stdout, &stderr)

			if code != 2 {
				t.Errorf("Run() exit code = %d, want 2", code)
			}
			if got := stdout.String(); got != "" {
				t.Errorf("Run() stdout = %q, want empty", got)
			}
			if got := stderr.String(); got == "" || !strings.Contains(got, "usage") {
				t.Errorf("Run() stderr = %q, want a safe usage diagnostic", got)
			}
		})
	}
}

func TestParseTargetReturnsStructuredValues(t *testing.T) {
	maxOwner := strings.Repeat("a", 39)
	maxRepo := strings.Repeat("r", 100)
	tests := []struct {
		name  string
		input string
		want  prTarget
	}{
		{name: "shorthand preserves casing", input: "Org/Repo#7", want: prTarget{owner: "Org", repository: "Repo", number: 7}},
		{name: "URL", input: "https://github.com/Owner/Repository/pull/1", want: prTarget{owner: "Owner", repository: "Repository", number: 1}},
		{name: "URL trailing slash", input: "https://github.com/O/R/pull/2147483647/", want: prTarget{owner: "O", repository: "R", number: 2147483647}},
		{name: "minimum components", input: "a/r#1", want: prTarget{owner: "a", repository: "r", number: 1}},
		{name: "maximum component lengths", input: maxOwner + "/" + maxRepo + "#1", want: prTarget{owner: maxOwner, repository: maxRepo, number: 1}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseTarget(test.input)
			if err != nil {
				t.Fatalf("parseTarget() error = %v, want nil", err)
			}
			if got != test.want {
				t.Errorf("parseTarget() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestParseInspectArgsReturnsStructuredOptions(t *testing.T) {
	target := prTarget{owner: "Org", repository: "Repo", number: 7}
	tests := []struct {
		name string
		args []string
		want inspectArgs
	}{
		{name: "defaults", args: []string{"Org/Repo#7"}, want: inspectArgs{target: target, options: inspectOptions{format: formatTerminal}}},
		{name: "explicit terminal", args: []string{"Org/Repo#7", "--format", "terminal"}, want: inspectArgs{target: target, options: inspectOptions{format: formatTerminal}}},
		{name: "JSON", args: []string{"Org/Repo#7", "--format", "json"}, want: inspectArgs{target: target, options: inspectOptions{format: formatJSON}}},
		{name: "Markdown", args: []string{"Org/Repo#7", "--format", "markdown"}, want: inspectArgs{target: target, options: inspectOptions{format: formatMarkdown}}},
		{name: "unresolved", args: []string{"Org/Repo#7", "--unresolved"}, want: inspectArgs{target: target, options: inspectOptions{format: formatTerminal, unresolved: true}}},
		{name: "format then unresolved", args: []string{"Org/Repo#7", "--format", "json", "--unresolved"}, want: inspectArgs{target: target, options: inspectOptions{format: formatJSON, unresolved: true}}},
		{name: "unresolved then format", args: []string{"Org/Repo#7", "--unresolved", "--format", "markdown"}, want: inspectArgs{target: target, options: inspectOptions{format: formatMarkdown, unresolved: true}}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseInspectArgs(test.args)
			if err != nil {
				t.Fatalf("parseInspectArgs() error = %v, want nil", err)
			}
			if got != test.want {
				t.Errorf("parseInspectArgs() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func FuzzParseTarget(f *testing.F) {
	for _, seed := range []string{
		"owner/repo#1",
		"https://github.com/Owner/Repo/pull/2147483647",
		"https://github.com/owner/repo/pull/1/",
		"owner/repo#0",
		"owner/repo#01",
		"https://github.com.evil/owner/repo/pull/1",
		"owner/repo%2Fname#1",
		"owner/repo#1\x1b",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, input string) {
		target, err := parseTarget(input)
		if err != nil {
			return
		}

		if !fuzzOwnerPattern.MatchString(target.owner) {
			t.Fatalf("accepted owner violates independent grammar: %q", target.owner)
		}
		if !fuzzRepoPattern.MatchString(target.repository) || target.repository == "." || target.repository == ".." {
			t.Fatalf("accepted repository violates independent grammar: %q", target.repository)
		}
		if target.number < 1 || int64(target.number) > 2147483647 {
			t.Fatalf("accepted PR number is out of range: %d", target.number)
		}
		if strings.Contains(input, "%") {
			t.Fatal("accepted input containing percent escape marker")
		}
		number := strconv.FormatInt(int64(target.number), 10)
		shorthand := target.owner + "/" + target.repository + "#" + number
		url := "https://github.com/" + target.owner + "/" + target.repository + "/pull/" + number
		if input != shorthand && input != url && input != url+"/" {
			t.Fatalf("accepted input is not an exact supported form: %q", input)
		}
		for _, character := range input {
			if unicode.IsControl(character) {
				t.Fatal("accepted input containing a control character")
			}
		}

		normalized := target.owner + "/" + target.repository + "#" + strconv.FormatInt(int64(target.number), 10)
		roundTripped, err := parseTarget(normalized)
		if err != nil || roundTripped != target {
			t.Fatalf("normalized target %q did not round-trip: value=%#v error=%v", normalized, roundTripped, err)
		}
	})
}
