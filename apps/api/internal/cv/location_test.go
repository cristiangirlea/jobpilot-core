package cv

import (
	"slices"
	"strings"
	"testing"
)

const noLocationWarning = "No location was found."

func warnsNoLocation(p Parsed) bool {
	for _, warning := range p.Warnings {
		if strings.HasPrefix(warning, noLocationWarning) {
			return true
		}
	}
	return false
}

// The line read as the headline is never the location: the first other place
// line above the first section heading is, or none, with a warning.
func TestParseReadsNoLocationFromTheHeadline(t *testing.T) {
	// A place on the 26th line is past the lines searched for one.
	past := "JANE EXAMPLE\nVP Engineering, Payments\n" + strings.Repeat("- Built a payment service\n", 23) + "Lisbon, Portugal\n"
	// The headline on the last line searched, below 23 contact lines.
	last := "JANE EXAMPLE\n" + strings.Repeat("jane@example.test\n", 23) + "VP Engineering, Payments\nLisbon, Portugal\n"
	for name, tc := range map[string]struct{ text, title, location string }{
		"a place below the headline":    {"JANE EXAMPLE\nVP Engineering, Payments\nLisbon, Portugal\n", "VP Engineering, Payments", "Lisbon, Portugal"},
		"a phone below the headline":    {"JANE EXAMPLE\nBackend Engineer, Payments\n+40 700 000 000\n", "Backend Engineer, Payments", ""},
		"two places below":              {"JANE EXAMPLE\nVP Engineering, Payments\nLisbon, Portugal\nPorto, Portugal\n", "VP Engineering, Payments", "Lisbon, Portugal"},
		"a place below a phone":         {"JANE EXAMPLE\nVP Engineering, Payments\n+40 700 000 000\nLisbon, Portugal\nSUMMARY\nBuilds payment platforms.\n", "VP Engineering, Payments", "Lisbon, Portugal"},
		"a headline with a spaced dash": {"JANE EXAMPLE\nFull - Stack Engineer, Payments\nLisbon, Portugal\n", "Full-Stack Engineer, Payments", "Lisbon, Portugal"},
		// Below a heading a line with a comma is an employer and its city, or a wrapped list.
		"a place-shaped line only below a heading": {"JANE EXAMPLE\nVP Engineering, Payments\njane@example.test\nEXPERIENCE\nAcme Ltd, Berlin\nVP Engineering 2019 - 2023\n", "VP Engineering, Payments", ""},
		"a place past the lines searched":          {past, "VP Engineering, Payments", ""},
		"the headline on the last line searched":   {last, "VP Engineering, Payments", ""},
		// The same words lower down name the role again, not a place.
		"the headline repeated above a place": {"JANE EXAMPLE\nVP Engineering, Payments\nVP Engineering, Payments\nLisbon, Portugal\n", "VP Engineering, Payments", "Lisbon, Portugal"},
		"the headline repeated, no place":     {"JANE EXAMPLE\nVP Engineering, Payments\njane@example.test\nVP Engineering, Payments\n", "VP Engineering, Payments", ""},
		// The place on a contact line is read as before, also where the headline names it.
		"a place on a contact line":              {"JANE EXAMPLE\nVP Engineering, Payments\njane@example.test | Lisbon, Portugal\n", "VP Engineering, Payments", "Lisbon, Portugal"},
		"a contact line's place in the headline": {"JANE EXAMPLE\nSales Lead, Portugal\nPortugal | +351 911 111 111\n", "Sales Lead, Portugal", "Portugal"},
		// The contact line's place stands over a fuller place line: that line can be an employer and its city.
		"a contact line's place over a fuller line below it":               {"JANE EXAMPLE\nVP Engineering, Payments\nLisbon | +351 911 111 111\nLisbon, Portugal\n", "VP Engineering, Payments", "Lisbon"},
		"a contact line's place over a fuller line, a long headline":       {"JANE EXAMPLE\nSenior Vice President Engineering, Payments Platform\nLisbon | +351 911 111 111\nLisbon, Portugal\n", "Senior Vice President Engineering, Payments Platform", "Lisbon"},
		"a contact line's place over a fuller line, a contact heading":     {"JANE EXAMPLE\nVP Engineering, Payments\nCONTACT\nLisbon | +351 911 111 111\nLisbon, Portugal\n", "VP Engineering, Payments", "Lisbon"},
		"a contact line's place over a fuller line, a line above the name": {"Curriculum Vitae\nJANE EXAMPLE\nVP Engineering, Payments\nLisbon | +351 911 111 111\nLisbon, Portugal\n", "VP Engineering, Payments", "Lisbon"},
		"a contact line's place over a fuller line, in capitals above":     {"JANE EXAMPLE\nVP Engineering, Payments\nLISBON | +351 911 111 111\nLisbon, Portugal\n", "VP Engineering, Payments", "LISBON"},
		"a contact line's place over a fuller line, a spaced comma":        {"JANE EXAMPLE\nVP Engineering, Payments\nLisbon | +351 911 111 111\nLisbon , Portugal\n", "VP Engineering, Payments", "Lisbon"},
		// An employer's line can name the contact line's city, before or after the employer.
		"an employer in the contact line's city, below a role":      {"JANE EXAMPLE\nVP Engineering, Payments\nBerlin | jane@example.test\nBackend Engineer 2019-2023\nAcme Ltd, Berlin\nPayments | Acme Ltd\n", "VP Engineering, Payments", "Berlin"},
		"an employer below a role with a divider":                   {"JANE EXAMPLE\nVP Engineering, Payments\nBerlin | jane@example.test\nBackend Engineer | 2019-2023\nAcme Ltd, Berlin\n", "VP Engineering, Payments", "Berlin"},
		"an employer right below the contact line":                  {"JANE EXAMPLE\nVP Engineering, Payments\nBerlin | jane@example.test\nAcme Ltd, Berlin\nBackend Engineer 2019-2023\n", "VP Engineering, Payments", "Berlin"},
		"an employer after the contact line's city, below a role":   {"JANE EXAMPLE\nVP Engineering, Payments\nBerlin | jane@example.test\nBackend Engineer 2019-2023\nBerlin, Acme Ltd\n", "VP Engineering, Payments", "Berlin"},
		"an employer after the contact line's city, right below it": {"JANE EXAMPLE\nVP Engineering, Payments\nBerlin | jane@example.test\nBerlin, Acme Ltd\nBackend Engineer 2019-2023\n", "VP Engineering, Payments", "Berlin"},
		"a country on the contact line, a city line below":          {"JANE EXAMPLE\nVP Engineering, Payments\nPortugal | +351 911 111 111\nLisbon, Portugal\n", "VP Engineering, Payments", "Portugal"},
		"a contact line's place over another place line":            {"JANE EXAMPLE\nVP Engineering, Payments\nLisbon | +351 911 111 111\nPorto, Portugal\n", "VP Engineering, Payments", "Lisbon"},
		// The headline as a segment of a contact line is not the place either.
		"the headline on a contact line above a place":                             {"JANE EXAMPLE\nVP Engineering, Payments | jane@example.test\nLisbon, Portugal\n", "VP Engineering, Payments", "Lisbon, Portugal"},
		"the headline on a contact line, no place":                                 {"JANE EXAMPLE\nVP Engineering, Payments | jane@example.test\n", "VP Engineering, Payments", ""},
		"the headline and a place on a contact line":                               {"JANE EXAMPLE\nVP Engineering, Payments | Lisbon | jane@example.test\n", "VP Engineering, Payments", "Lisbon"},
		"a spaced dash headline on a contact line":                                 {"JANE EXAMPLE\nFull - Stack Generalist | Lisbon | jane@example.test\n", "Full-Stack Generalist", "Lisbon"},
		"the headline again on a contact line with a place":                        {"JANE EXAMPLE\nVP Engineering, Payments\nVP Engineering, Payments | Lisbon | jane@example.test\n", "VP Engineering, Payments", "Lisbon"},
		"the headline on a contact line, a place-shaped line only below a heading": {"JANE EXAMPLE\nVP Engineering, Payments | jane@example.test\nEXPERIENCE\nAcme Ltd, Berlin\nVP Engineering 2019 - 2023\n", "VP Engineering, Payments", ""},
		"the headline on a contact line, a place above a heading":                  {"JANE EXAMPLE\nVP Engineering, Payments | jane@example.test\nLisbon, Portugal\nEXPERIENCE\nAcme Ltd, Berlin\nVP Engineering 2019 - 2023\n", "VP Engineering, Payments", "Lisbon, Portugal"},
		// A contact heading does not end the lines searched; the next heading does.
		"a place under a contact heading": {"JANE EXAMPLE\nVP Engineering, Payments\nCONTACT\nLisbon, Portugal\njane@example.test\nEXPERIENCE\nAcme Ltd, Berlin\n", "VP Engineering, Payments", "Lisbon, Portugal"},
	} {
		p := Parse(tc.text)
		if p.CurrentTitle != tc.title || p.Location != tc.location {
			t.Errorf("%s: title %q, location %q; want %q, %q", name, p.CurrentTitle, p.Location, tc.title, tc.location)
		}
		if warnsNoLocation(p) != (tc.location == "") {
			t.Errorf("%s: location %q, warnings %q", name, p.Location, p.Warnings)
		}
	}
}

// Where the first place line is not the headline, the location is read as it always was.
func TestParseKeepsALocationThatIsNotTheHeadline(t *testing.T) {
	for name, tc := range map[string]struct{ text, title, location string }{
		"a place above the headline":            {"JANE EXAMPLE\nLisbon, Portugal\nBackend Engineer, Payments\n", "Backend Engineer, Payments", "Lisbon, Portugal"},
		"a place under Contact, above the name": {"CONTACT\nLisbon, Portugal\njane@example.test\nJANE EXAMPLE\nBackend Engineer, Payments\n", "Backend Engineer, Payments", "Lisbon, Portugal"},
		"a headline without a comma":            {"JANE EXAMPLE\nBackend Engineer\nLisbon, Portugal\n", "Backend Engineer", "Lisbon, Portugal"},
		"a headline without a comma, no place":  {"JANE EXAMPLE\nBackend Engineer\n+40 700 000 000\n", "Backend Engineer", ""},
		"no headline":                           {"JANE EXAMPLE\nLisbon, Portugal\n", "", "Lisbon, Portugal"},
		"no headline, a place below a heading":  {"JANE EXAMPLE\n+40 700 000 000\nSUMMARY\nBuilds payment platforms.\nLisbon, Portugal\n", "", "Lisbon, Portugal"},
		"a name alone":                          {"JANE EXAMPLE\n", "", ""},
		// The title here is the contact line's first place; the location was never the headline.
		"a place line naming the contact line's first place": {"JANE EXAMPLE\nNew York | Eastern Time | jane@example.test\nNew York, NY\n", "New York", "New York, NY"},
	} {
		p := Parse(tc.text)
		if p.CurrentTitle != tc.title || p.Location != tc.location {
			t.Errorf("%s: title %q, location %q; want %q, %q", name, p.CurrentTitle, p.Location, tc.title, tc.location)
		}
		if warnsNoLocation(p) != (tc.location == "") {
			t.Errorf("%s: location %q, warnings %q", name, p.Location, p.Warnings)
		}
	}
	if p := Parse(""); p.Location != "" || p.CurrentTitle != "" || len(p.Warnings) != 1 {
		t.Errorf("no text: title %q, location %q, warnings %q", p.CurrentTitle, p.Location, p.Warnings)
	}
}

// A known limit: a line with a comma that is not read as the headline is still taken as the place.
func TestParseKnownLimitACommaLineThatIsNotTheHeadlineIsThePlace(t *testing.T) {
	p := Parse("JANE EXAMPLE\nSenior Accountant, Tax\nLisbon, Portugal\n")
	if p.CurrentTitle != "" || p.Location != "Senior Accountant, Tax" {
		t.Errorf("title %q, location %q", p.CurrentTitle, p.Location)
	}
}

// A headline written twice was skipped as the location line; it is still not the summary.
func TestParseDoesNotReadARepeatedHeadlineAsTheSummary(t *testing.T) {
	const headline = "Senior Vice President Engineering, Payments Platform"
	p := Parse("JANE EXAMPLE\n" + headline + "\n" + headline + "\njane@example.test\nEXPERIENCE\nAcme Ltd | VP Engineering | 2019 - 2023\n- Ran the payments group.\n")
	if p.CurrentTitle != headline || p.Location != "" {
		t.Fatalf("title %q, location %q", p.CurrentTitle, p.Location)
	}
	if p.Summary != "" {
		t.Errorf("summary = %q, want none", p.Summary)
	}
}

// A repeated headline that is not place-shaped was never the location line, so it is read as before.
func TestParseReadsARepeatedHeadlineThatIsNoPlaceLineAsBefore(t *testing.T) {
	const headline = "Senior Backend Engineer building payment platforms"
	p := Parse("JANE EXAMPLE\n" + headline + "\n" + headline + "\njane@example.test\nEXPERIENCE\nAcme Ltd | Backend Engineer | 2019 - 2023\n- Built the payments service.\n")
	if p.CurrentTitle != headline || p.Location != "" || p.Summary != headline {
		t.Errorf("title %q, location %q, summary %q", p.CurrentTitle, p.Location, p.Summary)
	}
}

// An employer and its city below a role stay that role's: the location is the contact line's.
func TestParseKeepsAnEmployerLineWithItsRole(t *testing.T) {
	for name, tc := range map[string]struct{ text, company, description string }{
		"the employer below a dated role":          {"JANE EXAMPLE\nVP Engineering, Payments\nBerlin | jane@example.test\nBackend Engineer 2019-2023\nAcme Ltd, Berlin\nPayments | Acme Ltd\n", "Acme Ltd", "Payments | Acme Ltd"},
		"the employer below a role with a divider": {"JANE EXAMPLE\nVP Engineering, Payments\nBerlin | jane@example.test\nBackend Engineer | 2019-2023\nAcme Ltd, Berlin\n", "", ""},
	} {
		p := Parse(tc.text)
		if p.CurrentTitle != "VP Engineering, Payments" || p.Location != "Berlin" || warnsNoLocation(p) {
			t.Errorf("%s: title %q, location %q, warnings %q", name, p.CurrentTitle, p.Location, p.Warnings)
		}
		if len(p.Experiences) != 1 {
			t.Errorf("%s: experiences %+v, want one", name, p.Experiences)
			continue
		}
		if role := p.Experiences[0]; role.Title != "Backend Engineer" || role.StartDate != "2019" || role.EndDate != "2023" || role.Company != tc.company || role.Description != tc.description {
			t.Errorf("%s: role %+v", name, role)
		}
	}
}

// The summary is read as before where the headline was the location.
func TestParseKeepsTheSummaryBesideACommaHeadline(t *testing.T) {
	const headline = "Senior Vice President Engineering, Payments Platform"
	for name, tc := range map[string]struct{ text, title, location, summary string }{
		"the headline again inside the prose": {
			"JANE EXAMPLE\nLisbon, Portugal\n" + headline + "\nI currently hold the position of\n" + headline + "\nat Example Bank.\nEXPERIENCE\nAcme Ltd | VP Engineering | 2019 - 2023\n",
			headline, "Lisbon, Portugal", "I currently hold the position of " + headline + " at Example Bank.",
		},
		"the headline again opening the prose, a place above": {
			"JANE EXAMPLE\nLisbon, Portugal\nSenior Software Engineer, Payments and Risk\njane@example.test\nSenior Software Engineer, Payments and Risk\nat Example Bank.\nEXPERIENCE\nBackend Engineer 2019-2023\n",
			"Senior Software Engineer, Payments and Risk", "Lisbon, Portugal", "Senior Software Engineer, Payments and Risk at Example Bank.",
		},
		"the headline again inside the prose, no place": {
			"JANE EXAMPLE\n" + headline + "\njane@example.test\nI currently hold the position of\n" + headline + "\nat Example Bank.\nEXPERIENCE\nAcme Ltd | VP Engineering | 2019 - 2023\n",
			headline, "", "I currently hold the position of " + headline + " at Example Bank.",
		},
		"the headline on a contact line, again with a spaced dash opening the prose": {
			"JANE EXAMPLE\nSenior full-stack engineering leader | Lisbon | jane@example.test\nSenior full - stack engineering leader\nat Example Bank.\nEXPERIENCE\nBackend Engineer 2019-2023\n",
			"Senior full-stack engineering leader", "Lisbon", "Senior full-stack engineering leader at Example Bank.",
		},
		"prose that ends like a place": {
			"JANE EXAMPLE\nVP Engineering, Payments\nLisbon | jane@example.test\nI lead teams working across our offices in\nLisbon, London and New York.\nEXPERIENCE\nAcme Ltd | VP Engineering | 2019 - 2023\n",
			"VP Engineering, Payments", "Lisbon", "I lead teams working across our offices in Lisbon, London and New York.",
		},
		"prose that ends like a short place": {
			"JANE EXAMPLE\nVP Engineering, Payments\nLisbon | jane@example.test\nI lead teams working across our offices in\nLisbon, London and Porto.\nEXPERIENCE\nAcme Ltd | VP Engineering | 2019 - 2023\n",
			"VP Engineering, Payments", "Lisbon", "I lead teams working across our offices in",
		},
		"prose that opens with the contact line's place": {
			"JANE EXAMPLE\nVP Engineering, Payments\nNew York | jane@example.test\nNew York, where payments teams work\nacross three offices and two continents.\nEXPERIENCE\nAcme Ltd | VP Engineering | 2019 - 2023\n",
			"VP Engineering, Payments", "New York", "New York, where payments teams work across three offices and two continents.",
		},
		"prose that opens with the place, the headline on the contact line": {
			"JANE EXAMPLE\nVP Engineering, Payments | New York | jane@example.test\nNew York, where payments teams work\nacross three offices and two continents.\nEXPERIENCE\nAcme Ltd | VP Engineering | 2019 - 2023\n",
			"VP Engineering, Payments", "New York", "New York, where payments teams work across three offices and two continents.",
		},
	} {
		p := Parse(tc.text)
		if p.CurrentTitle != tc.title || p.Location != tc.location || p.Summary != tc.summary {
			t.Errorf("%s: title %q, location %q, summary %q; want %q, %q, %q", name, p.CurrentTitle, p.Location, p.Summary, tc.title, tc.location, tc.summary)
		}
		if slices.Contains(p.Warnings, "No summary section was found.") {
			t.Errorf("%s: summary %q, warnings %q", name, p.Summary, p.Warnings)
		}
	}
}
