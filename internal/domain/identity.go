package domain

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalidSHA       = errors.New("invalid SHA")
	ErrInvalidTarget    = errors.New("invalid target")
	ErrInvalidRepoPath  = errors.New("invalid repository path")
	ErrInvalidLineRange = errors.New("invalid line range")
)

// SHA is a canonical, full Git commit identity. Its zero value is missing.
type SHA struct {
	value string
}

// ParseSHA accepts only a full 40-character hexadecimal SHA and canonicalizes
// its output to lowercase.
func ParseSHA(value string) (SHA, error) {
	if len(value) != 40 {
		return SHA{}, ErrInvalidSHA
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !isASCIIHex(c) {
			return SHA{}, ErrInvalidSHA
		}
	}
	return SHA{value: strings.ToLower(value)}, nil
}

// String returns the lowercase canonical form, or the empty string when SHA
// is missing.
func (s SHA) String() string {
	return s.value
}

// Valid reports whether SHA contains a full commit identity.
func (s SHA) Valid() bool {
	if len(s.value) != 40 {
		return false
	}
	for i := 0; i < len(s.value); i++ {
		if !isLowerASCIIHex(s.value[i]) {
			return false
		}
	}
	return true
}

func isASCIIHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func isLowerASCIIHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f'
}

// Target is a validated repository and positive pull request identity. The
// supplied owner and repository casing is preserved; API-canonical casing is
// an observation made elsewhere.
type Target struct {
	owner      string
	repository string
	number     int32
}

// NewTarget validates owner and repository components using the ratified C02
// ASCII grammar and the positive signed GraphQL Int range for the PR number.
func NewTarget(owner, repository string, number int64) (Target, error) {
	if !validOwner(owner) || !validRepository(repository) || number < 1 || number > 2147483647 {
		return Target{}, ErrInvalidTarget
	}
	return Target{owner: owner, repository: repository, number: int32(number)}, nil
}

func (t Target) Owner() string {
	return t.owner
}

func (t Target) Repository() string {
	return t.repository
}

func (t Target) PRNumber() int32 {
	return t.number
}

func (t Target) Valid() bool {
	return validOwner(t.owner) && validRepository(t.repository) && t.number >= 1
}

// SameRepository compares validated owner/repository identity without
// changing either target's supplied casing. PR numbers are not part of a
// repository identity.
func (t Target) SameRepository(other Target) bool {
	return t.Valid() && other.Valid() &&
		strings.EqualFold(t.owner, other.owner) && strings.EqualFold(t.repository, other.repository)
}

func validOwner(owner string) bool {
	if len(owner) == 0 || len(owner) > 39 || !isASCIIAlphanumeric(owner[0]) || !isASCIIAlphanumeric(owner[len(owner)-1]) {
		return false
	}
	for i := 0; i < len(owner); i++ {
		if !isASCIIAlphanumeric(owner[i]) && owner[i] != '-' {
			return false
		}
	}
	return true
}

func validRepository(repository string) bool {
	if len(repository) == 0 || len(repository) > 100 || repository == "." || repository == ".." {
		return false
	}
	for i := 0; i < len(repository); i++ {
		c := repository[i]
		if !isASCIIAlphanumeric(c) && c != '_' && c != '.' && c != '-' {
			return false
		}
	}
	return true
}

func isASCIIAlphanumeric(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// RepoPath is a validated, repository-relative path using slash-delimited
// Git path segments. It is not an operating-system filesystem path.
type RepoPath struct {
	value string
}

func NewRepoPath(value string) (RepoPath, error) {
	if value == "" || !utf8.ValidString(value) || value[0] == '/' {
		return RepoPath{}, ErrInvalidRepoPath
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return RepoPath{}, ErrInvalidRepoPath
		}
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return RepoPath{}, ErrInvalidRepoPath
		}
	}
	return RepoPath{value: value}, nil
}

func (p RepoPath) String() string {
	return p.value
}

func (p RepoPath) Valid() bool {
	if p.value == "" || !utf8.ValidString(p.value) || p.value[0] == '/' {
		return false
	}
	for _, r := range p.value {
		if unicode.IsControl(r) {
			return false
		}
	}
	for _, segment := range strings.Split(p.value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// LineRange is an inclusive line interval. The exported coordinates also let
// an observation retain malformed input; call Valid before trusting it.
type LineRange struct {
	Start int
	End   int
}

func NewLineRange(start, end int) (LineRange, error) {
	rangeValue := LineRange{Start: start, End: end}
	if !rangeValue.Valid() {
		return LineRange{}, ErrInvalidLineRange
	}
	return rangeValue, nil
}

// NewSingleLineRange normalizes a fact known to describe one line.
func NewSingleLineRange(line int) (LineRange, error) {
	return NewLineRange(line, line)
}

func (r LineRange) Valid() bool {
	return r.Start > 0 && r.End > 0 && r.Start <= r.End
}
