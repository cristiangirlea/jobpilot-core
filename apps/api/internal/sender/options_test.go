package sender

import "testing"

// A browser sends no option of a disabled group.
func TestOptionsOfADisabledGroupAreNotOffered(t *testing.T) {
	const markup = `<select name="q"><optgroup label="Open"><option value="1">English</option><option value="2" disabled>German</option></optgroup>` +
		`<optgroup label="Closed" disabled><option value="3">Romanian</option></optgroup><option value="4">French</option></select>`
	in := control(t, markup)
	for answer, want := range map[string]string{"English": "1", "French": "4", "German": "", "Romanian": "", "3": ""} {
		if got, ok := in.choose(answer); ok != (want != "") || ok && got != want {
			t.Errorf("%q: got %q (%v), want %q", answer, got, ok, want)
		}
	}
}

// A multi-select answer goes by an option's text. One that a browser shows as
// something else, by its label attribute, is never chosen, and neither is one
// of several that post the same value.
func TestSelectionsAreChosenByTheTextShown(t *testing.T) {
	const (
		open     = `<select name="q" multiple>`
		renamed  = open + `<option value="7" label="German">English</option><option label="Dutch">Danish</option></select>`
		first    = open + `<option value="7" label="Romanian"></option><option value="7">English</option></select>`
		last     = open + `<option value="7">English</option><option value="7" label="Romanian"></option></select>`
		nameless = open + `<option value="7"></option><option value="7">English</option></select>`
		coded    = `<label><input type="checkbox" name="q" value="501">English</label>`
	)
	for _, c := range []struct {
		name, markup string
		selections   []string
		want         string // "": handed back
	}{
		{"the label shown", renamed, []string{"German"}, ""},
		{"the text it replaces", renamed, []string{"English"}, ""},
		{"a label shown for an option with no value", renamed, []string{"Dutch"}, ""},
		{"the text such a label replaces", renamed, []string{"Danish"}, ""},
		{"a label that says the same", open + `<option value="7" label=" ENGLISH ">English</option></select>`, []string{"English"}, "7"},
		{"a text another option is shown as", open + `<option value="7">New York</option><option value="8" label="New  York">NYC</option></select>`, []string{"New  York"}, ""},
		{"a text another option is shown as, after it", open + `<option value="8" label="New York">NYC</option><option value="7">New York</option></select>`, []string{"New York"}, ""},
		{"a text another option has and is not shown as", open + `<option value="7">English</option><option value="8" label="German">English</option></select>`, []string{"English"}, ""},
		{"a text shown for another that posts other spaces", open + `<option value="en US">English</option><option label="English">en&nbsp;US</option></select>`, []string{"English"}, ""},
		{"a text shown for another that posts other spaces, after it", open + `<option label="English">en&nbsp;US</option><option value="en US">English</option></select>`, []string{"English"}, ""},
		{"a value posted for another text shown the same", open + `<option value="7">English</option><option value="7" label="English">German</option></select>`, []string{"English"}, ""},
		{"a value posted for another text shown the same, after it", open + `<option value="7" label="English">German</option><option value="7">English</option></select>`, []string{"English"}, ""},
		{"a value posted for the same text shown as another", open + `<option value="7">English</option><option value="7" label="German">English</option></select>`, []string{"English"}, ""},
		{"a text with other spaces beside the value it posts", open + `<option>New&nbsp;York</option><option value="New&nbsp;York">New York</option></select>`, []string{"New York"}, ""},
		{"a text with other spaces beside the value it posts, after it", open + `<option value="New&nbsp;York">New York</option><option>New&nbsp;York</option></select>`, []string{"New York"}, ""},
		{"a text two options have", open + `<option value="7">English</option><option value="8">English</option></select>`, []string{"English"}, ""},
		{"a text an option of a disabled group has too", open + `<option value="7">English</option><optgroup disabled><option value="8">English</option></optgroup></select>`, []string{"English"}, ""},
		{"a text an option of a disabled group has too, after it", open + `<optgroup disabled><option value="8">English</option></optgroup><option value="7">English</option></select>`, []string{"English"}, ""},
		{"values apart in case only", open + `<option value="A">English</option><option value="a">Romanian</option></select>`, []string{"English"}, "A"},
		{"the other of them", open + `<option value="A">English</option><option value="a">Romanian</option></select>`, []string{"Romanian"}, "a"},
		{"values apart in their spaces only", open + `<option value="a  b">English</option><option value="a b">Romanian</option></select>`, []string{"English"}, "a  b"},
		{"one of two letters that look alike", open + `<option value="7">µ</option><option value="8">μ</option></select>`, []string{"μ"}, "8"},
		{"an empty label", open + `<option value="7" label="">English</option></select>`, []string{"English"}, "7"},
		{"a label of a space", open + `<option value="7" label=" ">English</option></select>`, []string{"English"}, ""},
		{"a label of a non-breaking space", open + `<option value="7" label="&nbsp;">English</option></select>`, []string{"English"}, ""},
		{"a text with words no browser shows", open + `<option value="7">Remote, <script type="text/plain">no </script>travel</option></select>`, []string{"Remote, no travel"}, ""},
		{"such a text by what is shown", open + `<option value="7">Remote, <script type="text/plain">no </script>travel</option></select>`, []string{"Remote, travel"}, ""},
		{"a text with words no browser shows or posts", open + `<option>Remote, <script type="text/plain">no </script>travel</option></select>`, []string{"Remote, no travel"}, ""},
		{"a value another option posts without such words", open + `<option value="Remote, travel">Hybrid</option><option>Remote, <script type="text/plain">no </script>travel</option></select>`, []string{"Hybrid"}, ""},
		{"a text with words of a template", open + `<option value="7">Remote, <template>no </template>travel</option></select>`, []string{"Remote, no travel"}, ""},
		{"two options alike in every way", open + `<option value="7">English</option><option value="7">English</option></select>`, []string{"English"}, "7"},
		{"a checkbox by its value", `<input type="checkbox" name="q" value="English">`, []string{"English"}, "English"},
		{"a checkbox by a label that is not its value", coded, []string{"English"}, ""},
		{"one of a shared value, first", first, []string{"Romanian"}, ""},
		{"one of a shared value, second", first, []string{"English"}, ""},
		{"one of a shared value, other order", last, []string{"English"}, ""},
		{"the other of a shared value, other order", last, []string{"Romanian"}, ""},
		{"both of a shared value, first order", first, []string{"English", "Romanian"}, ""},
		{"a text a browser posts with its own spaces", open + `<option>A&nbsp;B</option></select>`, []string{"A B"}, ""},
		{"a text posted with other spaces, alone", open + `<option label="English">A&nbsp;B</option></select>`, []string{"English"}, ""},
		{"letters that only look alike", open + `<option value="7">μ</option></select>`, []string{"µ", "μ"}, ""},
		{"a final letter is another letter", open + `<option value="7">σ</option></select>`, []string{"ς"}, ""},
		{"a letter whose lower case is another", open + `<option value="7">i</option></select>`, []string{"İ"}, ""},
		{"a text posted with other spaces", open + `<option label="English">A&nbsp;B</option><option value="A&nbsp;B">German</option></select>`, []string{"English"}, ""},
		{"a value that differs in its spaces only", open + `<option label="English">A&nbsp;B</option><option value="A&nbsp;B">German</option></select>`, []string{"German"}, ""},
		{"a text with other spaces and a value", open + `<option value="7">South&nbsp;East</option></select>`, []string{"South East"}, "7"},
		{"a text over two lines", open + "<option>South\n East</option></select>", []string{"South East"}, "South East"},
		{"both of a shared value", last, []string{"English", "Romanian"}, ""},
		{"a value a nameless option posts too", nameless, []string{"English"}, ""},
		{"a selection of nothing", open + `<option value="7"></option></select>`, []string{""}, ""},
	} {
		got, ok := control(t, c.markup).chooseEach(c.selections)
		if ok != (c.want != "") || ok && (len(got) != 1 || got[0] != c.want) {
			t.Errorf("%s: got %q (%v), want %q", c.name, got, ok, c.want)
		}
	}
}

// A single choice is matched by an option's own text or value alone.
func TestASingleChoiceIgnoresTheLabelAttribute(t *testing.T) {
	in := control(t, `<select name="q"><option value="7" label="Romanian"></option><option value="8" label="English">Welsh</option></select>`)
	for answer, want := range map[string]string{"Romanian": "", "English": "", "Welsh": "8", "7": "7"} {
		if got, ok := in.choose(answer); ok != (want != "") || ok && got != want {
			t.Errorf("%q: got %q (%v), want %q", answer, got, ok, want)
		}
	}
}

// A choice the page does not offer is never made, and still makes an answer
// that names it as well as another ambiguous, as it was before it was left out.
func TestAnOptionNotOfferedStillConflicts(t *testing.T) {
	const yes = `<option value="No">Yes</option></select>`
	for _, c := range []struct{ name, markup, answer, want string }{
		{"a disabled group", `<select name="q"><optgroup disabled><option value="901">No</option></optgroup>` + yes, "No", ""},
		{"the option left", `<select name="q"><optgroup disabled><option value="901">No</option></optgroup>` + yes, "Yes", "No"},
		{"one that is offered", `<select name="q"><optgroup disabled><option value="901">Yes</option></optgroup><option value="902">No</option></select>`, "No", "902"},
		{"one that is offered, and again in a disabled group", `<select name="q"><option value="901">Yes</option><optgroup disabled><option value="901">Yes</option></optgroup></select>`, "Yes", "901"},
		{"one that is not, by its value", `<select name="q"><optgroup disabled><option value="901">Yes</option></optgroup><option value="902">No</option></select>`, "901", ""},
	} {
		if got, ok := control(t, c.markup).choose(c.answer); ok != (c.want != "") || ok && got != c.want {
			t.Errorf("%s: got %q (%v), want %q", c.name, got, ok, c.want)
		}
	}
	each := control(t, `<select name="q" multiple><optgroup disabled><option value="901">No</option></optgroup>`+yes)
	if got, ok := each.chooseEach([]string{"No"}); ok {
		t.Errorf("a list: got %q", got)
	}
	alone := control(t, `<select name="q" multiple><optgroup disabled><option value="901">No</option></optgroup><option value="902">Yes</option></select>`)
	if got, ok := alone.chooseEach([]string{"No"}); ok {
		t.Errorf("a list, nothing else by that name: got %q", got)
	}
}
