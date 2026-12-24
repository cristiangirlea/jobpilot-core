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
	"slices"
	"strings"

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

// option is one choice: the value it is sent with, its text, what a browser
// shows and posts for it, and whether a browser would offer it. One it would
// not is never chosen, but an answer that names it as well as another is still
// ambiguous.
type option struct {
	value, label, shown, posts string
	offered                    bool
}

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
		existing.options = append(existing.options, option{value: value, label: value, shown: value, posts: value, offered: true})
	case kindSelect:
		existing.multiple = hasAttr(n, "multiple")
		existing.options = append(existing.options, selectOptions(n)...)
	}
}

func selectOptions(n *html.Node) []option {
	var out []option
	var walk func(n *html.Node, offered bool)
	walk = func(n *html.Node, offered bool) {
		if n.DataAtom == atom.Option {
			if !hasAttr(n, "disabled") {
				out = append(out, readOption(n, offered))
			}
			return
		}
		offered = offered && !(n.DataAtom == atom.Optgroup && hasAttr(n, "disabled"))
		for child := range n.ChildNodes() {
			walk(child, offered)
		}
	}
	walk(n, true)
	return out
}

func readOption(n *html.Node, offered bool) option {
	label, visible := strings.Join(strings.Fields(text(n)), " "), visibleText(n)
	// With no value a browser posts the text, spaces of other kinds kept.
	value, posts := label, strings.Join(strings.FieldsFunc(visible, asciiSpace), " ")
	if hasAttr(n, "value") {
		value = attr(n, "value")
		posts = value
	}
	shown := attr(n, "label")
	if shown == "" {
		shown = visible
	}
	return option{value: value, label: label, shown: shown, posts: posts, offered: offered}
}

func asciiSpace(r rune) bool { return strings.ContainsRune(" \t\n\f\r", r) }

// choose finds the option an answer names, by its label or its value. An
// answer that names options with different values (one by its label, another
// by its value, or two by the same label) is ambiguous and chooses nothing.
func (i *input) choose(answer string) (string, bool) {
	answer = strings.TrimSpace(answer)
	chosen, found, offered := "", false, false
	for _, candidate := range i.options {
		if !strings.EqualFold(candidate.label, answer) && !strings.EqualFold(candidate.value, answer) {
			continue
		}
		if found && chosen != candidate.value {
			return "", false
		}
		chosen, found = candidate.value, true
		offered = offered || candidate.offered
	}
	return chosen, offered
}

// chooseNamed is choose for a name: only an option with that very text, shown
// as nothing else, is one, whatever it posts, and no other may post the same.
func (i *input) chooseNamed(name string) ([]string, bool) {
	value, ok := i.choose(name)
	for _, candidate := range i.options {
		another := strings.TrimSpace(candidate.shown) != "" && !resolver.SameAnswer(candidate.shown, name)
		if candidate.value == value && (another || !resolver.SameAnswer(candidate.label, name)) {
			return nil, false
		}
	}
	return []string{value}, ok
}

// sharesValue reports whether options with another text, or shown as another,
// all post value. An employer's values are told apart to the letter.
func (i *input) sharesValue(value string) bool {
	var first option
	found := false
	for _, candidate := range i.options {
		if candidate.posts != value {
			continue
		}
		if found && !(resolver.SameOption(first.label, candidate.label) && resolver.SameOption(first.shown, candidate.shown)) {
			return true
		}
		first, found = candidate, true
	}
	return false
}

// shows finds the option whose text is a selection of a multi-select answer.
// It finds none when a browser would show or post another text for it, or when
// another option goes by that text too, as its text, what is shown for it or
// its value, or posts the same value.
func (i *input) shows(selection string) (string, bool) {
	if strings.TrimSpace(selection) == "" {
		return "", false
	}
	chosen, found := "", false
	for _, candidate := range i.options {
		if candidate.offered && resolver.SameOption(candidate.label, selection) && resolver.SameOption(candidate.shown, selection) {
			chosen, found = candidate.value, true
		}
	}
	for _, candidate := range i.options {
		for _, name := range []string{candidate.label, candidate.shown, candidate.value} {
			if resolver.SameOption(name, selection) && (candidate.value != chosen || candidate.posts != chosen) {
				return "", false
			}
		}
	}
	return chosen, found && !i.sharesValue(chosen)
}

// chooseEach finds the option each selection of a multi-select answer names,
// by the text the user was shown. One the form does not show hands the answer
// back, a value named twice is sent once, and more than one needs a control
// that sends several.
func (i *input) chooseEach(selections []string) ([]string, bool) {
	var values []string
	for _, selection := range selections {
		value, ok := i.shows(selection)
		if !ok {
			return nil, false
		}
		values = append(values, value)
	}
	values = unique(values)
	if len(values) == 0 || len(values) > 1 && !i.multiple && i.kind != kindCheckbox {
		return nil, false
	}
	return values, true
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

func text(n *html.Node) string { return textWithout(n) }

// visibleText is the text a browser takes from an option: a script or a
// template in it is no part of that.
func visibleText(n *html.Node) string { return textWithout(n, atom.Script, atom.Template) }

func textWithout(n *html.Node, skipped ...atom.Atom) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && slices.Contains(skipped, n.DataAtom) {
			return
		}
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
