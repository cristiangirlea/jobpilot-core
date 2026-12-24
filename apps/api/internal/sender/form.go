// Package sender sends approved outbox entries through the employer's own
// application form, the page any applicant fills in.
//
// It reads the form page, refuses anything it may not or cannot fill, and only
// then posts. A CAPTCHA is never solved and the request never pretends to be a
// browser: a form that guards itself, that is not a plain web form, or that asks
// for something the entry does not carry goes back to the user, unsent, to
// finish on the employer's site.
package sender

import (
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	resolver "jobpilot/core/api/internal/answers"
)

// Input kinds a form can hold, as the sender tells them apart.
const (
	kindText     = "text"
	kindTextarea = "textarea"
	kindFile     = "file"
	kindSelect   = "select"
	kindHidden   = "hidden"
	kindCheckbox = "checkbox"
	kindRadio    = "radio"
)

// input is one named control on a form. Radio buttons sharing a name are one
// input with an option each.
type input struct {
	kind     string
	required bool
	multiple bool
	value    string // a hidden input's value
	options  []option
}

// option is one choice: the value it posts, its text, and that text again as
// shown, blank when a browser would show another.
type option struct{ value, label, shown string }

// webForm is a <form> as the page publishes it.
type webForm struct {
	action string
	post   bool
	inputs map[string]*input
	order  []string
}

// parseForms reads every form on a page. Controls outside a form, buttons, and
// disabled controls are left out: a browser would not send them either.
func parseForms(body io.Reader) ([]webForm, error) {
	root, err := html.Parse(body)
	if err != nil {
		return nil, err
	}
	var forms []webForm
	// form is the index of the form a node sits in, or -1. An index rather
	// than a pointer, since appending may move the slice.
	var walk func(n *html.Node, form int)
	walk = func(n *html.Node, form int) {
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.Form:
				forms = append(forms, webForm{
					action: attr(n, "action"),
					post:   strings.EqualFold(attr(n, "method"), "post"),
					inputs: map[string]*input{},
				})
				form = len(forms) - 1
			case atom.Input, atom.Textarea, atom.Select:
				if form >= 0 {
					forms[form].add(n)
				}
				if n.DataAtom == atom.Select {
					return // its options were read by add
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child, form)
		}
	}
	walk(root, -1)
	return forms, nil
}

func (f *webForm) add(n *html.Node) {
	name := attr(n, "name")
	if name == "" || hasAttr(n, "disabled") {
		return
	}
	kind := kindText
	switch n.DataAtom {
	case atom.Textarea:
		kind = kindTextarea
	case atom.Select:
		kind = kindSelect
	default:
		switch strings.ToLower(attr(n, "type")) {
		case "submit", "button", "reset", "image":
			return
		case "file":
			kind = kindFile
		case "hidden":
			kind = kindHidden
		case "checkbox":
			kind = kindCheckbox
		case "radio":
			kind = kindRadio
		}
	}
	existing, seen := f.inputs[name]
	if !seen {
		existing = &input{kind: kind}
		f.inputs[name] = existing
		f.order = append(f.order, name)
	}
	existing.required = existing.required || hasAttr(n, "required")
	switch kind {
	case kindHidden:
		existing.value = attr(n, "value")
	case kindRadio, kindCheckbox:
		value := attr(n, "value")
		if !hasAttr(n, "value") {
			value = "on"
		}
		existing.options = append(existing.options, option{value: value, label: value, shown: value})
	case kindSelect:
		existing.multiple = hasAttr(n, "multiple")
		existing.options = append(existing.options, selectOptions(n)...)
	}
}

func selectOptions(n *html.Node) []option {
	var out []option
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.DataAtom == atom.Option {
			label := strings.Join(strings.Fields(text(n)), " ")
			value := label
			if hasAttr(n, "value") {
				value = attr(n, "value")
			}
			if !hasAttr(n, "disabled") {
				shown := label
				if instead := attr(n, "label"); strings.TrimSpace(instead) != "" && !resolver.SameAnswer(instead, label) {
					shown = ""
				}
				out = append(out, option{value: value, label: label, shown: shown})
			}
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(n)
	return out
}

// choose finds the option an answer names, by its label or its value. An
// answer that names options with different values (one by its label, another
// by its value, or two by the same label) is ambiguous and chooses nothing.
func (i *input) choose(answer string) (string, bool) {
	answer = strings.TrimSpace(answer)
	chosen, found := "", false
	for _, candidate := range i.options {
		if !strings.EqualFold(candidate.label, answer) && !strings.EqualFold(candidate.value, answer) {
			continue
		}
		if found && chosen != candidate.value {
			return "", false
		}
		chosen, found = candidate.value, true
	}
	return chosen, found
}

// chooseNamed is choose for a name: only an option shown as that very name is
// one, whatever it posts, and no other may post the same.
func (i *input) chooseNamed(name string) ([]string, bool) {
	value, ok := i.choose(name)
	for _, candidate := range i.options {
		if candidate.value == value && !resolver.SameAnswer(candidate.shown, name) {
			return nil, false
		}
	}
	return []string{value}, ok
}

// selectionSeparator is what the answer resolver joins a multi-select
// answer's selections with (answers.fitToQuestion). A bare comma is never a
// separator: it is part of a label.
const selectionSeparator = ", "

// readingBudget bounds the search for readings of a multi-select answer. Every
// candidate selection tried costs one step; an answer that needs more is
// handed back, since the request has no deadline that would stop it.
const readingBudget = 10000

// chooseAll finds the options an answer selects. The answer resolver stores a
// multi-select answer as one string with its selections joined by ", ", and an
// option's label may hold ", " too, so a multi-select answer is read as whole
// options separated by ", ", in every way it can be. Exactly one reading is
// used; none, more than one that would send different values, or a search
// longer than readingBudget hands the entry back. Blank parts (", English",
// "English, , Romanian", "English, ") are ignored, a selection named twice is
// sent once, and more than one selection fits only a control that sends
// several values.
func (i *input) chooseAll(answer string, multi bool) ([]string, bool) {
	if !multi {
		value, ok := i.choose(answer)
		return []string{value}, ok
	}
	// No option matches a part longer than its longest label or value, so
	// a part stops growing there.
	longest := 0
	for _, candidate := range i.options {
		longest = max(longest, utf8.RuneCountInString(candidate.label), utf8.RuneCountInString(candidate.value))
	}
	var readings [][]string
	seen := map[string]bool{}
	dead := map[int]bool{} // offsets from which no reading reaches the end
	steps := 0
	// read tries every option, or blank part, that starts at start and ends
	// at a separator or the end of the answer. It reports whether any reading
	// reached the end, and stops once two different readings are known or
	// the budget is spent.
	var read func(start int, values []string) bool
	read = func(start int, values []string) bool {
		if dead[start] {
			return false
		}
		found := false
		for end := start; end <= len(answer); end++ {
			if end < len(answer) && !strings.HasPrefix(answer[end:], selectionSeparator) {
				continue
			}
			part := strings.TrimSpace(answer[start:end])
			if utf8.RuneCountInString(part) > longest {
				break
			}
			if steps++; steps > readingBudget {
				return true
			}
			next := values
			if part != "" {
				value, ok := i.choose(part)
				if !ok {
					continue
				}
				next = append(values[:len(values):len(values)], value)
			}
			if end == len(answer) {
				found = true
				distinct := unique(next)
				if key := strings.Join(distinct, "\x00"); !seen[key] {
					seen[key] = true
					readings = append(readings, distinct)
				}
			} else if read(end+len(selectionSeparator), next) {
				found = true
			}
			if len(readings) > 1 || steps > readingBudget {
				return true
			}
		}
		if !found {
			dead[start] = true
		}
		return found
	}
	read(0, nil)
	if steps > readingBudget || len(readings) != 1 || len(readings[0]) == 0 {
		return nil, false
	}
	if len(readings[0]) > 1 && !i.multiple && i.kind != kindCheckbox {
		return nil, false
	}
	return readings[0], true
}

// unique keeps the first of each value, in order: a browser sends a selection
// once however often the answer names it.
func unique(values []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

func text(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(n)
	return b.String()
}
