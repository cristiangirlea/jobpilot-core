package cv

import "testing"

// A headline that ends in years below a phone is the headline, so the years pass skips it.
func TestParseReadsNoSkillFromAHeadlineBelowAPhone(t *testing.T) {
	text := "JANE EXAMPLE\n+40 700 000 000\nSenior Go Developer 8+ years\nSKILLS\nGo 8 years\n"
	if title := Parse(text).CurrentTitle; title != "Senior Go Developer 8+ years" {
		t.Errorf("title = %q", title)
	}
	checkSkillYears(t, "a headline below a phone", text, map[string]float64{"Go": 8}, []string{"Senior Go Developer"})
}

// A contact line between the name and the headline is passed over, never read as
// the title; below the contact lines only a short headline is taken.
func TestParseReadsTheHeadlineBelowContactLines(t *testing.T) {
	const prose = "I build payment platforms for banks and fintechs across Europe."
	const none = "\x00" // the summary must be empty
	for name, tc := range map[string]struct{ text, title, location, summary string }{
		"a phone":                         {"JANE EXAMPLE\n+40 700 000 000\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a place":                         {"JANE EXAMPLE\nLisbon, Portugal\nBackend Engineer\n", "Backend Engineer", "Lisbon, Portugal", ""},
		"a separated line":                {"JANE EXAMPLE\n+40 700 000 000 | Lisbon, Portugal\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a phone and a place":             {"JANE EXAMPLE\nPhone: +40 700 000 000\nLisbon, Portugal\nPlatform Engineer\n", "Platform Engineer", "Lisbon, Portugal", ""},
		"labelled handles":                {"JANE EXAMPLE\nLinkedIn: jane-engineer\nGitHub: janeexample\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a role word in a link":           {"JANE EXAMPLE\n+40 700 000 000 | github.com/jane-engineer\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a line of links":                 {"JANE EXAMPLE\njane@example.com | github.com/janeexample | linkedin.com/in/janeexample\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a hyphenated phone":              {"JANE EXAMPLE\n+55 (11) 91234-5678\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a bulleted contact line":         {"JANE EXAMPLE\n• Lisbon, Portugal • +40 700 000 000\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a place and a note":              {"JANE EXAMPLE\nLisbon, Portugal | open to remote work and relocation\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a Contact heading":               {"JANE EXAMPLE\n+40 700 000 000\nContact\njane@example.com\nBackend Engineer\n", "Backend Engineer", "", ""},
		"two phones":                      {"JANE EXAMPLE\n+40 700 000 000\n+351 911 111 111\nBackend Engineer\n", "Backend Engineer", "", ""},
		"link labels":                     {"JANE EXAMPLE\n+40 700 000 000\nLinkedIn · GitHub\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a labelled sidebar":              {"JANE EXAMPLE\nEmail\njane@example.com\nPhone\n+40 700 000 000\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a place with a note in brackets": {"JANE EXAMPLE\n+40 700 000 000\nLisbon, Portugal (Remote)\nBackend Engineer\n", "Backend Engineer", "", ""},
		// An email or a link alone was passed over before too: the old rules still hold after it.
		"an email, then a country":  {"JANE EXAMPLE\njane@example.com\nPortugal\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a link, then a place note": {"JANE EXAMPLE\ngithub.com/janeexample\nLisbon, Portugal / Remote\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a long headline below an email": {"JANE EXAMPLE\njane@example.com\nSenior Backend Engineer building payment platforms for European banks\n" + prose + "\nEXPERIENCE\nAcme Ltd\n",
			"Senior Backend Engineer building payment platforms for European banks", "", prose},
		"a rule under a phone": {"JANE EXAMPLE\n+40 700 000 000\n------------------------\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a short headline below an email": {"JANE EXAMPLE\njane@example.com\nWeb producer\nExperienced engineer building secure and reliable payment systems\nEXPERIENCE\nAcme Ltd\n",
			"Web producer", "", "Experienced engineer building secure and reliable payment systems"},
		"a headline below a phone":      {"JANE EXAMPLE\n+40 700 000 000\nBackend engineer building payment systems in Go\njane@example.com\n", "Backend engineer building payment systems in Go", "", ""},
		"a heading word in a title":     {"JANE EXAMPLE\n+40 700 000 000\nEXPERIENCE DESIGNER\n", "EXPERIENCE DESIGNER", "", ""},
		"a hyphenated title":            {"JANE EXAMPLE\n+40 700 000 000\nTech-Lead Engineer | Go | Kubernetes\n", "Tech-Lead Engineer", "", ""},
		"a headline above its sentence": {"JANE EXAMPLE\njane@example.com\nSenior Platform Engineer for Cloud Services\niOS infrastructure is my area of focus.\n", "Senior Platform Engineer for Cloud Services", "", ""},
		"the summary stays the summary": {"JANE EXAMPLE\n+40 700 000 000\nBackend Engineer\n" + prose + "\nEXPERIENCE\nAcme Ltd\n", "Backend Engineer", "", prose},
		// Below the contact lines, anything but a short headline means the CV has none.
		"a summary sentence":          {"JANE EXAMPLE\n+40 700 000 000\n" + prose + "\nEXPERIENCE\nAcme Ltd\n", "", "", prose},
		"a summary that names a role": {"JANE EXAMPLE\n+40 700 000 000\nI am a backend engineer building payment platforms for banks.\nEXPERIENCE\nAcme Ltd\n", "", "", "I am a backend engineer building payment platforms for banks."},
		"a wrapped summary": {"JANE EXAMPLE\n+40 700 000 000\nI build payment platforms for banks and fintechs\nacross Europe and lead small teams of engineers.\nEXPERIENCE\nAcme Ltd\n",
			"", "", "I build payment platforms for banks and fintechs across Europe and lead small teams of engineers."},
		"a long wrapped line": {"JANE EXAMPLE\n+40 700 000 000\nSoftware engineer with 12 years of experience in payments and cloud\nsystems for banks across Europe.\nEXPERIENCE\nAcme Ltd\n",
			"", "", "Software engineer with 12 years of experience in payments and cloud systems for banks across Europe."},
		"a short wrapped line": {"JANE EXAMPLE\n+40 700 000 000\nExperienced backend engineer building payment platforms for\nbanks across Europe.\nEXPERIENCE\nAcme Ltd\n",
			"", "", "Experienced backend engineer building payment platforms for banks across Europe."},
		"a short wrapped line below a place": {"JANE EXAMPLE\nLisbon, Portugal\nExperienced backend engineer building payment platforms for\nbanks across Europe.\nEXPERIENCE\nAcme Ltd\n",
			"", "Lisbon, Portugal", "Experienced backend engineer building payment platforms for banks across Europe."},
		"a heading":                  {"JANE EXAMPLE\n+40 700 000 000\nLisbon, Portugal\nPROFESSIONAL SUMMARY\n" + prose + "\n", "", "Lisbon, Portugal", prose},
		"a heading with a role word": {"JANE EXAMPLE\n+40 700 000 000\nINDEPENDENT ENGINEERING & OPEN SOURCE\nPayments Gateway\n", "", "", ""},
		"a section after a place":    {"JANE EXAMPLE\nLisbon, Portugal\nEXPERIENCE\nAcme Payments Ltd\nBackend Engineer 2019 - 2023\n", "", "Lisbon, Portugal", none},
		"a skills line":              {"JANE EXAMPLE\n+40 700 000 000\nSkills: Prompt Engineering, Go, Python\nEXPERIENCE\nAcme Ltd\n", "", "", none},
		"a dated role":               {"JANE EXAMPLE\n+40 700 000 000\nBackend Engineer 2019 - 2023\nAcme Ltd\n", "", "", ""},
		// Before any contact line the headline is read as it always was.
		"a title with a comma":              {"JANE EXAMPLE\nBackend Engineer, Payments\n+40 700 000 000\n", "Backend Engineer, Payments", "", ""},
		"a title without a role word":       {"JANE EXAMPLE\nVP Engineering, Payments\n+40 700 000 000\n", "VP Engineering, Payments", "", ""},
		"a title and its stack":             {"JANE EXAMPLE\nLead Engineer | Python | Go\njane@example.com\n", "Lead Engineer", "", ""},
		"a title before a phone":            {"JANE EXAMPLE\nProduct Strategist | +40 700 000 000\n" + prose + "\n", "Product Strategist", "", prose},
		"a separated title":                 {"JANE EXAMPLE\nEngineering Leader | Go | Kubernetes\n" + prose + "\nEXPERIENCE\nAcme Ltd\n", "Engineering Leader", "", prose},
		"a title with a dot":                {"JANE EXAMPLE\nSite Reliability · Platform\n+40 700 000 000\n", "Site Reliability · Platform", "", ""},
		"a rule under the name":             {"JANE EXAMPLE\n------------------------\nBackend Engineer\n", "Backend Engineer", "", ""},
		"a headline with years":             {"JANE EXAMPLE\nSenior Go Developer with 8+ years of backend experience\nLisbon, Portugal\n", "Senior Go Developer with 8+ years of backend experience", "", ""},
		"a tagline after a pipe":            {"JANE EXAMPLE\nBackend Engineer | building reliable payment systems at scale\nLisbon, Portugal\n", "Backend Engineer", "", ""},
		"a label word in a title":           {"JANE EXAMPLE\nMobile QA\n+40 700 000 000\n", "Mobile QA", "", ""},
		"a label word in a separated title": {"JANE EXAMPLE\nWeb · Mobile Developer\n+40 700 000 000\n", "Web · Mobile Developer", "", ""},
		"a long headline below a word":      {"JANE EXAMPLE\nRESUME\nSenior Backend Engineer building payment platforms for European banks\n", "Senior Backend Engineer building payment platforms for European banks", "", ""},
		"a comma title with a bracket":      {"JANE EXAMPLE\nCloud Platform (AWS), Payments\n+40 700 000 000\n", "Cloud Platform (AWS), Payments", "", ""},
		"a headline above a bare domain":    {"JANE EXAMPLE\n+40 700 000 000\nBackend Engineer\nwww.janeexample.dev\n", "Backend Engineer", "", ""},
		"a work word in a title":            {"JANE EXAMPLE\nHybrid Cloud Expert\n+40 700 000 000\n", "Hybrid Cloud Expert", "", ""},
	} {
		p := Parse(tc.text)
		if p.CurrentTitle != tc.title {
			t.Errorf("%s: title = %q, want %q", name, p.CurrentTitle, tc.title)
		}
		if tc.location != "" && p.Location != tc.location {
			t.Errorf("%s: location = %q, want %q", name, p.Location, tc.location)
		}
		if want := tc.summary; want == none && p.Summary != "" {
			t.Errorf("%s: summary = %q, want none", name, p.Summary)
		} else if want != "" && want != none && p.Summary != want {
			t.Errorf("%s: summary = %q, want %q", name, p.Summary, want)
		}
	}
}
