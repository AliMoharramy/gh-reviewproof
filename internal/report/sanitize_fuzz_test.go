package report

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func FuzzHumanSanitizersBounded(f *testing.F) {
	f.Add([]byte("ordinary café/文件.go"), uint16(192))
	f.Add([]byte("\x1b]8;;https://evil.example\a\u202e"), uint16(48))
	f.Add([]byte{0x00, 0x7f, 0x85, 0xff, '`', '[', ']', '<', '>'}, uint16(24))
	f.Add([]byte(`\u{1B}\xFF`), uint16(48))
	f.Add([]byte(strings.Repeat("界", 96)), uint16(47))
	f.Add([]byte("````` <script> [click](https://evil.example)"), uint16(96))
	f.Add([]byte(strings.Repeat("long-metadata-", 96)), uint16(96))
	f.Fuzz(func(t *testing.T, input []byte, rawLimit uint16) {
		if len(input) > 64<<10 {
			t.Skip()
		}
		limit := int(rawLimit%512) + 1
		terminal := SanitizeTerminalText(string(input), limit)
		markdown := EscapeMarkdownText(string(input), limit)
		boundedLimit := max(limit, len(humanAbbreviationMarker))
		for name, output := range map[string]string{"terminal": terminal, "markdown": markdown} {
			if len(output) > boundedLimit || !utf8.ValidString(output) {
				t.Fatalf("%s output is not valid bounded UTF-8: bytes=%d limit=%d", name, len(output), boundedLimit)
			}
			for _, r := range output {
				if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || isInvisibleRune(r) || r == '\u2028' || r == '\u2029' {
					t.Fatalf("%s output contains unsafe rune U+%04X", name, r)
				}
			}
		}
		if terminal != SanitizeTerminalText(string(input), limit) ||
			markdown != EscapeMarkdownText(string(input), limit) {
			t.Fatal("sanitizer output is nondeterministic")
		}
	})
}
