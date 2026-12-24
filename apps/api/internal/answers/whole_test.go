package answers

import (
	"context"
	"go/scanner"
	"go/token"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

// factSubject is an invented candidate with every fact the resolver can draw on.
func factSubject() Subject {
	s := corpusSubject()
	s.Profile.GitHub = "https://github.com/anapop"
	return s
}

// otherLanguageQuestions each share a fragment with an English rule and ask
// for something no stored fact answers: somebody else's details, or a number
// of years.
var otherLanguageQuestions = []struct{ language, question string }{
	{"German", "E-Mail-Adresse (Referenzperson)"},
	{"German", "Remote-Erfahrung (Jahre)"},
	{"German", "LinkedIn-Profil Ihres Vorgesetzten"},
	{"German", "Phone (Notfallkontakt)"},
	{"German", "Arbeitserlaubnis (Work Permit) vorhanden?"},
	{"German", "Wer ist Ihr Sponsor im Unternehmen?"},
	{"German", "Gehaltsvorstellung / Salary des aktuellen Teams"},
	{"French", "E-mail du responsable"},
	{"French", "Téléphone du référent"},
	{"French", "Telephone du referent"},
	{"French", "Expérience en remote (années)"},
	{"French", "Portfolio de l'entreprise actuelle"},
	{"Spanish", "E-mail del responsable"},
	{"Spanish", "Experiencia remote (años)"},
	{"Spanish", "Experiencia remote (anos)"},
	{"Spanish", "City de la empresa"},
	{"Dutch", "Portfolio van je vorige werkgever"},
	{"Dutch", "Remote werken: hoeveel dagen per week?"},
	{"Dutch", "E-mailadres van je leidinggevende"},
	{"Portuguese", "E-mail do responsável do RH"},
	{"Portuguese", "Salário pretendido pela equipa (salary)"},
	{"Polish", "E-mail przełożonego"},
	{"Polish", "Praca hybrydowa czy onsite?"},
	{"Polish", "GitHub zespołu"},
	{"Swedish", "Email till din chef"},
	{"Swedish", "Erfarenhet av remote-arbete (år)"},
	{"Swedish", "Erfarenhet av remote-arbete (ar)"},
	{"Swedish", "Mobilnummer för referensperson (phone)"},
	{"Italian", "Esperienza remote (anni)"},
}

// notDrafted are those of them no provider is asked about either: a work
// authorization or sponsorship question is the user's own to answer, and one
// a rule reads in part takes only the answer saved for its very text.
var notDrafted = map[string]string{
	"Arbeitserlaubnis (Work Permit) vorhanden?": KeyAuthorization,
	"Wer ist Ihr Sponsor im Unternehmen?":       KeySponsorship,
	"City de la empresa":                        "",
}

// A question in another language is never filled from a stored fact, with or
// without a provider: it is left unanswered, or drafted and held for review.
func TestQuestionsInOtherLanguagesGetNoStoredFact(t *testing.T) {
	languages := map[string]bool{}
	for _, c := range otherLanguageQuestions {
		languages[c.language] = true

		bank := &fakeBank{}
		bare := &Service{Bank: bank, LLM: llm.New(nil, nil, 0, 0)}
		got, err := bare.Resolve(context.Background(), "u1", Question{Text: c.question}, factSubject())
		if err != nil {
			t.Fatal(err)
		}
		if got.Source != SourceUnanswered || got.Answer != "" || got.Approved || !got.NeedsReview || len(bank.saved) != 0 {
			t.Errorf("%s %q without a provider: answered %q from %s (key %q, approved %v, review %v), want it left unanswered for review",
				c.language, c.question, got.Answer, got.Source, got.QuestionKey, got.Approved, got.NeedsReview)
		}

		bank = &fakeBank{}
		provider := &countingProvider{}
		drafting := &Service{Bank: bank, LLM: llm.New(provider, nil, 0, 0)}
		got, err = drafting.Resolve(context.Background(), "u1", Question{Text: c.question}, factSubject())
		if err != nil {
			t.Fatal(err)
		}
		if key, left := notDrafted[c.question]; left {
			if got.Source != SourceUnanswered || got.Answer != "" || got.Approved || !got.NeedsReview || got.QuestionKey != key || provider.calls != 0 || len(bank.saved) != 0 {
				t.Errorf("%s %q with a provider: answered %q from %s (key %q, approved %v, review %v, %d provider calls, %d saved), want it left unanswered with key %q and no draft",
					c.language, c.question, got.Answer, got.Source, got.QuestionKey, got.Approved, got.NeedsReview, provider.calls, len(bank.saved), key)
			}
			continue
		}
		if got.Source != SourceAI || got.Approved || !got.NeedsReview || provider.calls != 1 {
			t.Errorf("%s %q with a provider: answered %q from %s (key %q, approved %v, review %v, %d provider calls), want a draft held for review",
				c.language, c.question, got.Answer, got.Source, got.QuestionKey, got.Approved, got.NeedsReview, provider.calls)
		}
		for _, saved := range bank.saved {
			if saved.Approved || saved.QuestionKey != "" {
				t.Errorf("%s %q: saved to the bank as %+v, want an unapproved draft with no key", c.language, c.question, saved)
			}
		}
	}
	if len(otherLanguageQuestions) < 14 || len(languages) < 4 {
		t.Fatalf("%d questions in %d languages; the table must keep at least 14 in 4", len(otherLanguageQuestions), len(languages))
	}
}

// The candidate's approved answer to an English question of the same kind is
// not reused for one that only shares a word with it.
func TestQuestionsInOtherLanguagesReuseNoAnswerOfTheSameKind(t *testing.T) {
	approved := func(key, question, answer string) models.AnswerEntry {
		return models.AnswerEntry{ID: key, QuestionKey: key, QuestionNormalized: Normalize(question), Answer: answer,
			RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Approved: true}
	}
	entries := []models.AnswerEntry{
		approved(KeyEmail, "Email", "ana@example.com"),
		approved(KeyPhone, "Phone", "+40 700 000 000"),
		approved(KeyRemotePreference, "Remote work preference", "Remote"),
		approved(KeyLinkedIn, "LinkedIn profile", "https://linkedin.com/in/anapop"),
		approved(KeyGitHub, "GitHub", "https://github.com/anapop"),
		approved(KeyPortfolio, "Website", "https://anapop.dev"),
		approved(KeySalary, "Salary expectations", "85,000 EUR per year"),
		approved(KeySponsorship, "Do you need sponsorship?", "No"),
		approved(KeyAuthorization, "Work authorization", "Yes"),
		approved(KeyLocation, "Location", "Lisbon, Portugal"),
	}
	// Nothing on the profile answers, so the bank is the first thing asked.
	s := subject()
	s.Profile = models.Profile{Name: "Ana Pop"}
	for _, c := range otherLanguageQuestions {
		bank := &fakeBank{entries: entries}
		service := &Service{Bank: bank, LLM: llm.New(nil, nil, 0, 0)}
		got, err := service.Resolve(context.Background(), "u1", Question{Text: c.question}, s)
		if err != nil {
			t.Fatal(err)
		}
		if got.Answer != "" || got.Approved || got.Reused || got.Source != SourceUnanswered || len(bank.touched) != 0 {
			t.Errorf("%s %q: answered %q from %s (key %q, approved %v), want no answer reused",
				c.language, c.question, got.Answer, got.Source, got.QuestionKey, got.Approved)
		}
	}
}

// English questions that hold the words of a fact's label and ask for
// something else, and labels that are the fact's own under their decoration.
func TestNearMissesOfWholeLabels(t *testing.T) {
	for _, c := range []struct {
		question, want, why string
	}{
		{"Phone number of your current manager", "", "a second subject: the manager's number"},
		{"Email address of a reference", "", "a second subject: the reference's address"},
		{"LinkedIn profile of your manager", "", "a second subject"},
		{"Referee email address", "", "a second subject before the label"},
		{"Emergency contact phone number", "", "a second subject before the label"},
		{"Describe your experience with remote teams", "", "the first rule decides; a later one does not take the question over"},
		{"Email and phone", "", "two facts asked in one field"},
		{"Phone number (emergency contact)", "", "the qualifier names another person"},
		{"Email (of your referee)", "", "the brackets hold text, which counts"},
		{"Email <of your referee>", "", "angle brackets around words are not markup"},
		{"Email <i am the referee>", "", "a tag name before words is not markup"},
		{"Full name (as on your passport)", "", "a qualifier after the label may change what is asked"},
		{"Remote experience (years)", "", "years of remote work, not a preference"},
		{"What time zone are you in?", "", "a time zone, not a way of working"},
		{"Why are you leaving your current role?", "", "mentions the current role, asks for a reason"},
		{"How many years have you lived in Lisbon?", "", "years of something that is not work"},
		{"Remote?", "", "one way of working alone may ask about the job"},
		{"Hybrid", "", "one way of working alone may ask about the job"},
		{"Current salary", "", "the stored fact is the expectation"},
		{"Country of origin", "", "the stored fact is where the candidate lives"},
		{"In which country do you currently work?", "", "the stored fact is where the candidate lives"},
		{"Are you legally allowed to work remotely in Canada?", "", "a place to work from, not a way of working"},
		{"GitLab", "", "the stored fact is the GitHub address"},
		{"Which languages do you speak at C1?", "", "a level the stored list does not state"},
		{"Email 日本語", "", "the letters Normalize drops are part of the label"},
		{"Téléphone", "", "the letters Normalize drops are part of the label"},
		{"E\u0301mail", "", "a combining accent is part of its letter"},
		{"Email \u0662", "", "a digit Normalize drops numbers the field, as in Email 2"},
		{"", "", "an empty label"},
		{"???", "", "only characters Normalize drops"},
		{"(optional)", "", "only a word Normalize drops"},
		{"日本語", "", "only letters Normalize drops"},

		{"What is your\nemail address?", "ana@example.com", "a line break is a space"},
		{"EMAIL ADDRESS", "ana@example.com", "capitals"},
		{"** Email: **", "ana@example.com", "punctuation around the label"},
		{"- Phone number -", "+40 700 000 000", "punctuation around the label"},
		{"Email (required)", "ana@example.com", "a required mark"},
		{"Email *", "ana@example.com", "a required mark"},
		{"<label>E-mail <b>address</b></label>", "ana@example.com", "markup around the label"},
		{"<span title=\"é\">Email</span>", "ana@example.com", "markup is not part of the label, whatever it holds"},
		{"Your phone number", "+40 700 000 000", "the candidate's own"},
		{"LinkedIn profile URL", "https://linkedin.com/in/anapop", "a whole label"},
	} {
		service := &Service{Bank: &fakeBank{}, LLM: llm.New(nil, nil, 0, 0)}
		got, err := service.Resolve(context.Background(), "u1", Question{Text: c.question}, factSubject())
		if err != nil {
			t.Fatal(err)
		}
		if c.want == "" {
			if got.Answer != "" || got.Approved || got.Source == SourceProfile || got.QuestionKey != "" {
				t.Errorf("%q: answered %q from %s (key %q, approved %v), want no stored fact: %s",
					c.question, got.Answer, got.Source, got.QuestionKey, got.Approved, c.why)
			}
			continue
		}
		if got.Answer != c.want || got.Source != SourceProfile || !got.Approved {
			t.Errorf("%q: got %q from %s (approved %v), want %q from the profile: %s",
				c.question, got.Answer, got.Source, got.Approved, c.want, c.why)
		}
	}
}

// wholeQuestions are labels and questions that are all of a fact's question,
// with the key they keep. open marks those ending in a place, an employer or
// a skill, where more words are part of the question.
var wholeQuestions = []struct {
	question, key string
	open          bool
}{
	{"Full name", KeyFullName, false},
	{"Name", KeyFullName, false},
	{"Legal name", KeyFullName, false},
	{"First Name", KeyFirstName, false},
	{"Given name", KeyFirstName, false},
	{"Last name", KeyLastName, false},
	{"Surname", KeyLastName, false},
	{"Preferred First Name", KeyPreferredName, false},
	{"What name would you prefer us to use?", KeyPreferredName, false},
	{"What's the name you'd prefer us to use throughout the interview process?", KeyPreferredName, false},
	{"Have you previously worked at or consulted for Northwind?", KeyWorkedHere, true},
	{"Have you been employed by Globex before?", KeyWorkedHere, true},
	{"Have you worked here before?", KeyWorkedHere, false},
	{"Are you currently located in Romania?", KeyLocatedIn, true},
	{"Are you based in Germany, Spain, Sweden, Ireland or the UK?", KeyLocatedIn, true},
	{"Current Employer", KeyCurrentEmployer, false},
	{"What is the name of your current company?", KeyCurrentEmployer, false},
	{"Current company / organisation", KeyCurrentEmployer, false},
	{"Current Job Title", KeyCurrentTitle, false},
	{"Your current role", KeyCurrentTitle, false},
	{"What country and time zone are you based in?", KeyCountryTimezone, false},
	{"Country and timezone", KeyCountryTimezone, false},
	{"Please select all the languages you speak fluently.", KeySpokenLanguages, false},
	{"Which languages do you speak?", KeySpokenLanguages, false},
	{"Email", KeyEmail, false},
	{"E-mail address", KeyEmail, false},
	{"What is your email address?", KeyEmail, false},
	{"Phone", KeyPhone, false},
	{"Phone number", KeyPhone, false},
	{"Mobile number", KeyPhone, false},
	{"Your telephone number", KeyPhone, false},
	{"Location", KeyLocation, false},
	{"City", KeyLocation, false},
	{"Where are you based?", KeyLocation, false},
	{"What is your current country of residence?", KeyCountry, false},
	{"Please choose the country in which you are located.", KeyCountry, false},
	{"Country where you are based", KeyCountry, false},
	{"City of residence", KeyCity, false},
	{"Which city do you live in?", KeyCity, false},
	{"LinkedIn Profile", KeyLinkedIn, false},
	{"LinkedIn profile URL", KeyLinkedIn, false},
	{"GitHub", KeyGitHub, false},
	{"Your GitHub profile", KeyGitHub, false},
	{"Website", KeyPortfolio, false},
	{"Portfolio URL", KeyPortfolio, false},
	{"Personal website", KeyPortfolio, false},
	{"What are your salary expectations?", KeySalary, false},
	{"Expected day rate", KeySalary, false},
	{"Annual salary expectation", KeySalary, false},
	{"Desired gross annual salary?", KeySalary, false},
	{"What is your notice period?", KeyNotice, false},
	{"Current company notice period", KeyNotice, false},
	{"What is your notice period at your current company?", KeyNotice, false},
	{"Earliest start date", KeyNotice, false},
	{"Do you need sponsorship?", KeySponsorship, false},
	{"Will you require visa sponsorship now or in future?", KeySponsorship, false},
	{"Will you now or in the future require sponsorship for a visa to remain in your current location?", KeySponsorship, false},
	{"Do you now or in the future require visa sponsorship to continue working in your country?", KeySponsorship, false},
	{"Are you authorized to work here?", KeyAuthorization, false},
	{"Are you currently eligible to work in your country of residence?", KeyAuthorization, true},
	{"Are you legally authorised to work full-time in the country where this job is based?", KeyAuthorization, true},
	{"Remote work preference", KeyRemotePreference, false},
	{"What is your preferred working arrangement?", KeyRemotePreference, false},
	{"Do you prefer remote, hybrid or onsite work?", KeyRemotePreference, false},
	{"Remote / Hybrid / On-site", KeyRemotePreference, false},
	{"How many years of professional experience do you have?", KeyYearsExperience, true},
	{"How many years of Go experience do you have?", KeyYearsExperience, true},
	{"How many years have you used Go?", KeyYearsExperience, true},
	{"Years of professional experience", KeyYearsExperience, false},
}

// Every whole question keeps the key the fragment rules give it, and with it
// the stored fact, as before the whole forms existed.
func TestWholeQuestionsKeepTheirKeyAndFact(t *testing.T) {
	covered := map[string]bool{}
	service := &Service{Bank: &fakeBank{}, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
	for _, c := range wholeQuestions {
		covered[c.key] = true
		if loose, got := looseKey(c.question), Classify(c.question); loose != c.key || got != c.key {
			t.Errorf("%q: fragment key %q, key %q, want %q for both", c.question, loose, got, c.key)
			continue
		}
		if !AnswersFromProfile(c.question) {
			t.Errorf("%q: not read as a question the profile answers", c.question)
		}
		got, err := service.Resolve(context.Background(), "u1", Question{Text: c.question}, factSubject())
		if err != nil {
			t.Fatal(err)
		}
		if got.Source != SourceProfile || got.Answer == "" || got.QuestionKey != c.key {
			t.Errorf("%q: got %q from %s, want a stored fact", c.question, got.Answer, got.Source)
		}
	}
	for _, keys := range []iter.Seq[string]{maps.Keys(wholeForms), maps.Keys(wholeInNarrowed), maps.Keys(wholeInTemplates)} {
		for key := range keys {
			if !covered[key] {
				t.Errorf("no whole question in the table for %q", key)
			}
		}
	}
}

// The whole forms, the whole-question patterns in narrowed and the two keys
// the closed templates answer are exactly the keys a stored fact can answer:
// one missing would leave its fragment rule handing the fact out.
func TestEveryKeyAStoredFactAnswersHasAWholeForm(t *testing.T) {
	located, worked := factSubject(), factSubject()
	located.Question = "Are you based in the EU?"
	worked.Question = "Have you previously worked at Northwind?"
	for _, r := range rules {
		_, fromProfile := profileAnswer(r.key, located.Profile)
		_, gate := subjectAnswer(r.key, located)
		_, history := subjectAnswer(r.key, worked)
		factual := fromProfile || gate || history || nameKeys[r.key] || r.key == KeyYearsExperience
		_, form := wholeForms[r.key]
		if places := count(form, wholeInNarrowed[r.key], wholeInTemplates[r.key]); places > 1 || (places == 1) != factual {
			t.Errorf("%q: answered by a stored fact %v, its whole question is stated in %d places", r.key, factual, places)
		}
	}
	for key := range wholeInNarrowed {
		whole, ok := narrowed[key]
		if !ok {
			t.Errorf("%q has no pattern in narrowed", key)
			continue
		}
		source := whole.String()
		alternatives := strings.Count(source, "$|^")
		if !strings.HasPrefix(source, "^") || !strings.HasSuffix(source, "$") || strings.Count(source, "|^") != alternatives || strings.Count(source, "$|") != alternatives {
			t.Errorf("the pattern for %q is not anchored at both ends of each alternative: %s", key, source)
		}
	}
	for key, form := range wholeForms {
		if source := form.String(); !strings.HasPrefix(source, "^(?:") || !strings.HasSuffix(source, ")$") {
			t.Errorf("the form for %q is not anchored at both ends: %s", key, source)
		}
	}
}

func count(stated ...bool) int {
	n := 0
	for _, s := range stated {
		if s {
			n++
		}
	}
	return n
}

// A word put before, inside or after a whole question leaves a question the
// forms do not know: no stored fact answers it, unless the word lands in a
// name the question ends with.
func TestAWordAddedToAWholeQuestionTakesItsKey(t *testing.T) {
	for _, c := range wholeQuestions {
		words := strings.Fields(c.question)
		for _, added := range []string{"Referenzperson", "zzz", "años", "manager's"} {
			for at := 0; at <= len(words); at++ {
				if c.open && at > 0 {
					break
				}
				changed := strings.Join(append(append(slices.Clone(words[:at]), added), words[at:]...), " ")
				got := Classify(changed)
				if wholeInTemplates[got] {
					// The key stays, and only a closed template gets the fact.
					if !OwnAnswerOnly(changed, nil) {
						t.Errorf("%q keeps %q and is still read as a template: %q is not part of the question %q", changed, got, added, c.question)
					}
					continue
				}
				if AnswersFromProfile(changed) || wholeForms[got] != nil {
					t.Errorf("Classify(%q) = %q, a key a stored fact answers: %q is not part of the question %q", changed, got, added, c.question)
				}
			}
		}
	}
}

// literalsIn reads every string a test file holds, and the quoted strings
// inside it, so the labels in fixtures written as JSON or HTML count too. A
// file that is not Go is read for its quoted strings alone.
func literalsIn(t *testing.T, patterns ...string) []string {
	t.Helper()
	inner := regexp.MustCompile(`"((?:[^"\\]|\\.)*)"|'([^']*)'|>([^<>]+)<`)
	seen := map[string]bool{}
	quoted := func(text string) {
		for _, match := range inner.FindAllStringSubmatch(text, -1) {
			seen[match[1]], seen[match[2]], seen[match[3]] = true, true, true
		}
	}
	for _, pattern := range patterns {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("no test files match %s (%v)", pattern, err)
		}
		for _, name := range files {
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(name, ".go") {
				quoted(string(data))
				continue
			}
			var s scanner.Scanner
			fset := token.NewFileSet()
			s.Init(fset.AddFile(name, fset.Base(), len(data)), data, nil, 0)
			for {
				_, tok, lit := s.Scan()
				if tok == token.EOF {
					break
				}
				if tok != token.STRING {
					continue
				}
				text, err := strconv.Unquote(lit)
				if err != nil {
					continue
				}
				seen[text] = true
				quoted(text)
			}
		}
	}
	return slices.Collect(maps.Keys(seen))
}

// The whole forms only take keys away. For every label and question the tests
// of the resolver, the form readers, the sender and the API, the MCP
// end-to-end test and the smoke scripts hold, and for each with a word added,
// the key is the fragment rules' or none.
func TestClassifyGivesTheFragmentKeyOrNone(t *testing.T) {
	literals := literalsIn(t, "*_test.go", "../ats/*_test.go", "../sender/*_test.go", "../httpapi/*_test.go",
		"../../../mcp/e2e_test.go", "../../../../scripts/*.ps1")
	for _, c := range wholeQuestions {
		literals = append(literals, c.question)
	}
	for _, c := range otherLanguageQuestions {
		literals = append(literals, c.question)
	}
	if len(literals) < 2000 {
		t.Fatalf("only %d literals read; the test files were not found", len(literals))
	}
	questions := slices.Clone(literals)
	for _, literal := range literals {
		words := strings.Fields(literal)
		if len(words) == 0 || len(words) > 8 {
			continue
		}
		for i, added := range []string{"email", "remote", "Jahre"} {
			for _, at := range []int{0, (len(words) + i) / 2, len(words)} {
				questions = append(questions, strings.Join(append(append(slices.Clone(words[:at]), added), words[at:]...), " "))
			}
		}
	}
	var kept, dropped atomic.Int64
	sideBySide(t, questions, func(t *testing.T, question string) {
		loose, got := looseKey(question), Classify(question)
		switch {
		case got == loose:
			kept.Add(1)
		case got == "":
			dropped.Add(1)
			_, form := wholeForms[loose]
			if _, pattern := narrowed[loose]; !form && !pattern && !slices.Contains(aboutTheEmployer, question) {
				t.Errorf("Classify(%q) dropped %q, which has no whole form and no pattern in narrowed", question, loose)
			}
		default:
			t.Errorf("Classify(%q) = %q, but the fragment rules give %q", question, got, loose)
		}
	})
	t.Logf("%d literals: %d questions kept the fragment key, %d lost it", len(literals), kept.Load(), dropped.Load())
	if kept.Load() == 0 || dropped.Load() == 0 {
		t.Fatalf("%d keys kept and %d dropped; both must happen for this to test anything", kept.Load(), dropped.Load())
	}
}

// overlapping are questions two fragment rules match: fragment is the key the
// first gave before the whole forms, also the key of the other, and key what
// Classify gives. The keys are written out, so a rule moved in the table shows.
var overlapping = []struct{ question, fragment, also, key string }{
	{"How many years of remote experience do you have?", KeyRemotePreference, KeyYearsExperience, ""},
	{"Describe your experience with remote teams", KeyRemotePreference, KeyTechExperience, ""},
	{"What is your notice period at your current role?", KeyCurrentTitle, KeyNotice, ""},
	{"What is your salary expectation for this remote role?", KeySalary, KeyRemotePreference, ""},
	{"What is your notice period and are you authorized to work in Canada?", KeyNotice, KeyAuthorization, ""},
	{"What is your notice period, and are you authorized to work?", KeyNotice, KeyAuthorization, ""},
	{"What are your salary expectations, and will you require sponsorship?", KeySalary, KeySponsorship, ""},
	{"Current employer, and whether you need a work permit", KeyCurrentEmployer, KeyAuthorization, ""},
	{"Email address and phone number", KeyEmail, KeyPhone, ""},
	{"Which country do you live in currently?", KeyLocatedIn, KeyCountry, ""},
	{"LinkedIn profile or personal website", KeyLinkedIn, KeyPortfolio, ""},
	{"Current job title and salary", KeyCurrentTitle, KeySalary, ""},
	{"How many years of experience with Go do you have?", KeyYearsExperience, KeyTechExperience, ""},
	{"Name of your current employer and your notice period", KeyCurrentEmployer, KeyNotice, ""},
	{"When can you start, and what is your notice period?", KeyNotice, KeyStartDate, ""},

	{"Do you require visa sponsorship to work remotely?", KeySponsorship, KeyRemotePreference, KeySponsorship},
	{"Are you authorized to work in the US without sponsorship?", KeySponsorship, KeyAuthorization, KeySponsorship},
	{"What country and time zone are you based in?", KeyCountryTimezone, KeyRemotePreference, KeyCountryTimezone},
	{"Are you based in a country where you can work remotely?", KeyLocatedIn, KeyRemotePreference, KeyLocatedIn},
	{"How many years have you worked with Go?", KeyYearsExperience, KeyTechExperience, KeyYearsExperience},
	{"Why do you want to work at Northwind remotely?", KeyWhyCompany, KeyRemotePreference, KeyWhyCompany},
	{"Tell us about yourself and your salary expectations", KeyAboutYou, KeySalary, KeyAboutYou},
	{"Are you willing to relocate or do you prefer remote work?", KeyRelocation, KeyRemotePreference, KeyRelocation},
}

// A question two rules match keeps the first rule's key or gets none; the
// rule behind never takes it over, whatever its own whole form would accept.
func TestOverlappingRulesGiveTheFirstKeyOrNone(t *testing.T) {
	matches := func(key, normalized string) bool {
		return slices.ContainsFunc(rules, func(r rule) bool { return r.key == key && r.pattern.MatchString(normalized) })
	}
	kept, dropped := 0, 0
	for _, c := range overlapping {
		normalized := Normalize(c.question)
		if c.also == c.fragment || !matches(c.fragment, normalized) || !matches(c.also, normalized) {
			t.Errorf("%q: the rules for %q and %q must both match it", c.question, c.fragment, c.also)
		}
		if c.key != c.fragment && c.key != "" {
			t.Errorf("%q: the row expects %q, neither the first rule's key nor none", c.question, c.key)
		}
		if got := looseKey(c.question); got != c.fragment {
			t.Errorf("%q: the fragment rules give %q, want %q as before the whole forms", c.question, got, c.fragment)
		}
		if got := Classify(c.question); got != c.key {
			t.Errorf("Classify(%q) = %q, want %q", c.question, got, c.key)
		}
		if wholeInTemplates[c.key] && !OwnAnswerOnly(c.question, nil) {
			t.Errorf("%q keeps %q and is no template: it must be the user's own to answer", c.question, c.key)
		}
		if c.key == "" {
			dropped++
		} else {
			kept++
		}
	}
	if kept < 3 || dropped < 7 {
		t.Fatalf("%d rows keep their key and %d lose it; the table must keep at least 3 and 7", kept, dropped)
	}
}

// A label asking for the years of one skill is not a whole form: the skill's
// recorded years stay unused and it is left for review. The question is one.
func TestYearsOfASkillAsALabelIsLeftForReview(t *testing.T) {
	service := &Service{Bank: &fakeBank{}, LLM: llm.New(nil, nil, 0, 0)}
	for _, c := range []struct{ question, want string }{
		{"Years of experience with Go (required)", ""},
		{"Years of experience with Go", ""},
		{"How many years of Go experience do you have?", "7"},
	} {
		got, err := service.Resolve(context.Background(), "u1", Question{Text: c.question}, factSubject())
		if err != nil {
			t.Fatal(err)
		}
		if c.want == "" {
			if got.Source != SourceUnanswered || got.Answer != "" || got.Approved || !got.NeedsReview || got.QuestionKey != "" {
				t.Errorf("%q: answered %q from %s (key %q, approved %v, review %v), want it left unanswered for review",
					c.question, got.Answer, got.Source, got.QuestionKey, got.Approved, got.NeedsReview)
			}
			continue
		}
		if got.Answer != c.want || got.Source != SourceProfile || !got.Approved || got.QuestionKey != KeyYearsExperience {
			t.Errorf("%q: got %q from %s (key %q, approved %v), want the skill's %s years from the profile",
				c.question, got.Answer, got.Source, got.QuestionKey, got.Approved, c.want)
		}
	}
}

// A work authorization or sponsorship question outside the closed templates
// keeps its key and is the user's own: no stored fact and no draft.
func TestAuthorizationQuestionsOutsideTheTemplatesAreLeftToTheUser(t *testing.T) {
	for question, key := range map[string]string{
		"Which best describes your work authorisation?":             KeyAuthorization,
		"Do you require visa sponsorship to work remotely?":         KeySponsorship,
		"Are you authorized to work in the US without sponsorship?": KeySponsorship,
		"Referenzperson Do you need sponsorship?":                   KeySponsorship,
	} {
		bank, provider := &fakeBank{}, &countingProvider{}
		service := &Service{Bank: bank, LLM: llm.New(provider, nil, 0, 0)}
		got, err := service.Resolve(context.Background(), "u1", Question{Text: question}, factSubject())
		if err != nil {
			t.Fatal(err)
		}
		if Classify(question) != key || !OwnAnswerOnly(question, nil) || LosesKey(question) {
			t.Errorf("%q: key %q, own answer only %v, lost its key %v; want %q kept for the user to answer",
				question, Classify(question), OwnAnswerOnly(question, nil), LosesKey(question), key)
		}
		if got.Source != SourceUnanswered || got.Answer != "" || got.Approved || !got.NeedsReview || got.QuestionKey != key || provider.calls != 0 || len(bank.saved) != 0 {
			t.Errorf("%q: answered %q from %s (key %q, approved %v, review %v, %d provider calls, %d saved), want it left unanswered with no draft",
				question, got.Answer, got.Source, got.QuestionKey, got.Approved, got.NeedsReview, provider.calls, len(bank.saved))
		}
	}
}

// A residence or title question holding text that comparing drops gets no
// stored fact, and not the answer saved for the label without that text,
// with or without a provider. A location gate reads its place itself.
func TestDroppedTextOnAResidenceOrTitleQuestionGetsNoFactAndNoOtherAnswer(t *testing.T) {
	for _, c := range []struct{ question, savedFor, key string }{
		{"Country of residence 日本", "Country of residence", KeyCountry},
		{"City of residence <of your employer>", "City of residence", KeyCity},
		{"Location 日本", "Location", KeyLocation},
		{"Current title 日本語", "Current title", KeyCurrentTitle},
		{"Country and timezone \u0662", "Country and timezone", KeyCountryTimezone},
	} {
		if Normalize(c.question) != Normalize(c.savedFor) || Classify(c.savedFor) != c.key || DroppedTextOnly(c.savedFor) {
			t.Fatalf("%q must compare equal to %q, which keeps %q: the row tests nothing", c.question, c.savedFor, c.key)
		}
		if Classify(c.question) != "" || !ReadInPart(c.question) || !DroppedTextOnly(c.question) || !LosesKey(c.question) || TakesSimilar(c.question) || AnswersFromProfile(c.question) {
			t.Errorf("%q: key %q, read in part %v, dropped text only %v; want it unread and taking only its own answer",
				c.question, Classify(c.question), ReadInPart(c.question), DroppedTextOnly(c.question))
		}
		for _, drafting := range []bool{false, true} {
			bank := &fakeBank{entries: []models.AnswerEntry{{ID: "other", QuestionKey: c.key, QuestionText: c.savedFor, QuestionNormalized: Normalize(c.savedFor),
				Answer: "Elsewhere", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "human", Approved: true}}}
			provider := &countingProvider{}
			service := &Service{Bank: bank, LLM: llm.New(nil, nil, 0, 0)}
			if drafting {
				service.LLM = llm.New(provider, nil, 0, 0)
			}
			got, err := service.Resolve(context.Background(), "u1", Question{Text: c.question}, factSubject())
			if err != nil {
				t.Fatal(err)
			}
			if got.Source != SourceUnanswered || got.Answer != "" || got.Approved || got.Reused || got.QuestionKey != "" || provider.calls != 0 || len(bank.saved) != 0 {
				t.Errorf("%q (provider %v): answered %q from %s (key %q, approved %v, %d provider calls, %d saved), want it left unanswered",
					c.question, drafting, got.Answer, got.Source, got.QuestionKey, got.Approved, provider.calls, len(bank.saved))
			}
		}
	}
	// A question narrowed reads in part stays one, whatever text it holds.
	for _, inPart := range []string{"City of residence of your referee 日本", "City of residence of your referee"} {
		if DroppedTextOnly(inPart) || !ReadInPart(inPart) || Classify(inPart) != "" {
			t.Errorf("%q: dropped text only %v, read in part %v, key %q; want it read in part and nothing else",
				inPart, DroppedTextOnly(inPart), ReadInPart(inPart), Classify(inPart))
		}
	}
	if got := Classify("Are you based in Köln?"); got != KeyLocatedIn {
		t.Errorf("Classify(%q) = %q, want the location gate, which reads its place itself", "Are you based in Köln?", got)
	}
}

// A label loses its key only when the fragment rules gave it one: a label
// they never knew was never answered by kind, and stays as it was.
func TestLosesKeyIsTheFragmentKeyTakenAway(t *testing.T) {
	for _, c := range otherLanguageQuestions {
		if key := notDrafted[c.question]; key != "" {
			// The key stays, and the question with it the user's own.
			if LosesKey(c.question) || Classify(c.question) != key || !OwnAnswerOnly(c.question, nil) {
				t.Errorf("%s %q: key %q, own answer only %v, want %q kept for the user to answer", c.language, c.question, Classify(c.question), OwnAnswerOnly(c.question, nil), key)
			}
			continue
		}
		if !LosesKey(c.question) {
			t.Errorf("%s %q: fragment key %q, key %q, want it read as having lost its key", c.language, c.question, looseKey(c.question), Classify(c.question))
		}
	}
	for _, c := range wholeQuestions {
		if LosesKey(c.question) {
			t.Errorf("%q keeps %q and must not be read as having lost its key", c.question, c.key)
		}
	}
	for question, want := range map[string]bool{
		"Remote-Erfahrung (Jahre)":                         true,
		"How many years of remote experience do you have?": true,
		"Why us?":         false,
		"Why this stack?": false,
		"Reused?":         false,
		"":                false,
	} {
		if got := LosesKey(question); got != want {
			t.Errorf("LosesKey(%q) = %v, want %v (fragment key %q, key %q)", question, got, want, looseKey(question), Classify(question))
		}
	}
}
