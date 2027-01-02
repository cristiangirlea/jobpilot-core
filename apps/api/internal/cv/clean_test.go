package cv

import (
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// Clean reads each text once; what it gives is what one expression per rule
// gave, for every short text made of the signs its rules name.
func TestCleanKeepsToItsRules(t *testing.T) {
	var (
		multiSpace = regexp.MustCompile(`[ \t\x{00a0}]+`)
		blankLines = regexp.MustCompile(`\n{3,}`)
		signs      = strings.NewReplacer("\r\n", "\n", "\r", "\n", "ﬁ", "fi", "’", "'", "–", "-", "•", "- ")
	)
	byRule := func(text string) string {
		text = strings.Map(func(r rune) rune {
			switch {
			case r == '\n' || r == '\t':
				return r
			case unicode.Is(unicode.Co, r):
				return ' '
			case unicode.Is(unicode.Cf, r):
				return -1
			case unicode.IsControl(r):
				return ' '
			}
			return r
		}, signs.Replace(text))
		lines := strings.Split(multiSpace.ReplaceAllString(text, " "), "\n")
		for i, line := range lines {
			lines[i] = strings.TrimSpace(line)
		}
		return strings.TrimSpace(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
	}
	signsOf := []string{"a", " ", "\t", "\n", "\r", "\u00a0", "\u2003", "\u200b", "\ue000", "\x00", "\u0085", "ﬁ", "’", "•", "\xff"}
	var try func(text string, left int)
	try = func(text string, left int) {
		if got, want := Clean(text), byRule(text); got != want {
			t.Fatalf("Clean(%q) = %q, want %q", text, got, want)
		}
		if left > 0 {
			for _, sign := range signsOf {
				try(text+sign, left-1)
			}
		}
	}
	try("", 4)
	for _, text := range []string{"a\n\n\n\nb", "a \n \n \n \n b", "a \u200b b", "\u200b \ue000\u200b\t\x00 a", "a\r\n\r\n\r\n\r\nb"} {
		try(text, 1)
	}
}
