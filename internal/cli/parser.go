package cli

import (
	"errors"
	"strconv"
	"strings"
)

const inspectUsageDiagnostic = "invalid inspect arguments; usage: inspect TARGET [--format terminal|json|markdown] [--unresolved]\n"

const (
	urlTargetPrefix            = "https://github.com/"
	pullPathComponent          = "pull"
	maxOwnerBytes              = 39
	maxRepositoryBytes         = 100
	maxPRNumberBytes           = 10
	pathSeparatorBytes         = 1
	hashSeparatorBytes         = 1
	optionalTrailingSlashBytes = 1
)

const (
	maxShorthandTargetBytes = maxOwnerBytes + pathSeparatorBytes + maxRepositoryBytes + hashSeparatorBytes + maxPRNumberBytes
	maxURLTargetBytes       = len(urlTargetPrefix) + maxOwnerBytes + pathSeparatorBytes + maxRepositoryBytes + pathSeparatorBytes + len(pullPathComponent) + pathSeparatorBytes + maxPRNumberBytes + optionalTrailingSlashBytes
)

type prTarget struct {
	owner      string
	repository string
	number     int32
}

type outputFormat string

const (
	formatTerminal outputFormat = "terminal"
	formatJSON     outputFormat = "json"
	formatMarkdown outputFormat = "markdown"
)

type inspectOptions struct {
	format     outputFormat
	unresolved bool
}

type inspectArgs struct {
	target  prTarget
	options inspectOptions
}

var errInvalidInspectArguments = errors.New("invalid inspect arguments")

func parseInspectArgs(args []string) (inspectArgs, error) {
	if len(args) == 0 {
		return inspectArgs{}, errInvalidInspectArguments
	}

	target, err := parseTarget(args[0])
	if err != nil {
		return inspectArgs{}, errInvalidInspectArguments
	}

	parsed := inspectArgs{
		target: target,
		options: inspectOptions{
			format: formatTerminal,
		},
	}
	formatSeen := false
	unresolvedSeen := false

	for index := 1; index < len(args); index++ {
		switch args[index] {
		case "--format":
			if formatSeen || index+1 >= len(args) {
				return inspectArgs{}, errInvalidInspectArguments
			}
			formatSeen = true
			index++
			switch args[index] {
			case string(formatTerminal):
				parsed.options.format = formatTerminal
			case string(formatJSON):
				parsed.options.format = formatJSON
			case string(formatMarkdown):
				parsed.options.format = formatMarkdown
			default:
				return inspectArgs{}, errInvalidInspectArguments
			}
		case "--unresolved":
			if unresolvedSeen {
				return inspectArgs{}, errInvalidInspectArguments
			}
			unresolvedSeen = true
			parsed.options.unresolved = true
		default:
			return inspectArgs{}, errInvalidInspectArguments
		}
	}

	return parsed, nil
}

func parseTarget(input string) (prTarget, error) {
	if len(input) > maxURLTargetBytes {
		return prTarget{}, errInvalidInspectArguments
	}
	isURL := strings.HasPrefix(input, urlTargetPrefix)
	if !isURL && len(input) > maxShorthandTargetBytes {
		return prTarget{}, errInvalidInspectArguments
	}
	if strings.Contains(input, "%") {
		return prTarget{}, errInvalidInspectArguments
	}

	var owner, repository, rawNumber string
	if isURL {
		parts := strings.Split(input[len(urlTargetPrefix):], "/")
		if len(parts) == 5 && parts[4] == "" {
			parts = parts[:4]
		}
		if len(parts) != 4 || parts[2] != pullPathComponent {
			return prTarget{}, errInvalidInspectArguments
		}
		owner, repository, rawNumber = parts[0], parts[1], parts[3]
	} else {
		beforeNumber, number, found := strings.Cut(input, "#")
		if !found || strings.Contains(number, "#") {
			return prTarget{}, errInvalidInspectArguments
		}
		owner, repository, found = strings.Cut(beforeNumber, "/")
		if !found || strings.Contains(repository, "/") {
			return prTarget{}, errInvalidInspectArguments
		}
		rawNumber = number
	}

	if !validOwner(owner) || !validRepository(repository) {
		return prTarget{}, errInvalidInspectArguments
	}
	number, err := parsePRNumber(rawNumber)
	if err != nil {
		return prTarget{}, errInvalidInspectArguments
	}

	return prTarget{owner: owner, repository: repository, number: number}, nil
}

func validOwner(owner string) bool {
	if len(owner) == 0 || len(owner) > maxOwnerBytes || !isASCIIAlphanumeric(owner[0]) || !isASCIIAlphanumeric(owner[len(owner)-1]) {
		return false
	}
	for index := 0; index < len(owner); index++ {
		if !isASCIIAlphanumeric(owner[index]) && owner[index] != '-' {
			return false
		}
	}
	return true
}

func validRepository(repository string) bool {
	if len(repository) == 0 || len(repository) > maxRepositoryBytes || repository == "." || repository == ".." {
		return false
	}
	for index := 0; index < len(repository); index++ {
		character := repository[index]
		if !isASCIIAlphanumeric(character) && character != '_' && character != '.' && character != '-' {
			return false
		}
	}
	return true
}

func parsePRNumber(raw string) (int32, error) {
	if len(raw) == 0 || raw[0] == '0' || len(raw) > maxPRNumberBytes {
		return 0, errInvalidInspectArguments
	}
	for index := 0; index < len(raw); index++ {
		if raw[index] < '0' || raw[index] > '9' {
			return 0, errInvalidInspectArguments
		}
	}
	number, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || number < 1 || number > 2147483647 {
		return 0, errInvalidInspectArguments
	}
	return int32(number), nil
}

func isASCIIAlphanumeric(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9'
}
