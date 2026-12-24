package sender

import (
	"fmt"
	"strings"
	"testing"
	"time"

	resolver "jobpilot/core/api/internal/answers"
)

const separator = ", "

// control parses a one-control form and returns its "q" input.
func control(t *testing.T, markup string) *input {
	t.Helper()
	forms, err := parseForms(strings.NewReader(`<form method="post">` + markup + `</form>`))
	if err != nil || len(forms) != 1 || forms[0].inputs["q"] == nil {
		t.Fatalf("parse %q: %v", markup, err)
	}
	return forms[0].inputs["q"]
}

// chooseText sends a text as an application does: the resolver reads which
// options it selects, and the sender chooses each.
func chooseText(in *input, answer string, multi bool) ([]string, bool) {
	if !multi {
		value, ok := in.choose(answer)
		return []string{value}, ok
	}
	labels := make([]string, 0, len(in.options))
	for _, candidate := range in.options {
		labels = append(labels, candidate.label)
	}
	_, selections, ok := resolver.Fit("Languages", answer, labels, "multiselect")
	if !ok {
		return nil, false
	}
	return in.chooseEach(selections)
}

func TestAMultiSelectAnswerIsReadAsWholeOptions(t *testing.T) {
	const (
		languages = `<select name="q" multiple><option value="1">English</option><option value="2">Romanian</option><option value="3">German</option></select>`
		// "English, fluent" holds the separator the resolver joins selections with.
		levels = `<select name="q" multiple><option value="1">English, fluent</option><option value="2">Romanian</option><option value="3">English</option></select>`
		// "English, Romanian" is both one option and two others.
		overlapping = `<select name="q" multiple><option value="1">English</option><option value="2">Romanian</option><option value="3">English, Romanian</option></select>`
		single      = `<select name="q"><option value="1">English</option><option value="2">Romanian</option><option value="3">English, fluent</option></select>`
		plain       = `<select name="q" multiple><option value="1">A</option><option value="2">B</option></select>`
		bare        = `<select name="q" multiple><option value="1">A,A</option><option value="2">B</option><option value="3">A</option></select>`
		// "1" is one option's value and the other option's label.
		crossed       = `<select name="q" multiple><option value="1">English</option><option value="2">1</option></select>`
		crossedSingle = `<select name="q"><option value="No">Yes</option><option value="Yes">No</option></select>`
		twins         = `<select name="q" multiple><option value="1">English</option><option value="2">English</option></select>`
		radios        = `<input type="radio" name="q" value="English"><input type="radio" name="q" value="Romanian">`
		checkboxes    = `<input type="checkbox" name="q" value="English"><input type="checkbox" name="q" value="Romanian">`
	)
	for _, c := range []struct {
		name, markup, answer string
		multi                bool
		want                 []string // nil: handed back
	}{
		{name: "a comma-containing option alone", markup: levels, answer: "English, fluent", multi: true, want: []string{"1"}},
		{name: "a comma-containing option alongside another", markup: levels, answer: "English, fluent, Romanian", multi: true, want: []string{"1", "2"}},
		{name: "a comma-containing option after another", markup: levels, answer: "Romanian, English, fluent", multi: true, want: []string{"2", "1"}},
		{name: "one option or two others is ambiguous", markup: overlapping, answer: "English, Romanian", multi: true},
		{name: "the options without the overlap are plain", markup: overlapping, answer: "Romanian, English", multi: true, want: []string{"2", "1"}},
		{name: "a duplicate is sent once", markup: languages, answer: "English, Romanian, English", multi: true, want: []string{"1", "2"}},
		{name: "a case variant is sent once", markup: languages, answer: "English, english", multi: true, want: []string{"1"}},
		{name: "a checkbox named twice is sent once", markup: checkboxes, answer: "romanian, Romanian", multi: true, want: []string{"Romanian"}},
		{name: "space around each selection", markup: languages, answer: "  English , Romanian  ", multi: true, want: []string{"1", "2"}},
		{name: "a leading empty part is ignored", markup: languages, answer: ", English", multi: true, want: []string{"1"}},
		{name: "an empty part between selections is ignored", markup: languages, answer: "English, , Romanian", multi: true, want: []string{"1", "2"}},
		{name: "a trailing empty part is ignored", markup: languages, answer: "English, ", multi: true, want: []string{"1"}},
		{name: "only empty parts select nothing", markup: languages, answer: " ,  , ", multi: true},
		{name: "a bare comma does not separate selections", markup: languages, answer: "English,Romanian", multi: true},
		{name: "a bare comma ends no selection", markup: languages, answer: "English,", multi: true},
		{name: "a label that is gone is not read as its parts", markup: plain, answer: "A,A", multi: true},
		{name: "a label with a bare comma alongside another", markup: bare, answer: "A,A, B", multi: true, want: []string{"1", "2"}},
		{name: "a label with a bare comma is never ambiguous", markup: bare, answer: "A,A", multi: true, want: []string{"1"}},
		{name: "an option's value is no label the user was shown", markup: languages, answer: "English, 1", multi: true},
		{name: "a selection that is one option's label and another's value", markup: crossed, answer: "1, English", multi: true},
		{name: "a label that is another option's value alone", markup: crossed, answer: "1", multi: true},
		{name: "a label two options share", markup: twins, answer: "English", multi: true},
		{name: "a single select's label that is another option's value", markup: crossedSingle, answer: "No"},
		{name: "an empty answer selects nothing", markup: languages, answer: "", multi: true},
		{name: "a selection the form does not offer", markup: languages, answer: "English, Klingon", multi: true},
		{name: "a comma-containing option split apart is not offered", markup: single, answer: "fluent, English", multi: true},
		{name: "one selection for a single select", markup: single, answer: "English, fluent", multi: true, want: []string{"3"}},
		{name: "several selections for a single select", markup: single, answer: "English, Romanian", multi: true},
		{name: "several selections for a radio group", markup: radios, answer: "English, Romanian", multi: true},
		{name: "one selection named twice for a radio group", markup: radios, answer: "English, english", multi: true, want: []string{"English"}},
		{name: "a non-multiselect answer is one choice", markup: languages, answer: "English", want: []string{"1"}},
		{name: "a non-multiselect answer is never split", markup: checkboxes, answer: "English, Romanian"},
		{name: "a non-multiselect answer may name a comma-containing option", markup: levels, answer: "English, fluent", want: []string{"1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := chooseText(control(t, c.markup), c.answer, c.multi)
			if c.want == nil {
				if ok {
					t.Fatalf("%q should be handed back, got %q", c.answer, got)
				}
				return
			}
			if !ok || strings.Join(got, "|") != strings.Join(c.want, "|") {
				t.Fatalf("%q: got %q (%v), want %q", c.answer, got, ok, c.want)
			}
		})
	}
}

// chooseEach takes a list as it is: no selection is split or joined.
func TestChooseEachTakesTheListAsItIs(t *testing.T) {
	const levels = `<select name="q" multiple><option value="1">English</option><option value="2">Romanian</option><option value="3">English, Romanian</option></select>`
	const single = `<select name="q"><option value="1">English</option><option value="2">Romanian</option></select>`
	for _, c := range []struct {
		name, markup     string
		selections, want []string // want nil: handed back
	}{
		{"one option that holds the separator", levels, []string{"English, Romanian"}, []string{"3"}},
		{"the two options it could be read as", levels, []string{"English", "Romanian"}, []string{"1", "2"}},
		{"an option by its value, which was never shown", levels, []string{"English", "1"}, nil},
		{"spacing apart", levels, []string{" English,  Romanian "}, []string{"3"}},
		{"one the form no longer offers", levels, []string{"English", "Klingon"}, nil},
		{"none", levels, nil, nil},
		{"a blank one", levels, []string{""}, nil},
		{"two for a single select", single, []string{"English", "Romanian"}, nil},
		{"one for a single select", single, []string{"Romanian"}, []string{"2"}},
	} {
		got, ok := control(t, c.markup).chooseEach(c.selections)
		if ok != (c.want != nil) || strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: got %q (%v), want %q", c.name, got, ok, c.want)
		}
	}
}

// An answer with many separators finishes quickly: a start that cannot reach
// the end is tried once, the search stops at the second reading, and an answer
// with very many readings that all send the same values is handed back once
// the search budget is spent.
func TestReadingStaysQuickOnLongAnswers(t *testing.T) {
	in := control(t, `<select name="q" multiple><option value="1">a</option><option value="2">a, a</option><option value="3">b</option></select>`)
	if _, ok := chooseText(in, strings.Repeat("a, ", 200)+"c", true); ok {
		t.Fatal("an answer ending in an option the form does not offer should be handed back")
	}
	if _, ok := chooseText(in, strings.Repeat("a, ", 200)+"b", true); ok {
		t.Fatal("an answer \"a, a\" can be read two ways should be handed back")
	}
	// The start can be read one way and selects all four; every "a, b, c" after
	// it reads two ways that select nothing new, so 2^40 readings agree.
	in = control(t, `<select name="q" multiple><option value="1">a</option><option value="2">c</option><option value="3">a, b</option><option value="4">b, c</option></select>`)
	if got, ok := chooseText(in, "a, c, b, c, a, b, a", true); !ok || len(got) != 4 {
		t.Fatalf("the start alone: got %q (%v), want all four options", got, ok)
	}
	answer := "a, c, b, c, a, b, a, c" + strings.Repeat(", a, b, c", 40)
	began := time.Now()
	_, ok := chooseText(in, answer, true)
	if took := time.Since(began); took > 500*time.Millisecond {
		t.Fatalf("the search took %v", took)
	}
	if ok {
		t.Fatal("an answer whose readings exceed the search budget should be handed back")
	}
}

// Realistic long answers stay well inside the search budget.
func TestReadsManySelections(t *testing.T) {
	var markup, answer strings.Builder
	var want []string
	markup.WriteString(`<select name="q" multiple>`)
	for n := range 200 {
		fmt.Fprintf(&markup, `<option value="%d">Language %d</option>`, n, n)
		if n > 0 {
			answer.WriteString(", ")
		}
		fmt.Fprintf(&answer, "Language %d", n)
		want = append(want, fmt.Sprint(n))
	}
	markup.WriteString(`</select>`)
	got, ok := chooseText(control(t, markup.String()), answer.String(), true)
	if !ok || strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("200 selections: got %d values (%v)", len(got), ok)
	}
}

// A realistic long answer: 50 selections with labels of 60 to 120 characters,
// some holding the separator several times, resolves to exactly its 50 values
// inside the search budget (a search that ran out would hand it back).
func TestReadsManyLongCommaHoldingSelections(t *testing.T) {
	phrases := []string{"distributed systems", "payments platforms", "incident response", "API design", "data pipelines", "team leadership", "cloud migration", "test automation", "observability", "security reviews"}
	var markup, answer strings.Builder
	var want []string
	withSeparator := 0
	markup.WriteString(`<select name="q" multiple>`)
	for n := range 50 {
		join := " and "
		if n%4 == 1 {
			join = separator
			withSeparator++
		}
		label := fmt.Sprintf("Option %02d: experience with", n)
		for k := 0; len(label) < 60+n*7%41; k++ {
			if k > 0 {
				label += join
			} else {
				label += " "
			}
			label += phrases[(n+k)%len(phrases)]
		}
		if len(label) < 60 || len(label) > 120 || (join == separator) != strings.Contains(label, separator) {
			t.Fatalf("label %d is %d characters: %q", n, len(label), label)
		}
		fmt.Fprintf(&markup, `<option value="v%d">%s</option>`, n, label)
		if n > 0 {
			answer.WriteString(separator)
		}
		answer.WriteString(label)
		want = append(want, fmt.Sprintf("v%d", n))
	}
	markup.WriteString(`</select>`)
	if withSeparator < 10 {
		t.Fatalf("only %d labels hold the separator", withSeparator)
	}
	got, ok := chooseText(control(t, markup.String()), answer.String(), true)
	if !ok || strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("50 long selections: got %d values %q (%v), want %q", len(got), got, ok, want)
	}
}
