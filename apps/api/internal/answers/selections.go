package answers

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// multiSelect is the kind of a question that takes several of its options.
const multiSelect = "multiselect"

// optionIndex finds options by their text, whatever its case and spacing. Two
// options with the same text are told apart by nothing, so neither is chosen.
type optionIndex struct {
	byText  map[string]string
	twins   map[string]bool
	longest int // in runes, of the folded texts
}

// foldText is a text without its case and spacing. A letter whose lower case
// is another letter, as "İ" to "i", stays as it is.
func foldText(text string) string {
	return strings.Map(func(r rune) rune {
		if lower := unicode.ToLower(r); strings.EqualFold(string(r), string(lower)) {
			return lower
		}
		return r
	}, strings.Join(strings.Fields(text), " "))
}

// SameOption reports whether two texts name the same option of a multi-select:
// the resolver and the sender must agree on it.
func SameOption(a, b string) bool { return foldText(a) == foldText(b) }

func indexOptions(options []string) optionIndex {
	index := optionIndex{byText: map[string]string{}, twins: map[string]bool{}}
	for _, option := range options {
		text := foldText(option)
		if text == "" {
			continue
		}
		if _, taken := index.byText[text]; taken {
			index.twins[text] = true
		}
		index.byText[text] = option
		index.longest = max(index.longest, utf8.RuneCountInString(text))
	}
	return index
}

// selectEach finds the option each part names, and false when one names none:
// a selection the form lacks goes to the user, never left out. An option
// named twice is selected once.
func selectEach(parts, options []string) ([]string, bool) {
	index := indexOptions(options)
	var selected []string
	seen := map[string]bool{}
	for _, part := range parts {
		text := foldText(part)
		option, ok := index.byText[text]
		if !ok || index.twins[text] {
			return nil, false
		}
		if !seen[text] {
			seen[text] = true
			selected = append(selected, option)
		}
	}
	return selected, len(selected) > 0
}

// separator is what the selections of an answer's text are joined with, and
// the only thing that parts them: a bare comma belongs to a label.
const separator = ", "

// readingBudget bounds the search for readings of one answer. Every part
// tried costs one step; an answer that needs more goes to the user.
const readingBudget = 10000

// selectionsIn reads one text as the options it selects. An option may hold
// the separator too, so the text is read as whole options in every way it can
// be, and only a single reading is used. A reading that names twin options
// counts, so it is never passed over for another. Blank parts are ignored.
// What it finds is kept as a list, so no later step reads the text.
func selectionsIn(text string, options []string) ([]string, bool) {
	index := indexOptions(options)
	var reading []string // the one found, as folded texts
	readings, steps := 0, 0
	dead := map[int]bool{} // offsets from which no reading reaches the end
	var path []string      // the parts read so far, shared by every branch
	// read tries every option, or blank part, from start to a separator or
	// the end. It reports whether a reading reached the end, and stops at a
	// second reading or when the budget is spent.
	var read func(start int) bool
	read = func(start int) bool {
		if dead[start] {
			return false
		}
		found, depth := false, len(path)
		for end := start; end <= len(text); end++ {
			if end < len(text) && !strings.HasPrefix(text[end:], separator) {
				continue
			}
			part := foldText(text[start:end])
			if utf8.RuneCountInString(part) > index.longest {
				break
			}
			if steps++; steps > readingBudget {
				return true
			}
			if part != "" {
				if _, ok := index.byText[part]; !ok {
					continue
				}
				path = append(path, part)
			}
			if end == len(text) {
				found = true
				if selected := eachOnce(path); readings == 0 || !slices.Equal(selected, reading) {
					reading, readings = selected, readings+1
				}
			} else if read(end + len(separator)) {
				found = true
			}
			path = path[:depth]
			if readings > 1 || steps > readingBudget {
				return true
			}
		}
		if !found {
			dead[start] = true
		}
		return found
	}
	read(0)
	if steps > readingBudget || readings != 1 {
		return nil, false
	}
	return selectEach(reading, options)
}

func eachOnce(parts []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, part := range parts {
		if !seen[part] {
			seen[part] = true
			out = append(out, part)
		}
	}
	return out
}

// SameSelections reports whether two answers select the same options, in any
// order.
func SameSelections(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	left := map[string]int{}
	for _, option := range a {
		left[option]++
	}
	for _, option := range b {
		if left[option]--; left[option] < 0 {
			return false
		}
	}
	return true
}
