package github

import (
	"errors"
	"net/url"
	"strings"
	"unicode/utf8"
)

const maxCommentsRelationValueBytes = maxCommentsLinkBytes

var (
	errCommentsLinkSyntax    = errors.New("review comments Link metadata is malformed")
	errCommentsLinkAmbiguous = errors.New("review comments Link metadata has ambiguous next relations")
)

// parseCommentsLinkValues accepts a bounded RFC 8288 subset: angle-bracket
// URI references; token parameter names and values; quoted values with
// visible-ASCII quoted-pair escapes; and tokenized rel values. It deliberately
// rejects duplicate rel parameters and every duplicate next relation. Commas
// and semicolons are separators only outside URI references and quoted values.
func parseCommentsLinkValues(values [][]byte) (string, bool, error) {
	if len(values) == 0 || len(values) > maxCommentsLinkValues {
		return "", false, errCommentsLinkSyntax
	}
	var next string
	foundNext := false
	for _, value := range values {
		if len(value) == 0 || len(value) > maxCommentsLinkBytes || !utf8.Valid(value) {
			return "", false, errCommentsLinkSyntax
		}
		for _, current := range value {
			if (current < 0x20 && current != '\t') || current == 0x7f {
				return "", false, errCommentsLinkSyntax
			}
		}
		parsed, err := parseCommentsLinkField(value)
		if err != nil {
			return "", false, err
		}
		for _, link := range parsed {
			if !link.next {
				continue
			}
			if foundNext {
				return "", false, errCommentsLinkAmbiguous
			}
			foundNext = true
			next = strings.Clone(link.target)
		}
	}
	return next, foundNext, nil
}

type parsedCommentsLink struct {
	target string
	next   bool
}

func parseCommentsLinkField(value []byte) ([]parsedCommentsLink, error) {
	links := make([]parsedCommentsLink, 0, 2)
	position := 0
	skipHTTPWhitespace(value, &position)
	if position == len(value) {
		return nil, errCommentsLinkSyntax
	}
	for {
		if position >= len(value) || value[position] != '<' {
			return nil, errCommentsLinkSyntax
		}
		position++
		targetStart := position
		for position < len(value) && value[position] != '>' {
			current := value[position]
			if current == '<' || current == '"' || current == '\\' || current <= 0x20 || current == 0x7f {
				return nil, errCommentsLinkSyntax
			}
			position++
		}
		if position >= len(value) {
			return nil, errCommentsLinkSyntax
		}
		targetBytes := value[targetStart:position]
		position++
		if _, err := url.Parse(string(targetBytes)); err != nil {
			return nil, errCommentsLinkSyntax
		}
		link := parsedCommentsLink{target: string(targetBytes)}
		relSeen := false
		relNextSeen := false
		skipHTTPWhitespace(value, &position)
		for position < len(value) && value[position] == ';' {
			position++
			skipHTTPWhitespace(value, &position)
			name, ok := parseHTTPToken(value, &position)
			if !ok {
				return nil, errCommentsLinkSyntax
			}
			skipHTTPWhitespace(value, &position)
			var parameterValue []byte
			valuePresent := false
			if position < len(value) && value[position] == '=' {
				position++
				skipHTTPWhitespace(value, &position)
				valuePresent = true
				if position < len(value) && value[position] == '"' {
					quoted, ok := parseCommentsQuotedString(value, &position)
					if !ok {
						return nil, errCommentsLinkSyntax
					}
					parameterValue = quoted
				} else {
					tokenStart := position
					if _, ok := parseHTTPToken(value, &position); !ok {
						return nil, errCommentsLinkSyntax
					}
					parameterValue = value[tokenStart:position]
				}
			}
			if asciiEqualFold(name, "rel") {
				if relSeen || !valuePresent {
					return nil, errCommentsLinkSyntax
				}
				relSeen = true
				isNext, duplicateNext, ok := parseCommentsRelations(parameterValue)
				if !ok {
					return nil, errCommentsLinkSyntax
				}
				if duplicateNext {
					return nil, errCommentsLinkAmbiguous
				}
				link.next = isNext
				relNextSeen = isNext
			}
			skipHTTPWhitespace(value, &position)
			if position < len(value) && value[position] != ';' && value[position] != ',' {
				return nil, errCommentsLinkSyntax
			}
		}
		if relNextSeen {
			link.next = true
		}
		links = append(links, link)
		skipHTTPWhitespace(value, &position)
		if position == len(value) {
			return links, nil
		}
		if value[position] != ',' {
			return nil, errCommentsLinkSyntax
		}
		position++
		skipHTTPWhitespace(value, &position)
		if position == len(value) {
			return nil, errCommentsLinkSyntax
		}
	}
}

func parseCommentsQuotedString(value []byte, position *int) ([]byte, bool) {
	if position == nil || *position >= len(value) || value[*position] != '"' {
		return nil, false
	}
	*position++
	result := make([]byte, 0, 32)
	for *position < len(value) {
		current := value[*position]
		*position++
		switch current {
		case '"':
			if len(result) > maxCommentsRelationValueBytes {
				return nil, false
			}
			return result, true
		case '\\':
			if *position >= len(value) {
				return nil, false
			}
			escaped := value[*position]
			*position++
			if escaped < 0x20 || escaped > 0x7e {
				return nil, false
			}
			result = append(result, escaped)
		default:
			if current < 0x20 && current != '\t' || current == 0x7f {
				return nil, false
			}
			result = append(result, current)
		}
		if len(result) > maxCommentsRelationValueBytes {
			return nil, false
		}
	}
	return nil, false
}

func parseCommentsRelations(value []byte) (containsNext, duplicateNext, ok bool) {
	position := 0
	seenToken := false
	for position < len(value) {
		for position < len(value) && isHTTPWhitespace(value[position]) {
			position++
		}
		if position == len(value) {
			break
		}
		start := position
		for position < len(value) && !isHTTPWhitespace(value[position]) {
			position++
		}
		relation := value[start:position]
		if !validRelationType(relation) {
			return false, false, false
		}
		if asciiEqualFold(string(relation), "next") {
			if containsNext {
				duplicateNext = true
			}
			containsNext = true
		}
		seenToken = true
	}
	return containsNext, duplicateNext, seenToken
}

func validRelationType(value []byte) bool {
	if len(value) == 0 {
		return false
	}
	if isHTTPToken(value) {
		return true
	}
	parsed, err := url.Parse(string(value))
	return err == nil && parsed.IsAbs() && parsed.Scheme != ""
}

func parseHTTPToken(value []byte, position *int) (string, bool) {
	if position == nil {
		return "", false
	}
	start := *position
	for *position < len(value) && isHTTPTokenByte(value[*position]) {
		*position++
	}
	if *position == start {
		return "", false
	}
	return string(value[start:*position]), true
}

func isHTTPToken(value []byte) bool {
	if len(value) == 0 {
		return false
	}
	for _, current := range value {
		if !isHTTPTokenByte(current) {
			return false
		}
	}
	return true
}

func isHTTPTokenByte(value byte) bool {
	if value >= '0' && value <= '9' || value >= 'A' && value <= 'Z' || value >= 'a' && value <= 'z' {
		return true
	}
	switch value {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}

func skipHTTPWhitespace(value []byte, position *int) {
	for position != nil && *position < len(value) && isHTTPWhitespace(value[*position]) {
		*position++
	}
}

func isHTTPWhitespace(value byte) bool { return value == ' ' || value == '\t' }

func asciiEqualFold(left, right string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		first, second := left[index], right[index]
		if first >= 'A' && first <= 'Z' {
			first += 'a' - 'A'
		}
		if second >= 'A' && second <= 'Z' {
			second += 'a' - 'A'
		}
		if first != second {
			return false
		}
	}
	return true
}
