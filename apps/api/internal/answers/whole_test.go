package answers

import (
	"context"
	"go/scanner"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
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
	{"In which country do you currently work?", KeyCountry, false},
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
	{"Which best describes your work authorisation?", KeyAuthorization, false},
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
	for key := range wholeForms {
		if !covered[key] {
			t.Errorf("no whole question in the table for %q", key)
		}
	}
}

// The whole forms are exactly the keys a stored fact can answer: one missing
// would leave its fragment rule handing the fact out.
func TestEveryKeyAStoredFactAnswersHasAWholeForm(t *testing.T) {
	located, worked := factSubject(), factSubject()
	located.Question = "Are you based in the EU?"
	worked.Question = "Have you previously worked at Northwind?"
	for _, r := range rules {
		_, fromProfile := profileAnswer(r.key, located.Profile)
		_, gate := subjectAnswer(r.key, located)
		_, history := subjectAnswer(r.key, worked)
		factual := fromProfile || gate || history || nameKeys[r.key] || r.key == KeyYearsExperience
		if _, narrowed := wholeForms[r.key]; narrowed != factual {
			t.Errorf("%q: answered by a stored fact %v, has a whole form %v", r.key, factual, narrowed)
		}
	}
	for key, form := range wholeForms {
		if source := form.String(); !strings.HasPrefix(source, "^(?:") || !strings.HasSuffix(source, ")$") {
			t.Errorf("the form for %q is not anchored at both ends: %s", key, source)
		}
	}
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
				if got := Classify(changed); AnswersFromProfile(changed) || wholeForms[got] != nil {
					t.Errorf("Classify(%q) = %q, a key a stored fact answers: %q is not part of the question %q", changed, got, added, c.question)
				}
			}
		}
	}
}

// testLiterals reads every string a test file holds, and the quoted strings
// inside it, so the labels in fixtures written as JSON or HTML count too. A
// file that is not Go is read for its quoted strings alone.
func testLiterals(t *testing.T, patterns ...string) []string {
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
	literals := testLiterals(t, "*_test.go", "../ats/*_test.go", "../sender/*_test.go", "../httpapi/*_test.go",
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
	kept, dropped := 0, 0
	check := func(question string) {
		loose, got := looseKey(question), Classify(question)
		switch {
		case got == loose:
			kept++
		case got == "":
			dropped++
			if _, narrowed := wholeForms[loose]; !narrowed {
				t.Errorf("Classify(%q) dropped %q, which no stored fact answers", question, loose)
			}
		default:
			t.Errorf("Classify(%q) = %q, but the fragment rules give %q", question, got, loose)
		}
	}
	for _, literal := range literals {
		check(literal)
		words := strings.Fields(literal)
		if len(words) == 0 || len(words) > 8 {
			continue
		}
		for i, added := range []string{"email", "remote", "Jahre"} {
			for _, at := range []int{0, (len(words) + i) / 2, len(words)} {
				check(strings.Join(append(append(slices.Clone(words[:at]), added), words[at:]...), " "))
			}
		}
	}
	t.Logf("%d literals: %d questions kept the fragment key, %d lost it", len(literals), kept, dropped)
	if kept == 0 || dropped == 0 {
		t.Fatalf("%d keys kept and %d dropped; both must happen for this to test anything", kept, dropped)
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
	{"Do you require visa sponsorship to work remotely?", KeySponsorship, KeyRemotePreference, ""},
	{"Are you authorized to work in the US without sponsorship?", KeySponsorship, KeyAuthorization, ""},
	{"Email address and phone number", KeyEmail, KeyPhone, ""},
	{"Which country do you live in currently?", KeyLocatedIn, KeyCountry, ""},
	{"LinkedIn profile or personal website", KeyLinkedIn, KeyPortfolio, ""},
	{"Current job title and salary", KeyCurrentTitle, KeySalary, ""},
	{"How many years of experience with Go do you have?", KeyYearsExperience, KeyTechExperience, ""},
	{"Name of your current employer and your notice period", KeyCurrentEmployer, KeyNotice, ""},
	{"When can you start, and what is your notice period?", KeyNotice, KeyStartDate, ""},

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

// A label loses its key only when the fragment rules gave it one: a label
// they never knew was never answered by kind, and stays as it was.
func TestLosesKeyIsTheFragmentKeyTakenAway(t *testing.T) {
	for _, c := range otherLanguageQuestions {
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
