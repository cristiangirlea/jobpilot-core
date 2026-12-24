package answers

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

// placeStatement is an invented statement: it covers one region and says
// nothing about any other place.
const placeStatement = "Authorized to work in Portugal and across the EU, no sponsorship required"

// placeSubject is an invented candidate with every fact filled in, and
// template wording that a question left for review must not fall back to.
func placeSubject() Subject {
	return Subject{
		Profile: models.Profile{
			Name: "Jane Example", GivenName: "Jane", FamilyName: "Example",
			Email: "jane@example.com", Phone: "+351 000 000 000",
			Location: "Lisbon, Portugal", LinkedIn: "https://linkedin.example/in/jane-example",
			Portfolio: "https://jane.example", CurrentTitle: "Senior Backend Engineer",
			YearsExperience: 9, NoticePeriod: "30 days",
			WorkAuthorization: placeStatement,
			SalaryExpectation: 85000, Currency: "EUR",
			Languages: []string{"English", "Portuguese"}, PreferredTimezones: []string{"WET"},
			WorkPreference: []string{"remote"},
			Skills:         []models.Skill{{Name: "Go", Years: 7}, {Name: "Kubernetes", Years: 4}},
			Experiences: []models.WorkExperience{
				{Title: "Senior Backend Engineer", Company: "Harbourline", StartDate: "Jan 2024", Current: true},
				{Title: "Backend Engineer", Company: "Tessera Works", StartDate: "Jan 2020", EndDate: "Dec 2023"},
			},
		},
		Job: models.Job{JobInput: models.JobInput{
			Title: "Senior Backend Engineer", Company: "Acme",
			Description: "Go and Kubernetes services.",
		}},
		Documents: models.Documents{Answers: map[string]string{
			"Tell us about yourself.": "template answer",
			"Work authorization.":     "template authorization wording",
			"Remote work preference.": "template remote wording",
		}},
	}
}

func withoutProvider(bank Bank) *Service {
	return &Service{Bank: bank, LLM: llm.New(nil, nil, 0, 0)}
}

// withProvider is a service whose provider drafts an answer whenever asked.
func withProvider(bank Bank) (*Service, *countingProvider) {
	provider := &countingProvider{}
	return &Service{Bank: bank, LLM: llm.New(provider, nil, 0, 0)}, provider
}

// asked builds the question as a form sends it: a select when it has options.
func asked(text string, options []string) Question {
	if len(options) == 0 {
		return Question{Text: text}
	}
	return Question{Text: text, Kind: "select", Options: options}
}

func resolveOne(t *testing.T, service *Service, question Question, s Subject) Resolution {
	t.Helper()
	resolution, err := service.Resolve(context.Background(), "u1", question, s)
	if err != nil {
		t.Errorf("Resolve(%q): %v", question.Text, err)
	}
	return resolution
}

// leftForReview fails unless the question came back empty for the user to
// answer: nothing from the profile, the bank, a provider or a template.
func leftForReview(t *testing.T, r Resolution, options []string) {
	t.Helper()
	if r.Answer != "" || r.Source != SourceUnanswered || r.Approved || !r.NeedsReview || r.Reused || r.EntryID != "" {
		t.Errorf("%q (options %v): want it left unanswered for review, got %q from %q (approved %v, needs review %v, entry %q)",
			r.Question, options, r.Answer, r.Source, r.Approved, r.NeedsReview, r.EntryID)
	}
}

// placeQuestions each name a country or a region, in the ways forms do: a
// name, an abbreviation, a demonym, a list, a place no list holds, a place in
// another script.
var placeQuestions = []string{
	"Are you legally authorized to work in the United States?",
	"Do you have the right to work in the UK?",
	"Are you authorized to work in Peru?",
	"ARE YOU AUTHORIZED TO WORK IN CANADA?",
	"Are you authorized to work in Germany, Peru and Spain?",
	"Do you have US work authorization?",
	"Do you hold a Canadian work permit?",
	"Will you require visa sponsorship to work in the U.S.?",
	"Are you eligible to work in the EU without sponsorship?",
	"Are you authorized to work in Bosnia and Herzegovina?",
	// The very region the statement names: the statement is never read for places.
	"Are you authorized to work in the EU?",
	"Will you now or in the future require sponsorship to work in Germany?",
	"Are you authorised to work in Türkiye?",
	"Are you authorized to work in 日本?",
	"Are you authorized to work in <b>Canada</b>?",
	"Do you have the right to work in IE/UK?",
	"Do you need a visa to work in Singapore?",
}

func isAuthorizationKey(key string) bool { return key == KeyAuthorization || key == KeySponsorship }

func TestAuthorizationQuestionsNamingAPlaceAreLeftForReview(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, text := range placeQuestions {
		for _, options := range [][]string{nil, yesNo} {
			r := resolveOne(t, service, asked(text, options), placeSubject())
			if !isAuthorizationKey(r.QuestionKey) {
				t.Errorf("%q classified as %q, want an authorization or sponsorship question", text, r.QuestionKey)
			}
			leftForReview(t, r, options)
		}
	}
}

// A negation or an exception turns the question round or sets a place apart:
// the stored yes or no could then say the opposite of what the candidate means.
func TestNegatedOrExceptedAuthorizationQuestionsAreLeftForReview(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, text := range []string{
		"Are you eligible to work without sponsorship?",
		"Do you have the right to work without visa sponsorship?",
		"Are you currently not authorized to work in your country of residence?",
		"Are you authorized to work outside your country of residence?",
		"Are you authorized to work in a country other than your country of residence?",
		"Are you authorized to work in any of the following countries?",
		"Are you authorized to work in one of the countries listed above?",
		"Will you require sponsorship unless you work from your home country?",
	} {
		for _, options := range [][]string{nil, yesNo} {
			r := resolveOne(t, service, asked(text, options), placeSubject())
			if !isAuthorizationKey(r.QuestionKey) {
				t.Errorf("%q classified as %q, want an authorization or sponsorship question", text, r.QuestionKey)
			}
			leftForReview(t, r, options)
		}
	}
}

// genericAuthorization name no place: the country is the job's or the
// candidate's own, whichever it is.
var genericAuthorization = []struct{ question, want string }{
	{"Are you legally authorized to work in the country where this job is based?", "Yes"},
	{"Are you authorized to work in your country of residence?", "Yes"},
	{"Work authorization", "Yes"},
	{"Will you in the future require visa sponsorship?", "No"},
	{"Are you currently eligible to work in your country of residence?", "Yes"},
	{"Are you authorized to work lawfully in the country to which you are applying?", "Yes"},
	{"Are you legally authorised to work full-time in the country where this job is based?", "Yes"},
	{"Will you in the future require sponsorship for a visa to remain in your current location?", "No"},
	{"Do you now require visa sponsorship to continue working in your country?", "No"},
	{"Are you authorized to work here?", "Yes"},
	{"Do you need visa sponsorship?", "No"},
	{"Do you have the right to work?", "Yes"},
}

func TestAuthorizationQuestionsNamingNoPlaceAreAnsweredFromTheStatement(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, c := range genericAuthorization {
		for _, options := range [][]string{nil, yesNo} {
			r := resolveOne(t, service, asked(c.question, options), placeSubject())
			if r.Answer != c.want || r.Source != SourceProfile || !r.Approved || r.NeedsReview {
				t.Errorf("%q (options %v): want %q approved from the profile, got %q from %q (approved %v, needs review %v)",
					c.question, options, c.want, r.Answer, r.Source, r.Approved, r.NeedsReview)
			}
		}
	}
}

// A form can name the place in its options instead of in the question.
func TestOptionsNamingAPlaceLeaveAGenericQuestionForReview(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, c := range []struct {
		question string
		options  []string
	}{
		{"Are you legally authorized to work in the country where this job is based?", []string{"Yes - US citizen", "No"}},
		{"Are you authorized to work here?", []string{"Yes", "No", "Only in Canada"}},
		{"Will you now or in the future require visa sponsorship?", []string{"No", "Yes, EU Blue Card"}},
		{"Will you now or in the future require visa sponsorship?", []string{"No", "Yes, Netherlands Highly Skilled Migrant Visa", "Yes, EU Blue Card"}},
		// Options that word the yes and the no differently say more than them.
		{"Are you legally authorized to work in the country where this job is based?", []string{"Yes, I am authorized to work", "No, I am not"}},
		{"Do you need visa sponsorship?", []string{"No, I will not require sponsorship", "Yes, I will require sponsorship"}},
		{"Will you now or in the future require sponsorship for a visa?", []string{"No", "Yes, I will require sponsorship"}},
	} {
		leftForReview(t, resolveOne(t, service, asked(c.question, c.options), placeSubject()), c.options)
	}

	// The bare yes and no, in any case and order, name nothing.
	for _, c := range []struct {
		question string
		options  []string
		want     string
	}{
		{"Are you legally authorized to work in the country where this job is based?", []string{"no", "yes"}, "yes"},
		{"Do you need visa sponsorship?", []string{"No", "Yes"}, "No"},
		{"Are you authorized to work?", []string{"YES", "NO"}, "YES"},
	} {
		r := resolveOne(t, service, asked(c.question, c.options), placeSubject())
		if r.Answer != c.want || r.Source != SourceProfile || !r.Approved || r.NeedsReview {
			t.Errorf("%q (options %v): want %q approved from the profile, got %q from %q (approved %v)",
				c.question, c.options, c.want, r.Answer, r.Source, r.Approved)
		}
	}
}

// What the user approved for one place question is their answer to that
// question, whatever the profile says, and to no other.
func TestOwnApprovedAnswerToAPlaceQuestionIsReusedForThatQuestionOnly(t *testing.T) {
	const unitedStates = "Are you authorized to work in the United States?"
	const germany = "Will you require visa sponsorship to work in Germany?"
	own := func(scope string) []models.AnswerEntry {
		return []models.AnswerEntry{
			{ID: "us", QuestionKey: KeyAuthorization, QuestionText: unitedStates, QuestionNormalized: Normalize(unitedStates),
				Answer: "No", RoleFamily: "backend", Scope: scope, Technologies: []string{"go", "kubernetes"}, Approved: true},
			{ID: "de", QuestionKey: KeySponsorship, QuestionText: germany, QuestionNormalized: Normalize(germany),
				Answer: "Yes", RoleFamily: "backend", Scope: scope, Technologies: []string{"go", "kubernetes"}, Approved: true},
		}
	}
	for _, statement := range []string{placeStatement, ""} {
		for _, scope := range []string{models.AnswerScopeRoleFamily, models.AnswerScopeGlobal} {
			bank := &fakeBank{entries: own(scope)}
			service := withoutProvider(bank)
			s := placeSubject()
			s.Profile.WorkAuthorization = statement

			for _, c := range []struct{ question, id, want string }{
				{unitedStates, "us", "No"},
				{"  are you AUTHORIZED to work in the  United States? ", "us", "No"},
				{germany, "de", "Yes"},
			} {
				r := resolveOne(t, service, asked(c.question, yesNo), s)
				if r.Answer != c.want || r.Source != SourceBank || !r.Approved || r.NeedsReview || r.EntryID != c.id || !r.Reused {
					t.Errorf("statement %q, scope %q, %q: want the user's own %q from the bank, got %q from %q (approved %v, entry %q)",
						statement, scope, c.question, c.want, r.Answer, r.Source, r.Approved, r.EntryID)
				}
			}
			if len(bank.touched) != 3 {
				t.Errorf("statement %q, scope %q: want the three reuses recorded, got %v", statement, scope, bank.touched)
			}

			// The same kind of question about another country is another
			// question, and so is the same one with other text around it.
			for _, question := range []string{
				"Are you authorized to work in the United States? (required)",
				"Are you authorized to work in Canada?",
				"Are you authorized to work in the United Kingdom?",
				"Will you require visa sponsorship to work in the U.S.?",
			} {
				for _, options := range [][]string{nil, yesNo} {
					leftForReview(t, resolveOne(t, service, asked(question, options), s), options)
				}
			}
			if len(bank.touched) != 3 || len(bank.saved) != 0 {
				t.Errorf("statement %q, scope %q: another country's question touched or saved an answer: touched %v, saved %v",
					statement, scope, bank.touched, bank.saved)
			}
		}
	}
}

func TestUnusableOwnAnswerLeavesAPlaceQuestionForReview(t *testing.T) {
	const question = "Are you authorized to work in the United States?"
	entry := models.AnswerEntry{ID: "us", QuestionKey: KeyAuthorization, QuestionText: question,
		QuestionNormalized: Normalize(question), Answer: "Yes", RoleFamily: "backend", Approved: true}

	draft := entry
	draft.Approved = false
	bank := &fakeBank{entries: []models.AnswerEntry{draft}}
	leftForReview(t, resolveOne(t, withoutProvider(bank), asked(question, yesNo), placeSubject()), yesNo)

	// Approved, but no option of this form takes it.
	unfit := entry
	unfit.Answer = "Only with a permit"
	bank = &fakeBank{entries: []models.AnswerEntry{unfit}}
	leftForReview(t, resolveOne(t, withoutProvider(bank), asked(question, yesNo), placeSubject()), yesNo)
	if len(bank.touched) != 0 || len(bank.saved) != 0 {
		t.Errorf("an answer that was not used was touched or saved: touched %v, saved %v", bank.touched, bank.saved)
	}
}

func TestPlaceQuestionWithNoStatementIsLeftForReview(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	s := placeSubject()
	s.Profile.WorkAuthorization = ""
	for _, text := range placeQuestions {
		for _, options := range [][]string{nil, yesNo} {
			leftForReview(t, resolveOne(t, service, asked(text, options), s), options)
		}
	}
	// A question naming no place has nothing to answer it either, as before.
	for _, c := range genericAuthorization {
		r := resolveOne(t, service, asked(c.question, yesNo), s)
		if r.Source == SourceProfile || r.Approved || !r.NeedsReview {
			t.Errorf("%q with no statement: got %q from %q (approved %v)", c.question, r.Answer, r.Source, r.Approved)
		}
	}
}

// A question left for the user is not drafted for them either: no provider
// call, nothing saved to the bank, and the same result every time.
func TestPlaceQuestionCostsNothingAndResolvesTheSameTwice(t *testing.T) {
	for _, statement := range []string{placeStatement, ""} {
		provider := &countingProvider{}
		bank := &fakeBank{}
		service := &Service{Bank: bank, LLM: llm.New(provider, nil, 0, 0)}
		s := placeSubject()
		s.Profile.WorkAuthorization = statement
		for _, text := range placeQuestions {
			for _, options := range [][]string{nil, yesNo} {
				first := resolveOne(t, service, asked(text, options), s)
				second := resolveOne(t, service, asked(text, options), s)
				leftForReview(t, first, options)
				if !reflect.DeepEqual(first, second) {
					t.Errorf("statement %q, %q: resolved differently the second time:\n%+v\n%+v", statement, text, first, second)
				}
			}
		}
		if provider.calls != 0 {
			t.Errorf("statement %q: a provider was asked %d times about questions left for the user", statement, provider.calls)
		}
		if len(bank.saved) != 0 || len(bank.touched) != 0 {
			t.Errorf("statement %q: the bank was written to: saved %v, touched %v", statement, bank.saved, bank.touched)
		}
	}
}

// brokenBank cannot look up an exact answer, but still lists similar ones.
type brokenBank struct{ fakeBank }

func (b *brokenBank) FindAnswer(context.Context, string, string, string, string) (models.AnswerEntry, bool, error) {
	return models.AnswerEntry{}, false, errors.New("bank unavailable")
}

func TestBankErrorLeavesAPlaceQuestionForReview(t *testing.T) {
	const question = "Are you authorized to work in the United States?"
	bank := &brokenBank{fakeBank{entries: []models.AnswerEntry{{ID: "us", QuestionKey: KeyAuthorization,
		QuestionText: question, QuestionNormalized: Normalize(question), Answer: "Yes", RoleFamily: "backend", Approved: true}}}}
	provider := &countingProvider{}
	service := &Service{Bank: bank, LLM: llm.New(provider, nil, 0, 0)}
	for _, options := range [][]string{nil, yesNo} {
		leftForReview(t, resolveOne(t, service, asked(question, options), placeSubject()), options)
	}
	if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 0 {
		t.Errorf("provider calls %d, saved %v, touched %v; want none", provider.calls, bank.saved, bank.touched)
	}
}

// lockedBank is a fakeBank several goroutines may share.
type lockedBank struct {
	mu   sync.Mutex
	bank fakeBank
}

func (l *lockedBank) FindAnswer(ctx context.Context, userID, normalized, roleFamily, jobID string) (models.AnswerEntry, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bank.FindAnswer(ctx, userID, normalized, roleFamily, jobID)
}

func (l *lockedBank) ApprovedAnswers(ctx context.Context, userID, normalized, roleFamily, jobID string) ([]models.AnswerEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bank.ApprovedAnswers(ctx, userID, normalized, roleFamily, jobID)
}

func (l *lockedBank) CandidateAnswers(ctx context.Context, userID, questionKey, roleFamily, jobID string, limit int) ([]models.AnswerEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bank.CandidateAnswers(ctx, userID, questionKey, roleFamily, jobID, limit)
}

func (l *lockedBank) SaveDraftAnswer(ctx context.Context, userID string, entry models.AnswerEntry) (models.AnswerEntry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bank.SaveDraftAnswer(ctx, userID, entry)
}

func (l *lockedBank) TouchAnswer(ctx context.Context, userID, id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.bank.TouchAnswer(ctx, userID, id)
}

type atomicProvider struct{ calls atomic.Int64 }

func (a *atomicProvider) Name() string  { return "atomic" }
func (a *atomicProvider) Model() string { return "test" }
func (a *atomicProvider) Complete(context.Context, llm.Request) (string, error) {
	a.calls.Add(1)
	return "generated answer", nil
}

// One service answers many forms at once: each question is gated on its own
// words, whatever its neighbours are.
func TestConcurrentResolvesGateEachQuestionOnItsOwn(t *testing.T) {
	const own = "Are you authorized to work in the United States?"
	bank := &lockedBank{bank: fakeBank{entries: []models.AnswerEntry{{ID: "us", QuestionKey: KeyAuthorization,
		QuestionText: own, QuestionNormalized: Normalize(own), Answer: "No", RoleFamily: "backend", Approved: true}}}}
	provider := &atomicProvider{}
	service := &Service{Bank: bank, LLM: llm.New(provider, nil, 0, 0)}
	s := placeSubject()

	const workers, rounds = 16, 10
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range rounds {
				// One round of failures says it all.
				if t.Failed() {
					return
				}
				for _, text := range placeQuestions {
					leftForReview(t, resolveOne(t, service, asked(text, yesNo), s), yesNo)
				}
				for _, c := range genericAuthorization {
					if r := resolveOne(t, service, asked(c.question, yesNo), s); r.Answer != c.want || r.Source != SourceProfile || !r.Approved {
						t.Errorf("%q: want %q approved from the profile, got %q from %q", c.question, c.want, r.Answer, r.Source)
					}
				}
				if r := resolveOne(t, service, asked(own, yesNo), s); r.Answer != "No" || r.Source != SourceBank || r.EntryID != "us" {
					t.Errorf("%q: want the user's own No from the bank, got %q from %q", own, r.Answer, r.Source)
				}
			}
		})
	}
	wg.Wait()

	if calls := provider.calls.Load(); calls != 0 {
		t.Errorf("a provider was asked %d times", calls)
	}
	if len(bank.bank.saved) != 0 || len(bank.bank.touched) != workers*rounds {
		t.Errorf("saved %d and touched %d answers, want 0 and %d", len(bank.bank.saved), len(bank.bank.touched), workers*rounds)
	}
}

func isResidenceKey(key string) bool {
	switch key {
	case KeyCountry, KeyCity, KeyLocation, KeyCountryTimezone, KeyLocatedIn:
		return true
	}
	return false
}

func TestCitizenshipIsNeitherAuthorizationNorResidence(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	countries := []string{"Germany", "Portugal", "Spain"}
	for _, text := range []string{
		"What is your citizenship status?",
		"Citizenship status",
		"Citizenship",
		"Country of citizenship",
		"What country are you a citizen of?",
		"Which country are you a citizen of?",
		"What is your country of citizenship?",
	} {
		if key := Classify(text); isAuthorizationKey(key) || isResidenceKey(key) {
			t.Errorf("Classify(%q) = %q; a citizenship is neither an authorization nor where the candidate lives", text, key)
		}
		for _, options := range [][]string{nil, yesNo, countries} {
			leftForReview(t, resolveOne(t, service, asked(text, options), placeSubject()), options)
		}
	}
}

// The stored location says where the candidate lives. It does not say where
// they studied, were born, hold a passport, worked before or work now.
func TestCountryCityAndLocationQuestionsAboutSomethingElseAreLeftForReview(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	countries := []string{"Germany", "Portugal", "Spain"}
	for _, c := range []struct {
		question string
		options  []string
	}{
		{"Which country did you get your degree in?", countries},
		{"Country of citizenship", countries},
		{"What country are you a citizen of?", countries},
		{"Country of origin", countries},
		{"Country of birth", countries},
		{"Country of employment", countries},
		{"Location of previous employer", nil},
		{"Which city did you study in?", nil},
		{"What city is your university in?", nil},
		{"City of birth", nil},
		{"What country and time zone was your previous employer based in?", nil},
		{"Country and time zone of your manager", nil},
		{"What time zone are you in?", nil},
		{"Which time zone did you work in at your last job?", nil},
		{"Are you working in Berlin?", yesNo},
		{"Do you work in Portugal?", yesNo},
		{"Are you currently working from Portugal?", yesNo},
		{"In which country do you currently work?", countries},
		{"What is your citizenship status?", nil},
		{"Which country was your last employer based in?", countries},
		{"What country do you hold a passport from?", countries},
		// A residence wording with something before or after it asks more.
		{"Previous country of residence", countries},
		{"Country of residence of your current employer", countries},
		{"Which country do you live in and which country are you a citizen of?", nil},
		{"Country where you are located and country where you studied", nil},
		{"City of residence of your referee", nil},
		{"Which city are you based in and which office would you join?", nil},
		{"Where are you based and where is your employer based?", nil},
		{"Location of the office you are applying to", nil},
		{"Why are you based in Portugal?", nil},
		{"Since when do you live in Portugal?", nil},
		{"Previous city of residence", nil},
		{"Previous country and time zone", nil},
		{"Since when and where are you based?", nil},
	} {
		for _, options := range [][]string{nil, c.options} {
			leftForReview(t, resolveOne(t, service, asked(c.question, options), placeSubject()), options)
		}
	}
}

func TestResidenceQuestionsAreAnsweredFromTheStoredLocation(t *testing.T) {
	const home = "Lisbon, Portugal"
	service := withoutProvider(&fakeBank{})
	countries := []string{"Germany", "Portugal", "Spain"}
	for _, c := range []struct {
		question string
		options  []string
		key      string
		want     string
	}{
		{"Country", nil, KeyLocation, home},
		{"Your country", nil, KeyLocation, home},
		{"Current country", nil, KeyLocation, home},
		{"City", nil, KeyLocation, home},
		{"Current city", nil, KeyLocation, home},
		{"Location", nil, KeyLocation, home},
		{"Current location", nil, KeyLocation, home},
		{"City and country", nil, KeyLocation, home},
		{"City, Country", nil, KeyLocation, home},
		{"Location (City, State/Province)", nil, KeyLocation, home},
		{"Current location (city, country)", nil, KeyLocation, home},
		{"Where are you based?", nil, KeyLocation, home},
		{"Where are you located?", nil, KeyLocation, home},
		{"Where do you live?", nil, KeyLocation, home},
		{"Country of residence", countries, KeyCountry, "Portugal"},
		{"What is your current country of residence?", countries, KeyCountry, "Portugal"},
		{"Which country do you live in?", countries, KeyCountry, "Portugal"},
		{"What country are you based in?", countries, KeyCountry, "Portugal"},
		{"In which country do you currently reside?", countries, KeyCountry, "Portugal"},
		{"Please choose the country in which you are located.", countries, KeyCountry, "Portugal"},
		{"Country where you are based", nil, KeyCountry, "Portugal"},
		{"City of residence", nil, KeyCity, "Lisbon"},
		{"Which city do you live in?", nil, KeyCity, "Lisbon"},
		{"What city are you based in?", nil, KeyCity, "Lisbon"},
		{"What is your current country and time zone?", nil, KeyCountryTimezone, "Portugal (WET)"},
		{"Country and time zone", nil, KeyCountryTimezone, "Portugal (WET)"},
		{"What country and time zone are you based in?", nil, KeyCountryTimezone, "Portugal (WET)"},
		{"Are you located in Germany?", yesNo, KeyLocatedIn, "No"},
		{"Are you based in Germany, Spain, Sweden, Ireland or the UK?", yesNo, KeyLocatedIn, "No"},
		{"Do you live in Portugal?", yesNo, KeyLocatedIn, "Yes"},
		{"Are you based in the EU?", yesNo, KeyLocatedIn, "Yes"},
		{"Are you currently residing in Portugal?", yesNo, KeyLocatedIn, "Yes"},
	} {
		r := resolveOne(t, service, asked(c.question, c.options), placeSubject())
		if r.QuestionKey != c.key || r.Answer != c.want || r.Source != SourceProfile || !r.Approved || r.NeedsReview {
			t.Errorf("%q: want %q as %q approved from the profile, got %q as %q from %q (approved %v)",
				c.question, c.want, c.key, r.Answer, r.QuestionKey, r.Source, r.Approved)
		}
	}
}

// "Are you based in Portugal and authorized to work in the US?" asks two
// things, and where the candidate lives answers only one of them.
func TestLocationGateThatAlsoAsksAboutAuthorizationIsLeftForReview(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, text := range []string{
		"Are you based in Portugal and authorized to work in the US?",
		"Are you located in Portugal and do you require visa sponsorship?",
		"Do you live in the EU and have the right to work in the UK?",
	} {
		for _, options := range [][]string{nil, yesNo} {
			leftForReview(t, resolveOne(t, service, asked(text, options), placeSubject()), options)
		}
	}
}

// A country code, a flag or a word in capitals may be the place, in the
// question or in an option.
func TestCodesSymbolsAndCapitalsLeaveAnAuthorizationQuestionForReview(t *testing.T) {
	bank := &fakeBank{}
	service, provider := withProvider(bank)
	for _, c := range []struct {
		question string
		options  []string
	}{
		{"WORK AUTHORIZATION (CAN)", nil},
		{"WORK AUTHORIZATION (CAN)", yesNo},
		{"work authorization (can)", yesNo},
		{"Are you authorized to work in 🇨🇦?", nil},
		{"Are you authorized to work in 🇨🇦?", yesNo},
		{"Which country are you authorized to work in?", nil},
		{"ARE YOU ELIGIBLE TO WORK HERE?", yesNo},
		{"Are you authorized to work?", []string{"YES, IN IT", "NO"}},
		{"Are you authorized to work?", []string{"Yes, in it", "No"}},
		{"Are you authorized to work?", []string{"YES", "NO", "IT"}},
		{"Are you authorized to work?", []string{"Yes 🇨🇦", "No"}},
		{"Are you authorized to work?", []string{"Yes, I am", "No, I am not"}},
	} {
		r := resolveOne(t, service, asked(c.question, c.options), placeSubject())
		if !isAuthorizationKey(r.QuestionKey) {
			t.Errorf("%q classified as %q, want an authorization question", c.question, r.QuestionKey)
		}
		leftForReview(t, r, c.options)
	}
	if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 0 {
		t.Errorf("provider calls %d, saved %v, touched %v; want none", provider.calls, bank.saved, bank.touched)
	}
}

func ownAnswer(id, question, answer string) models.AnswerEntry {
	return models.AnswerEntry{ID: id, QuestionKey: Classify(question), QuestionText: question, QuestionNormalized: Normalize(question),
		Answer: answer, RoleFamily: "backend", Technologies: []string{"go", "kubernetes"}, Approved: true}
}

// Two questions can differ only in what the comparison drops: a place in
// another script, or inside angle brackets.
func TestOwnApprovedAnswerIsNotCarriedToAPlaceTheComparisonDrops(t *testing.T) {
	for _, c := range []struct {
		approved string
		same     []string
		others   []string
	}{
		{"Are you authorized to work in 日本?",
			[]string{"Are you authorized to work in 日本?", "ARE YOU AUTHORIZED TO WORK IN 日本?", "Are you  authorized to work in 日本?"},
			[]string{"Are you authorized to work in 中国?", "Are you authorized to work in?", "Are you authorized to work in 日本国?", "Are you authorized to work in 本日?",
				"are you authorized to work in 日本", "Are you authorized to work in 日本? (required)"}},
		{"Are you authorized to work in <Canada>?",
			[]string{"Are you authorized to work in <Canada>?", "Are you authorized to work in <CANADA>?"},
			[]string{"Are you authorized to work in <Peru>?", "Are you authorized to work in?"}},
		{"Are you authorized to work in Türkiye?",
			[]string{"Are you authorized to work in Türkiye?", "Are you authorized to work in TÜRKIYE?"},
			[]string{"Are you authorized to work in Tørkiye?"}},
	} {
		bank := &fakeBank{entries: []models.AnswerEntry{ownAnswer("own", c.approved, "Yes")}}
		service, provider := withProvider(bank)
		for _, question := range c.same {
			r := resolveOne(t, service, asked(question, yesNo), placeSubject())
			if r.Answer != "Yes" || r.Source != SourceBank || !r.Approved || r.EntryID != "own" {
				t.Errorf("approved for %q, asked %q: want the user's own Yes from the bank, got %q from %q", c.approved, question, r.Answer, r.Source)
			}
		}
		touched := len(bank.touched)
		for _, question := range c.others {
			for _, options := range [][]string{nil, yesNo} {
				leftForReview(t, resolveOne(t, service, asked(question, options), placeSubject()), options)
			}
		}
		if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != touched || touched != len(c.same) {
			t.Errorf("approved for %q: provider calls %d, saved %v, touched %v", c.approved, provider.calls, bank.saved, bank.touched)
		}
	}
}

// An approved "Yes" is not the option "Yes - US citizen": the option says more
// than the user approved.
func TestOwnApprovedAnswerIsNotFittedOntoAnOptionThatSaysMore(t *testing.T) {
	const question = "Are you authorized to work?"
	citizen := []string{"Yes - US citizen", "No"}
	for _, c := range []struct {
		approved string
		options  []string
		want     string
	}{
		{"Yes", citizen, ""},
		{"yes", []string{"Yes, Blue Card holder", "No"}, ""},
		{"No", []string{"Yes", "No, I would need a Blue Card"}, ""},
		// The option itself, whatever its case and spacing.
		{"Yes - US citizen", citizen, "Yes - US citizen"},
		{" yes -  us CITIZEN ", citizen, "Yes - US citizen"},
		{"No", citizen, "No"},
	} {
		bank := &fakeBank{entries: []models.AnswerEntry{ownAnswer("own", question, c.approved)}}
		service, provider := withProvider(bank)
		r := resolveOne(t, service, asked(question, c.options), placeSubject())
		if c.want == "" {
			leftForReview(t, r, c.options)
			if len(bank.touched) != 0 {
				t.Errorf("approved %q, options %q: an answer that was not used was touched", c.approved, c.options)
			}
		} else if r.Answer != c.want || r.Source != SourceBank || !r.Approved || r.EntryID != "own" {
			t.Errorf("approved %q, options %q: want %q from the bank, got %q from %q", c.approved, c.options, c.want, r.Answer, r.Source)
		}
		if provider.calls != 0 || len(bank.saved) != 0 {
			t.Errorf("approved %q, options %q: provider calls %d, saved %v", c.approved, c.options, provider.calls, bank.saved)
		}
	}
}

// An authorization question is the user's whichever rule reads it first, and
// whatever else it asks.
func TestAuthorizationInsideAnotherQuestionIsLeftForReview(t *testing.T) {
	bank := &fakeBank{}
	service, provider := withProvider(bank)
	for _, text := range []string{
		"Are you authorized to work in Canada in your current role?",
		"Are you legally allowed to work remotely in Canada?",
		"Are you allowed to work in Canada?",
		"Are you entitled to work in Canada?",
		"What is your notice period and are you authorized to work in Canada?",
		"What is your notice period, and are you authorized to work?",
		"What are your salary expectations, and will you require sponsorship?",
		"Current employer, and whether you need a work permit",
		"Do you live in the country where this job is based and are you authorized to work?",
		"Are you based in Portugal and legally allowed to work in the US?",
	} {
		for _, options := range [][]string{nil, yesNo} {
			leftForReview(t, resolveOne(t, service, asked(text, options), placeSubject()), options)
		}
	}
	if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 0 {
		t.Errorf("provider calls %d, saved %v, touched %v; want none", provider.calls, bank.saved, bank.touched)
	}

	// "Allowed" and "entitled" ask what "authorized" asks, in a wording no
	// rule reads: the user's own, where the same question with "authorized" is answered.
	for _, text := range []string{"Are you legally allowed to work in the country where this job is based?", "Are you entitled to work here?"} {
		r := resolveOne(t, service, asked(text, yesNo), placeSubject())
		if isAuthorizationKey(r.QuestionKey) {
			t.Errorf("%q classified as %q; no rule reads the wording", text, r.QuestionKey)
		}
		leftForReview(t, r, yesNo)
	}
	for _, text := range []string{"Are you legally authorized to work in the country where this job is based?", "Are you authorized to work here?"} {
		r := resolveOne(t, service, asked(text, yesNo), placeSubject())
		if r.QuestionKey != KeyAuthorization || r.Answer != "Yes" || r.Source != SourceProfile || !r.Approved {
			t.Errorf("%q: want Yes as an authorization question from the profile, got %q as %q from %q", text, r.Answer, r.QuestionKey, r.Source)
		}
	}
	if provider.calls != 0 {
		t.Errorf("the provider was asked %d times", provider.calls)
	}
}

// The stored title answers a label or a question asking for it, and nothing
// that only mentions the current role.
func TestCurrentTitleAnswersOnlyAQuestionAskingForIt(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, text := range []string{
		"Current title", "Current job title", "Current role", "Your present job title", "Current Title (optional)",
	} {
		r := resolveOne(t, service, asked(text, nil), placeSubject())
		if r.QuestionKey != KeyCurrentTitle || r.Answer != "Senior Backend Engineer" || r.Source != SourceProfile || !r.Approved {
			t.Errorf("%q: want the stored title from the profile, got %q as %q from %q", text, r.Answer, r.QuestionKey, r.Source)
		}
	}
	for _, text := range []string{
		"Are you working in Berlin in your current role?",
		"Why are you leaving your current role?",
		"How long have you been in your current role?",
		"Describe a typical week in your current role",
		"Current title of your manager",
		"Is your present job title a senior one?",
		"What would your manager say about you in your current role?",
		// Wordings for the title that the title rule does not read.
		"Current position", "What is your current job title?", "What's your current title?",
	} {
		r := resolveOne(t, service, asked(text, nil), placeSubject())
		if r.QuestionKey == KeyCurrentTitle {
			t.Errorf("%q classified as the current title", text)
		}
		leftForReview(t, r, nil)
	}
}

// A location gate is answered only when everything after "based in" is a
// list of places: anything else there is a second question.
func TestLocationGateAskingMoreThanAPlaceListIsLeftForReview(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, text := range []string{
		"Are you based in Portugal and a US citizen?",
		"Are you based in Portugal or willing to relocate?",
		"Are you located in Germany or a US citizen?",
		"Are you living in Portugal at the moment?",
		"Are you based in Germany at the moment?",
		"Do you live in Lisbon with a valid residence card?",
		"Are you based in Germany? (optional)",
		"Are you based in Germany?*",
		"Are you based in one of these countries?",
		// However it is written, a city this file does not know.
		"ARE YOU BASED IN BANGALORE?",
		"Are You Based In Bangalore?",
		"Are You Based In Portugal And Willing To Relocate?",
		"are you based in bangalore?",
		"Are you based in Portugal or 2 hours away?",
		// A place this file does not know may hold the candidate.
		"Are you based in Germany or the Nordics?",
		"Are you located in Latin America?",
		"Are you based in Lisbon or the Nordics?",
		"Are you currently located in Bangalore?",
		"Are you based in Rio de Janeiro?",
		"Are you based in New York City or Porto?",
	} {
		for _, options := range [][]string{nil, yesNo} {
			r := resolveOne(t, service, asked(text, options), placeSubject())
			if r.QuestionKey != KeyLocatedIn {
				t.Errorf("%q classified as %q, want a location gate", text, r.QuestionKey)
			}
			leftForReview(t, r, options)
		}
	}

	for _, c := range []struct{ question, want string }{
		{"Are you based in Lisbon?", "Yes"},
		{"Do you live in Portugal?", "Yes"},
		{"ARE YOU BASED IN PORTUGAL?", "Yes"},
		{"Are You Based In The EU?", "Yes"},
		{"are you based in europe?", "Yes"},
		{"Are you located in the Lisbon area?", "Yes"},
		{"Are you based in Germany, Portugal or Spain?", "Yes"},
		{"ARE YOU BASED IN LISBON?", "Yes"},
		{"are you based in lisbon?", "Yes"},
		{"Are you based in the Republic of Ireland?", "No"},
		{"Are you based in Germany, Spain, Sweden, Ireland or the UK?", "No"},
		{"ARE YOU LOCATED IN GERMANY OR THE UK?", "No"},
		{"Are you residing in North America?", "No"},
	} {
		r := resolveOne(t, service, asked(c.question, yesNo), placeSubject())
		if r.QuestionKey != KeyLocatedIn || r.Answer != c.want || r.Source != SourceProfile || !r.Approved || r.NeedsReview {
			t.Errorf("%q: want %q approved from the profile, got %q as %q from %q", c.question, c.want, r.Answer, r.QuestionKey, r.Source)
		}
	}
}

// Wordings of "where do you live" that a whole-question rule must still read.
func TestMoreResidenceWordingsAreAnsweredFromTheStoredLocation(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	countries := []string{"Germany", "Portugal", "Spain"}
	for _, c := range []struct {
		question string
		options  []string
		key      string
		want     string
	}{
		{"Which country are you currently in?", countries, KeyCountry, "Portugal"},
		{"What country are you in?", countries, KeyCountry, "Portugal"},
		{"What country are you in?", nil, KeyCountry, "Portugal"},
		{"Country of residence (select one)", countries, KeyCountry, "Portugal"},
		{"Where are you based? (City, Country)", nil, KeyLocation, "Lisbon, Portugal"},
		{"Where do you live (city and country)?", nil, KeyLocation, "Lisbon, Portugal"},
	} {
		r := resolveOne(t, service, asked(c.question, c.options), placeSubject())
		if r.QuestionKey != c.key || r.Answer != c.want || r.Source != SourceProfile || !r.Approved || r.NeedsReview {
			t.Errorf("%q: want %q as %q approved from the profile, got %q as %q from %q",
				c.question, c.want, c.key, r.Answer, r.QuestionKey, r.Source)
		}
	}
	for _, c := range []struct {
		question string
		options  []string
	}{
		{"Which country are you currently working in?", countries},
		{"If you move for this job, what country are you in?", countries},
		{"What country are you in for work?", countries},
		{"What country were you in before?", countries},
		{"Which country are you a citizen of and currently in?", countries},
		{"Where are you based and where did you study? (City, Country)", nil},
		{"Where did you study? (City, Country)", nil},
		{"Where were you based before? (City, Country)", nil},
		{"Country of residence of your employer (select one)", countries},
		{"Previous country of residence (select one)", countries},
	} {
		for _, options := range [][]string{nil, c.options} {
			leftForReview(t, resolveOne(t, service, asked(c.question, options), placeSubject()), options)
		}
	}
}

// A location gate takes no answer approved for another place: every gate is
// the same kind of question, whatever place it names.
func TestLocationGateTakesNoSimilarAnswer(t *testing.T) {
	const lisbon = "Are you based in Lisbon?"
	approved := models.AnswerEntry{ID: "lisbon", QuestionKey: KeyLocatedIn, QuestionText: lisbon, QuestionNormalized: Normalize(lisbon),
		Answer: "Yes", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Technologies: []string{"go", "kubernetes"}, Approved: true}
	for _, question := range []string{
		"Are you based in Bangalore?",
		"Are you currently located in Greater Lisbon?",
		"Do you live in Lisboa?",
		"Are you based in Lisbon or the Nordics?",
		"Are you based in Paris, France?",
		"Are you based in Lisbon, Texas?",
		"Are you living in Rio de Janeiro?",
		"Are you based in Portugal and willing to travel?",
		"Do you reside in Bangalore or Lisbon?",
		// Marks the comparison drops do not hide the gate.
		"Are you (currently) based in Bangalore?",
		"Are you - based in Bangalore?",
		"Are you based: in Bangalore?",
	} {
		if TakesSimilar(question) || Classify(question) != KeyLocatedIn {
			t.Errorf("%q takes a similar answer, or is no location gate", question)
		}
		for _, options := range [][]string{nil, yesNo} {
			bank := &fakeBank{entries: []models.AnswerEntry{approved}}
			leftForReview(t, resolveOne(t, withoutProvider(bank), asked(question, options), placeSubject()), options)
			if len(bank.touched) != 0 || len(bank.saved) != 0 {
				t.Errorf("%q: touched %v, saved %v", question, bank.touched, bank.saved)
			}
		}
	}
	// The answer still answers its own question, where the profile cannot.
	s := placeSubject()
	s.Profile.Location = ""
	bank := &fakeBank{entries: []models.AnswerEntry{approved}}
	if r := resolveOne(t, withoutProvider(bank), asked(lisbon, yesNo), s); r.Answer != "Yes" || r.Source != SourceBank || r.EntryID != "lisbon" {
		t.Errorf("%q: want the user's own Yes from the bank, got %q from %q", lisbon, r.Answer, r.Source)
	}
	// Nor does it take the answer to a gate that only compares alike, or
	// fit the answer onto an option that says more.
	const nippon = "Are you based in 日本?"
	for _, c := range []struct {
		question string
		options  []string
		want     string
	}{
		{nippon, yesNo, "Yes"},
		{"ARE YOU  BASED IN 日本?", nil, "Yes"},
		{"Are you based in 中国?", yesNo, ""},
		{"Are you  based\tin 中国?", yesNo, ""},
		{" Are\nyou based in 中国?", nil, ""},
		{"Are you based in?", yesNo, ""},
		{"Are you based in <日本>?", yesNo, ""},
		{"Are you based in 日本? (required)", yesNo, ""},
		{nippon, []string{"Yes, in 東京", "No"}, ""},
		{nippon, []string{"True", "False"}, ""},
	} {
		bank := &fakeBank{entries: []models.AnswerEntry{ownAnswer("nippon", nippon, "Yes")}}
		r := resolveOne(t, withoutProvider(bank), asked(c.question, c.options), s)
		if c.want == "" {
			leftForReview(t, r, c.options)
			if len(bank.touched) != 0 {
				t.Errorf("%q (options %q): an answer that was not used was touched", c.question, c.options)
			}
		} else if r.Answer != c.want || r.Source != SourceBank || r.EntryID != "nippon" {
			t.Errorf("%q (options %q): want the user's own %q from the bank, got %q from %q", c.question, c.options, c.want, r.Answer, r.Source)
		}
	}
	// Other kinds of question take a similar answer as before.
	for _, question := range []string{"What is your notice period?", "Why do you want this role?", "Country of residence", "Where are you based?"} {
		if !TakesSimilar(question) {
			t.Errorf("TakesSimilar(%q) = false", question)
		}
	}
}

// A comma narrows a place and "or" offers another: "Paris, France" is one
// place, and a candidate in another Paris is not known to be in it.
func TestQualifiedPlaceIsOnePlace(t *testing.T) {
	const home, texas, atlanta = "Lisbon, Portugal", "Paris, Texas, United States", "Atlanta, Georgia, United States"
	for _, c := range []struct {
		question, location string
		yes, ok            bool
	}{
		{"Are you based in Paris, France?", texas, false, false},
		{"Are you based in Paris, France?", "Paris, France", true, true},
		{"Are you based in Paris, France?", "Lyon, France", false, false},
		{"Are you based in Paris, France?", home, false, false},
		// The state is not the country, and the city of a location in three
		// parts is not the city the location splits into.
		{"Are you based in Paris, Texas?", texas, false, false},
		{"Are you based in Paris, Texas, United States?", texas, true, true},
		{"Are you based in Paris, United States?", texas, true, true},
		{"Are you based in Paris, the US?", texas, true, true},
		{"Are you based in Paris, Europe?", texas, false, false},
		{"Are you based in Paris, EMEA?", texas, false, false},
		{"Are you based in France, Paris?", texas, false, false},
		// One alternative of several is undecided.
		{"Are you based in Paris, France or Paris, Texas?", texas, false, false},
		{"Are you based in Paris, Texas or Paris, France?", texas, false, false},
		{"Are you based in the United States or Paris, France?", texas, false, false},
		{"Are you based in Lisbon, Portugal or Madrid, Spain?", home, false, false},
		{"Are you based in Lisbon, Spain?", home, false, false},
		{"Are you based in Lisbon, Germany or Spain?", home, false, false},
		{"Are you based in Germany, Lisbon?", home, false, false},
		{"Are you based in Lisbon, Portugal, Spain?", home, false, false},
		{"Are you based in Lisbon, North America?", home, false, false},
		// Every part is the candidate's.
		{"Are you based in Lisbon, Portugal?", home, true, true},
		{"Are you based in Lisbon, Portugal or Spain?", home, true, true},
		{"Are you based in Spain or Lisbon, Portugal?", home, true, true},
		{"Are you based in Lisbon, Europe?", home, true, true},
		{"Are you based in Lisbon, Lisbon?", home, true, true},
		{"Are you based in Lisbon, Portugal, EU?", home, true, true},
		{"Are you based in Lisbon, Portugal; or Spain?", home, true, true},
		// Countries and regions alone are a list.
		{"Are you based in Germany, Portugal or Spain?", home, true, true},
		{"Are you based in Portugal, Portugal?", home, true, true},
		{"Are you based in Europe, Germany?", home, true, true},
		{"Are you based in Germany, Spain or France?", home, false, true},
		{"Are you based in Germany, Spain, France?", home, false, true},
		// "And" asks for both, and joins nothing here.
		{"Are you based in Germany and Spain?", home, false, false},
		{"Are you based in Portugal and Spain?", home, false, false},
		{"Are you based in Lisbon and Porto?", home, false, false},
		{"Are you based in Lisbon, Portugal and Spain?", home, false, false},
		{"Are you based in Portugal, and Spain?", home, false, false},
		{"Are you based in Portugal and/or Spain?", home, false, false},
		{"Are you based in Portugal & Spain?", home, false, false},
		// Text after the list.
		{"Are you based in Lisbon, Portugal today?", home, false, false},
		{"Are you based in Lisbon, Portugal or elsewhere?", home, false, false},
		{"Are you based in Portugal or Spain, or not?", home, false, false},
		// A name that may mean two places, beside another.
		{"Are you based in Atlanta, Georgia?", atlanta, false, false},
		{"Are you based in Georgia, United States?", atlanta, true, true},
		{"Are you based in Atlanta, United States?", atlanta, true, true},
		{"Are you based in Tbilisi, Georgia?", "Tbilisi, Georgia", true, true},
		{"Are you based in Tbilisi, Georgia?", atlanta, false, false},
		{"Are you based in Georgia or Spain?", atlanta, false, false},
	} {
		if yes, ok := LocationGate(c.question, c.location); yes != c.yes || ok != c.ok {
			t.Errorf("LocationGate(%q, %q) = %v, %v; want %v, %v", c.question, c.location, yes, ok, c.yes, c.ok)
		}
	}

	const question = "Are you based in Paris, France?"
	service := withoutProvider(&fakeBank{})
	elsewhere, there := placeSubject(), placeSubject()
	elsewhere.Profile.Location, there.Profile.Location = texas, "Paris, France"
	for _, options := range [][]string{nil, yesNo} {
		kind := asked(question, options).Kind
		leftForReview(t, resolveOne(t, service, asked(question, options), elsewhere), options)
		for _, answer := range []string{"Yes", "No"} {
			if ProfileGives(question, options, kind, answer, elsewhere) {
				t.Errorf("ProfileGives takes %q for a candidate in %q", answer, texas)
			}
		}
		if r := resolveOne(t, service, asked(question, options), there); r.Answer != "Yes" || r.Source != SourceProfile || !r.Approved {
			t.Errorf("a candidate in Paris, France: want Yes from the profile, got %q from %q", r.Answer, r.Source)
		}
		if !ProfileGives(question, options, kind, "Yes", there) || ProfileGives(question, options, kind, "No", there) {
			t.Error("ProfileGives: want Yes and only Yes for a candidate in Paris, France")
		}
	}
}

// What the user approved for a question that is theirs alone answers that
// very text, approved, in reach and fitting, and nothing near it.
func TestOwnAnswerIsReusedForTheVeryQuestionOnly(t *testing.T) {
	const question = "Are you authorized to work in Canada?"
	entry := func(change func(*models.AnswerEntry)) models.AnswerEntry {
		e := ownAnswer("own", question, "Yes")
		e.Scope = models.AnswerScopeGlobal
		if change != nil {
			change(&e)
		}
		return e
	}
	for _, c := range []struct {
		name   string
		stored models.AnswerEntry
		asked  string
		reused bool
	}{
		{"the very text", entry(nil), question, true},
		{"its case and spacing aside", entry(nil), " ARE you authorized\tto work in  Canada? ", true},
		{"a line break for a space", entry(nil), "Are you authorized to work\nin Canada?", true},
		{"without its question mark", entry(nil), "Are you authorized to work in Canada", false},
		{"with a mark no reader sees", entry(nil), "Are you authorized to work in Ca\u200bnada?", false},
		{"with a look-alike letter", entry(nil), "Are you authorized to work in C\u0430nada?", false},
		{"with a full stop", entry(nil), "Are you authorized to work in Canada?.", false},
		{"with a word more", entry(nil), "Are you now authorized to work in Canada?", false},
		{"with a place more", entry(nil), "Are you authorized to work in Canada or Peru?", false},
		{"with the place abbreviated", entry(nil), "Are you authorized to work in CA?", false},
		{"with the words in another order", entry(nil), "Are you authorized in Canada to work?", false},
		{"with a hyphen", entry(nil), "Are you authorized to work in-Canada?", false},
		{"stored for a text the comparison reads the same", entry(func(e *models.AnswerEntry) { e.QuestionText = "Are you authorized to work in (Canada)?" }), question, false},
		{"stored with no text", entry(func(e *models.AnswerEntry) { e.QuestionText = "" }), question, false},
		{"stored for another place under the same comparison", entry(func(e *models.AnswerEntry) { e.QuestionText = "Are you authorized to work in Peru?" }), question, false},
	} {
		for _, options := range [][]string{nil, yesNo} {
			bank := &fakeBank{entries: []models.AnswerEntry{c.stored}}
			service, provider := withProvider(bank)
			r := resolveOne(t, service, asked(c.asked, options), placeSubject())
			if c.reused {
				if r.Answer != "Yes" || r.Source != SourceBank || !r.Approved || r.EntryID != "own" {
					t.Errorf("%s: want the user's own Yes from the bank, got %q from %q", c.name, r.Answer, r.Source)
				}
			} else {
				leftForReview(t, r, options)
			}
			if touched := len(bank.touched); provider.calls != 0 || len(bank.saved) != 0 || (touched != 0) != c.reused {
				t.Errorf("%s: provider calls %d, saved %v, touched %v", c.name, provider.calls, bank.saved, bank.touched)
			}
		}
	}
}
