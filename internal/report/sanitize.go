package report

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// Human output is deliberately much smaller than the JSON contract. Each
	// field and dense list is bounded, and the complete document has a final
	// ceiling so it can be prepared before stdout publication.
	maxHumanFieldBytes      = 192
	maxHumanListItems       = 12
	maxHumanDocumentBytes   = 32 << 20
	humanAbbreviationMarker = "…[abbreviated]"
)

// SanitizeTerminalText returns bounded literal text for terminal diagnostics.
// Invalid UTF-8, controls, format characters, invisible selectors, and line
// breaks are shown as visible escapes; ordinary Unicode remains unchanged.
// A shortened value ends with an explicit abbreviation marker.
func SanitizeTerminalText(value string, maxBytes int) string {
	return sanitizeLiteral(value, maxBytes, false)
}

// EscapeMarkdownText applies the same visible escaping policy as terminal
// output and then escapes Markdown syntax. It is for literal metadata only;
// callers must build trusted structure separately.
func EscapeMarkdownText(value string, maxBytes int) string {
	return sanitizeLiteral(value, maxBytes, true)
}

func sanitizeLiteral(value string, maxBytes int, markdown bool) string {
	if maxBytes < len(humanAbbreviationMarker) {
		maxBytes = len(humanAbbreviationMarker)
	}
	contentLimit := maxBytes - len(humanAbbreviationMarker)
	var output strings.Builder
	if contentLimit > 0 {
		output.Grow(min(contentLimit, len(value)))
	}

	for offset := 0; offset < len(value); {
		r, size := utf8.DecodeRuneInString(value[offset:])
		var literal string
		if r == utf8.RuneError && size == 1 {
			literal = fmt.Sprintf(`\x%02X`, value[offset])
		} else {
			literal = escapedRune(r)
		}
		if markdown {
			literal = escapeMarkdownSyntax(literal)
		}
		if output.Len()+len(literal) > contentLimit {
			output.WriteString(humanAbbreviationMarker)
			return output.String()
		}
		output.WriteString(literal)
		offset += size
	}
	return output.String()
}

func escapedRune(r rune) string {
	switch r {
	case '\\':
		return `\\`
	case '\n':
		return `\n`
	case '\r':
		return `\r`
	case '\t':
		return `\t`
	}
	if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || isInvisibleRune(r) ||
		r == '\u2028' || r == '\u2029' {
		return fmt.Sprintf(`\u{%X}`, r)
	}
	return string(r)
}

func isInvisibleRune(r rune) bool {
	switch {
	case r == '\u034F':
		return true
	case r >= '\u115F' && r <= '\u1160':
		return true
	case r >= '\u17B4' && r <= '\u17B5':
		return true
	case r >= '\u180B' && r <= '\u180F':
		return true
	case r >= '\uFE00' && r <= '\uFE0F':
		return true
	case r >= '\U000E0100' && r <= '\U000E01EF':
		return true
	default:
		return false
	}
}

func escapeMarkdownSyntax(value string) string {
	const markdownPunctuation = "\\`*_{}[]<>#+-.!|~"
	var output strings.Builder
	output.Grow(len(value))
	for _, r := range value {
		if strings.ContainsRune(markdownPunctuation, r) {
			output.WriteByte('\\')
		}
		output.WriteRune(r)
	}
	return output.String()
}

type boundedHumanDocument struct {
	output strings.Builder
	err    error
}

func (document *boundedHumanDocument) write(value string) {
	if document.err != nil {
		return
	}
	if len(value) > maxHumanDocumentBytes-document.output.Len() {
		document.err = errHumanDocumentLimit
		return
	}
	document.output.WriteString(value)
}

func (document *boundedHumanDocument) line(value string) {
	document.write(value)
	document.write("\n")
}

func (document *boundedHumanDocument) finish() (string, error) {
	if document.err != nil {
		return "", document.err
	}
	return document.output.String(), nil
}
