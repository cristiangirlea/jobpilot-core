package answers

import (
	"strings"
	"sync/atomic"
	"testing"

	"jobpilot/core/api/internal/models"
)

type ownRow struct {
	question string
	options  []string
}

// allLeftForReview resolves each row with a provider that drafts whenever
// asked, a full profile and template wording, and fails unless every row comes
// back empty with nothing generated, saved or touched.
func allLeftForReview(t *testing.T, bank *fakeBank, s Subject, rows []ownRow) {
	t.Helper()
	service, provider := withProvider(bank)
	for _, row := range rows {
		leftForReview(t, resolveOne(t, service, asked(row.question, row.options), s), row.options)
	}
	if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 0 {
		t.Errorf("provider calls %d, saved %v, touched %v; want none", provider.calls, bank.saved, bank.touched)
	}
}

// The proof reads the raw text: ASCII letters in single words, a question
// mark at the end at most. Anything else may hide a place.
func TestProofReadsOnlyPlainWords(t *testing.T) {
	for _, question := range []string{
		"Work authorization",
		"Work Authorization",
		"Work\tauthorization",
		" Work  authorization\n",
		"Are you authorized to work here?",
		"Are you authorized to work here",
		"Are you legally authorized to work in the country where this job is based?",
		"Are you authorised to work in your country of residence?",
		"Do you need visa sponsorship?",
	} {
		if !namesNoPlace(question, nil) {
			t.Errorf("namesNoPlace(%q) = false; it is one template in plain words", question)
		}
	}
	// Punctuation inside a question, and wordings no template holds.
	unproven := []string{
		"Do you have the right to work in this country (current location)?",
		"Do you have the right to work? (required)",
		"Are you eligible to work for this company/employer?",
		"Do you have a work-permit for your country of residence?",
		"Work authorization...",
		"Work authorization.",
		"work_authorization",
		"Do you require a visa to work here?",
		"Are you authorized to work where we are hiring?",
		"Are you authorized to work here??",
		"?Are you authorized to work here",
		"Are you authorized to work here ?",
		"Are you authorized to work here?\n?",
		"Are you authorized to work here's?",
		"Are you authorized to work 'here'?",
		"Are you authorized to work here, now?",
		"Are you authorized to work in the country - where this job is based?",
		"Are you authorized to work in the country: where this job is based?",
		"Are you authorized to work in the country (where this job is based)?",
		"Are you authorized to work in the country/location where this job is based?",
		"Are you authorized to work in 1 country?",
		"Are you authorized to work full-time-here?",
		"Are you authorized to work full‑time?",
		"Are you authorized to work-full-time?",
	}
	for _, question := range unproven {
		if namesNoPlace(question, nil) {
			t.Errorf("namesNoPlace(%q) = true; no template holds it", question)
		}
	}
	for _, question := range []string{
		"CAN_WORK_AUTHORIZATION",
		"can_work_authorization",
		"Can_Work_Authorization",
		"Work authorization 2",
		"Work authorization #here",
		"Work authorization*",
		"Work authorization & sponsorship",
		"Work authorization + sponsorship",
		"Work authorization [here]",
		"Work authorization: here",
		"Work authorization; here",
		"Are you authorized to work here!",
		"Work authorization \"here\"",
		"Work\u00a0authorization",
		"Work authorization\u200b",
		"\uff37ork authorization",
		"Work authorizati\u043en",
		"WOrk authorization",
		"Work AuthorizatioN",
		"work authorization (iT)",
		"Work authorization | here",
		"Work authorization = here",
		"Work authorization @here",
		"Work authorization %",
		"Work authorization\\here",
		"Do you need sponsorship? (required)",
		"Are you eligible to work here?*",
	} {
		if namesNoPlace(question, nil) {
			t.Errorf("namesNoPlace(%q) = true; it holds more than plain words", question)
		}
	}
	bank := &fakeBank{}
	allLeftForReview(t, bank, placeSubject(), []ownRow{
		{"CAN_WORK_AUTHORIZATION", yesNo},
		{"can_work_authorization", yesNo},
		{"Work authorization 2", yesNo},
		{"WOrk authorization", yesNo},
		{"Work\u00a0authorization", yesNo},
		{"Work authorizati\u043en", yesNo},
		{"Work authorization*", yesNo},
		{"work authorization (iT)", yesNo},
		{"Work authorization: here", yesNo},
	})
	var rows []ownRow
	for _, question := range unproven {
		rows = append(rows, ownRow{question, yesNo}, ownRow{question, nil})
	}
	allLeftForReview(t, &fakeBank{}, placeSubject(), rows)
}

// The proof holds for one predicate: no conjunction, no second sentence, no
// second clause about the candidate, and nothing but the authorization before
// the place it speaks of.
func TestProofHoldsForOnePredicateOnly(t *testing.T) {
	rows := []ownRow{
		{"Are you allowed to work here and do you currently live here?", yesNo},
		// A placeholder, a field name, a code after "in" or "for", a second sentence, a second subject, both kinds.
		{"Are you authorized to work in <location>?", yesNo},
		{"Are you authorized to work in [country]?", yesNo},
		{"work_authorization", yesNo},
		{"Are you authorized to work in be now?", yesNo},
		{"Are you authorized to work for at the company?", yesNo},
		{"Are you authorized to work here? For this role", yesNo},
		{"Are you authorized to work for the employer you have now?", yesNo},
		{"Do you require sponsorship for work authorization?", yesNo},
		{"Are you entitled to work here and do you currently live here?", yesNo},
		{"Are you allowed to work here, do you currently live here?", yesNo},
		{"Are you allowed to work here. Do you currently reside here?", yesNo},
		{"Are you allowed to work here? Are you located here?", yesNo},
		{"Are you allowed to work here\nAre you located here?", yesNo},
		{"Are you allowed to work here (do you currently live here)?", yesNo},
		{"Are you allowed to work here / are you located here?", yesNo},
		{"Are you allowed to work here - are you located here?", yesNo},
		{"Are you allowed to work here if you are located here?", yesNo},
		{"Are you entitled to work here plus located here?", yesNo},
		{"Are you authorized to work, located here?", yesNo},
		{"Are you authorized to work in the country where you live?", yesNo},
		{"Do you live here with work authorization?", yesNo},
		{"Are you based here with work authorization?", yesNo},
		{"Do you have a job here with work authorization?", yesNo},
		{"Do you have a current employer with the right to work?", yesNo},
		{"Where are you authorized to work?", nil},
		{"What is your work authorization status?", nil},
		{"In which country are you authorized to work now?", nil},
		{"Will you now or later require visa sponsorship?", yesNo},
		// The verb turns the stored yes or no round, or the subject is not the candidate.
		{"Are you eligible to work on a full time basis?", yesNo},
		{"Are you permitted to apply for work authorization?", yesNo},
		{"Do you need a work permit?", yesNo},
		{"Do you require the right to work here?", yesNo},
		{"Will you need work authorization in the future?", yesNo},
		{"Do you have visa sponsorship?", yesNo},
		{"Visa sponsorship", yesNo},
		{"Are you sponsored?", yesNo},
		{"Are we authorized to work in your home country?", yesNo},
		{"Is our company permitted to work in your country?", yesNo},
		{"Have you ever had a work permit here?", yesNo},
		{"Did you need visa sponsorship?", yesNo},
		{"Are you authorized to work in any country?", yesNo},
		{"Are you authorized to work in all of the region?", yesNo},
		{"Are you authorized to work here?", []string{"Yes, I live here", "No"}},
		{"Are you authorized to work here?", []string{"Yes and I live here", "No"}},
		{"Are you authorized to work here?", []string{"Yes", "No, but I live here"}},
		{"Are you authorized to work here?", []string{"Yes, I will require sponsorship", "No"}},
		{"Are you authorized to work here?", []string{"Yes, I have a visa", "No"}},
		{"Do you need visa sponsorship?", []string{"Yes", "No, I have a permit"}},
		{"Do you need visa sponsorship?", []string{"Yes", "No, I am authorized to work"}},
		{"Are you authorized to work here?", []string{"Yes, I am not authorized", "No"}},
		{"Are you authorized to work here?", []string{"Yes", "No", "I am authorized to work"}},
		{"Are you authorized to work here?", []string{"Yes, I do", "No, I do not"}},
		{"Are you authorized to work here?", []string{"Yes\nI live here", "No"}},
		{"Are you authorized to work here?", []string{"Yes", "No", "N/A"}},
		// An option that is not the bare word may say more than it.
		{"Are you authorized to work here?", []string{"yes.", "no."}},
		{"Are you authorized to work here?", []string{"-", "Yes", "No"}},
		{"Are you authorized to work here?", []string{"Yes, I am authorized to work", "No, I am not"}},
		{"Do you need visa sponsorship?", []string{"No, I will not require sponsorship", "Yes, I will require sponsorship"}},
		{"Are you authorized to work here?", []string{"Yes", "No", ""}},
	}
	// The same second question after a wording the templates do hold.
	for _, row := range rows {
		for _, word := range []string{"allowed", "entitled"} {
			if strings.Contains(row.question, word) {
				rows = append(rows, ownRow{strings.Replace(row.question, word, "authorized", 1), row.options})
			}
		}
	}
	for _, word := range strings.Fields("and or but nor plus also if as") {
		rows = append(rows, ownRow{"Are you authorized to work here " + word + " located here?", yesNo},
			ownRow{"Are you authorized to work here " + word + "?", yesNo}, ownRow{"Are you authorized " + word + " to work here?", yesNo})
	}
	for _, row := range rows {
		if namesNoPlace(row.question, row.options) {
			t.Errorf("namesNoPlace(%q, %q) = true; it asks or says more than one thing", row.question, row.options)
		}
	}
	allLeftForReview(t, &fakeBank{}, placeSubject(), rows)

	service := withoutProvider(&fakeBank{})
	for _, c := range []struct {
		question string
		options  []string
		want     string
	}{
		{"Are you authorized to work here?", []string{"Yes", "No"}, "Yes"},
		{"Are you authorized to work here?", []string{"No", "Yes"}, "Yes"},
		{"Are you authorized to work here?", []string{" YES ", "no"}, " YES "},
		{"Do you need visa sponsorship?", []string{"Yes", "No"}, "No"},
		{"Do you need visa sponsorship?", []string{"yes", "NO"}, "NO"},
		{"Are you authorized to work in the country to which you are applying?", []string{"Yes", "No"}, "Yes"},
		{"Are you legally authorized to work in the country where this job is based?", nil, "Yes"},
	} {
		r := resolveOne(t, service, asked(c.question, c.options), placeSubject())
		if r.Answer != c.want || r.Source != SourceProfile || !r.Approved {
			t.Errorf("%q (options %q): want %q approved from the profile, got %q from %q", c.question, c.options, c.want, r.Answer, r.Source)
		}
	}
}

// triggerQuestions hold one trigger each, in a question no authorization or
// sponsorship rule reads first where one could be found.
var triggerQuestions = []struct{ trigger, question string }{
	{"authoriz", "Do you have authorization to work remotely in Canada?"},
	{"authoris", "Do you hold authorisation for hybrid work in the UK?"},
	{"sponsor", "What salary would you expect as a sponsored employee?"},
	{"visa", "What is your visa status?"},
	{"visa", "Which visas have you held while working remotely?"},
	{"permit", "Do you hold a residence permit?"},
	{"permit", "Are you permitted remote work by your current employer?"},
	{"eligib", "What is your eligibility for remote work in Spain?"},
	{"entitle", "Are you entitled to remote work in Germany?"},
	{"allowed", "Are you allowed remote employment in Spain?"},
	{"legally", "Can you legally take up hybrid employment in France?"},
	{"lawfully", "Can you lawfully take a remote job in Italy?"},
	{"citizen", "What is your citizenship status?"},
	{"citizen", "Are you a US citizen?"},
	{"citizen", "Country of citizenship"},
	{"citizen", "Citizenship(s)"},
	{"nationalit", "Nationality"},
	{"nationalit", "What are your nationalities?"},
	{"immigra", "What is your immigration status?"},
	{"immigra", "Are you an immigrant to the country you work remotely from?"},
	{"right to work", "Do you have the right to work remotely from Canada?"},
	{"permanent residen", "Are you a permanent resident?"},
	{"permanent residen", "Do you hold permanent residency?"},
	{"green card", "Do you hold a Green Card?"},
	{"work status", "What is your current work status?"},
	// Written so that the word is not there for a program to find.
	{"", "Are you a citi-zen of the country you work remotely from?"},
	{"", "Are you a citi\u2011zen of the country you work remotely from?"},
	{"", "Do you have auth\u00adorization to work remotely in Canada?"},
	{"", "Do you have authori\u200bzation to work remotely in Canada?"},
	{"", "Are you \u0430uthorized to work remotely in Canada?"},
	{"", "Are you a c\u0456tizen of the country you work remotely from?"},
	{"", "Are you a \uff43\uff49\uff54\uff49\uff5a\uff45\uff4e working remotely?"},
	{"", "Do you hold a GREEN\u2060CARD while working remotely?"},
	{"", "What is your citize\u0301nship and remote preference?"},
	{"", "Do you have the right-to-work for remote roles in Canada?"},
	{"", "Is your WorkStatus remote?"},
	{"", "Will you need spon\u00adsorship to work remotely?"},
	{"", "Do you have the ri\u00adght to work for remote roles?"},
}

// A question holding a trigger is the user's own: no profile fact, no similar
// answer, no provider draft and no template wording, whichever rule reads it.
func TestTriggerWordsMakeAQuestionTheUsersOwn(t *testing.T) {
	var rows []ownRow
	for _, c := range triggerQuestions {
		if !strings.Contains(strings.ToLower(c.question), c.trigger) {
			t.Fatalf("%q does not hold %q", c.question, c.trigger)
		}
		for _, options := range [][]string{nil, yesNo} {
			if !OwnAnswerOnly(c.question, options) {
				t.Errorf("OwnAnswerOnly(%q, %q) = false; it holds %q", c.question, options, c.trigger)
			}
		}
		rows = append(rows, ownRow{c.question, yesNo}, ownRow{strings.ToUpper(c.question), yesNo},
			ownRow{strings.ReplaceAll(c.question, " ", "  "), nil}, ownRow{"(" + c.question + ")", nil})
	}
	// A similar answer the user approved for another question of each kind.
	bank := &fakeBank{}
	for _, key := range []string{KeyAuthorization, KeySponsorship, KeyRemotePreference, KeySalary, ""} {
		bank.entries = append(bank.entries, models.AnswerEntry{ID: "similar-" + key, QuestionKey: key, QuestionText: "Another question",
			QuestionNormalized: "another question " + key, Answer: "Yes", RoleFamily: "backend", Scope: models.AnswerScopeGlobal,
			Technologies: []string{"go", "kubernetes"}, Approved: true})
	}
	allLeftForReview(t, bank, placeSubject(), rows)
}

// Every wording the authorization and sponsorship rules read holds a trigger.
func TestAuthorizationRuleWordingsHoldATrigger(t *testing.T) {
	for _, phrase := range []string{
		"authorized to work", "authorised to work", "eligible to work", "permitted to work",
		"right to work", "work permit", "work authorization", "work authorisation",
		"sponsor", "sponsorship", "require a visa", "need a visa", "visa support",
	} {
		question := "What is your notice period and " + phrase + " in Canada"
		if key := Classify(phrase); !isAuthorizationKey(key) {
			t.Errorf("Classify(%q) = %q, want an authorization or sponsorship question", phrase, key)
		}
		if !OwnAnswerOnly(question, nil) {
			t.Errorf("OwnAnswerOnly(%q) = false", question)
		}
	}
	// No rule reads these two, and they make a question the user's own all the same.
	for _, phrase := range []string{"allowed to work", "entitled to work"} {
		question := "What is your notice period and " + phrase + " in Canada"
		if key := Classify(phrase); key != "" {
			t.Errorf("Classify(%q) = %q, want it unread", phrase, key)
		}
		if !OwnAnswerOnly(phrase, nil) || !OwnAnswerOnly(question, nil) || !OwnAnswerOnly("Are you dis"+phrase+" here?", yesNo) {
			t.Errorf("%q does not make a question the user's own", phrase)
		}
	}
}

// A word that only contains a trigger, or a label about something else, is
// answered as before.
func TestTriggersMatchWholeWordsAtAWordStart(t *testing.T) {
	for _, question := range []string{
		"Legal first name", "Legal last name", "Legal name", "Full legal name", "Legal name (as on your passport)",
		"Do you have paralegal experience?", "Is it advisable to call your phone?", "Which legal entity employs you?",
		"Lawful basis for processing", "First name", "Phone", "What salary do you expect?", "Are you based in Portugal?",
		"Have you swallowed your pride before?", "Describe a televisa project", "What is your revisable notice period?",
		"Do you speak 日本語 or Türkçe?", "Why do you want to work at Café Zürich?", "Are you based in São Paulo?",
		"Is your notice period re-negotiable?", "Unauthorised absence policy accepted?",
		"Tell us about your evergreen card design",
	} {
		if OwnAnswerOnly(question, nil) {
			t.Errorf("OwnAnswerOnly(%q) = true; it holds no trigger word", question)
		}
	}
	// The legal name labels resolve as they always have.
	service, provider := withProvider(&fakeBank{})
	for _, c := range []struct{ question, want, source string }{
		{"Legal first name", "Jane", SourceProfile},
		{"Legal last name", "Example", SourceProfile},
		{"Legal name", "Jane Example", SourceProfile},
		{"Legal name (as on your passport)", "Jane Example", SourceProfile},
		{"Full legal name", "generated answer", SourceAI},
	} {
		r := resolveOne(t, service, asked(c.question, nil), placeSubject())
		if r.Answer != c.want || r.Source != c.source || r.Approved != (c.source == SourceProfile) {
			t.Errorf("%q: want %q from %q, got %q from %q (approved %v)", c.question, c.want, c.source, r.Answer, r.Source, r.Approved)
		}
	}
	if provider.calls != 1 {
		t.Errorf("the provider was asked %d times, want once", provider.calls)
	}
}

// A prefix turns a word round without changing what the rule reads.
func TestNegatingPrefixesLeaveAnAuthorizationQuestionForReview(t *testing.T) {
	allLeftForReview(t, &fakeBank{}, placeSubject(), []ownRow{
		{"Are you ineligible to work here?", yesNo},
		{"Are you unauthorized to work here?", yesNo},
		{"Are you disallowed to work here?", yesNo},
		{"Are you nonpermitted to work here?", yesNo},
		{"Is your right to work here unlawful?", yesNo},
		{"Are you un-authorized to work here?", yesNo},
		{"Are you not-entitled to work here?", yesNo},
		{"Have you no work permit here?", yesNo},
		// A rule that stands before the authorization rules reads these first.
		{"What salary do you expect while unauthorized to work here?", nil},
		{"What salary do you expect as an unsponsored worker?", nil},
	})
}

// "Now or in the future" is one time, not a second question: the usual
// sponsorship wording names no place and is answered from the statement.
func TestNowOrInTheFutureIsOneTime(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, question := range []string{
		"Will you now or in the future require sponsorship for a visa?",
		"Will you require visa sponsorship now or in future?",
		"Do you now or in the future require visa sponsorship to continue working in your country?",
		"Will you now or in the future require sponsorship for a visa to remain in your current location?",
		"Do you currently or in the future require visa sponsorship?",
	} {
		for _, c := range []struct {
			options []string
			want    string
		}{
			{nil, "No"}, {yesNo, "No"},
		} {
			r := resolveOne(t, service, asked(question, c.options), placeSubject())
			if r.Answer != c.want || r.Source != SourceProfile || !r.Approved || OwnAnswerOnly(question, c.options) {
				t.Errorf("%q (options %q): want %q approved from the profile, got %q from %q (approved %v)", question, c.options, c.want, r.Answer, r.Source, r.Approved)
			}
		}
		// An option that says the question again is not the bare yes or no.
		restated := []string{"No, I will not require sponsorship", "Yes, I will require sponsorship"}
		leftForReview(t, resolveOne(t, service, asked(question, restated), placeSubject()), restated)
	}
	rows := []ownRow{
		{"Will you now or in the future require sponsorship in Canada?", yesNo},
		{"Do you require sponsorship or a work permit?", yesNo},
		{"Will you now or in the future require sponsorship or relocate?", yesNo},
		{"Will you now or in the future require visa sponsorship?", []string{"No", "Yes, now or in the future in Canada"}},
		{"Will you now or in the future require visa sponsorship?", []string{"No, not now or in the future", "Yes"}},
		// Any other "or", and the words of the phrase apart or in another order.
		{"Will you now or later require visa sponsorship?", yesNo},
		{"Will you now or ever require visa sponsorship?", yesNo},
		{"Will you in the future or now require visa sponsorship?", yesNo},
		{"Will you now require or in the future need visa sponsorship?", yesNo},
		{"Will you now or you in the future require visa sponsorship?", yesNo},
		{"Will you now or in the near future require visa sponsorship?", yesNo},
		{"Will you now or in the future or here require visa sponsorship?", yesNo},
		{"Will you now or in your future require visa sponsorship?", yesNo},
		{"Do you now or will you in the future require visa sponsorship?", yesNo},
		{"Will you require visa sponsorship now or in the future or currently or in the future or?", yesNo},
		{"Will you currently or in future require visa sponsorship?", yesNo},
		{"Are you authorized to work here or in the future?", yesNo},
		{"Will you now and in the future require visa sponsorship?", yesNo},
		// One time, said once.
		{"Will you now require visa sponsorship now?", yesNo},
		{"Will you now or in the future require visa sponsorship in the future?", yesNo},
		{"Will you require visa sponsorship now or in the future now?", yesNo},
		{"Will you require visa sponsorship now for a visa?", yesNo},
		{"Will you require now visa sponsorship?", yesNo},
	}
	for _, row := range rows {
		if namesNoPlace(row.question, row.options) {
			t.Errorf("namesNoPlace(%q, %q) = true; it holds an \"or\" beyond the one time phrase, or a place", row.question, row.options)
		}
	}
	allLeftForReview(t, &fakeBank{}, placeSubject(), rows)
}

// "That exact question" is the text itself, whatever its case and spacing.
func TestSameQuestionIsTheSameText(t *testing.T) {
	const first = "Are you authorized to work in 日本/中国 but not in 香港?"
	const second = "Are you authorized to work in 日本 but not in 中国/香港?"
	for _, c := range []struct {
		stored, asked string
		want          bool
	}{
		{first, first, true},
		{first, "  are you  AUTHORIZED to work in 日本/中国\tbut not in 香港? ", true},
		{"Are you authorized to work in Türkiye?", "ARE YOU AUTHORIZED TO WORK IN TÜRKIYE?", true},
		{"Are you authorized to work\nin Canada?", "Are you authorized to work in Canada?", true},
		{first, second, false},
		{second, first, false},
		{"Are you authorized to work in Canada?", "Are you authorized to work in Canada? (required)", false},
		{"Are you authorized to work in Canada?", "Are you authorized to work in Canada", false},
		{"Are you authorized to work in Canada?", "Are you authorized to work in Canada?*", false},
		{"Are you authorized to work in Canada?", "Are you authorized to work in <b>Canada</b>?", false},
		{"Are you authorized to work in <Canada>?", "Are you authorized to work in <Peru>?", false},
		{"Are you authorized to work in the U.S.?", "Are you authorized to work in the US?", false},
		{"Are you authorized to work in Canada?", "Are you authorized to work in-Canada?", false},
		{"Are you authorized to work in Canada?", "Are you authorized, to work in Canada?", false},
		{"Are you authorized to work in 日本?", "Are you authorized to work in 日 本?", false},
		{"Are you authorized to work in Canada?", "Are you authorized to work in Canada? Please answer.", false},
		{"Are you a US citizen?", "Are you a U.S. citizen?", false},
		{"", "", false},
	} {
		if got := SameQuestion(c.stored, c.asked); got != c.want {
			t.Errorf("SameQuestion(%q, %q) = %v, want %v", c.stored, c.asked, got, c.want)
		}
	}
	for _, pair := range [][2]string{{first, second}, {second, first}} {
		bank := &fakeBank{entries: []models.AnswerEntry{ownAnswer("own", pair[0], "Yes")}}
		service, provider := withProvider(bank)
		if r := resolveOne(t, service, asked(pair[0], yesNo), placeSubject()); r.Answer != "Yes" || r.Source != SourceBank || r.EntryID != "own" {
			t.Errorf("%q: want the user's own Yes from the bank, got %q from %q", pair[0], r.Answer, r.Source)
		}
		for _, options := range [][]string{nil, yesNo} {
			leftForReview(t, resolveOne(t, service, asked(pair[1], options), placeSubject()), options)
		}
		if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 1 {
			t.Errorf("approved for %q: provider calls %d, saved %v, touched %v", pair[0], provider.calls, bank.saved, bank.touched)
		}
	}
}

// A citizenship question takes the user's own answer to that question, once
// they have given one, and nothing else.
func TestCitizenshipQuestionTakesOnlyTheUsersOwnAnswer(t *testing.T) {
	const question = "Are you a US citizen?"
	bank := &fakeBank{entries: []models.AnswerEntry{ownAnswer("own", question, "No")}}
	service, provider := withProvider(bank)
	if r := resolveOne(t, service, asked(question, yesNo), placeSubject()); r.Answer != "No" || r.Source != SourceBank || !r.Approved || r.EntryID != "own" {
		t.Errorf("%q: want the user's own No from the bank, got %q from %q", question, r.Answer, r.Source)
	}
	for _, other := range []string{"Are you a U.S. citizen?", "Are you a US citizen? (required)", "Are you a UK citizen?", "Are you a citizen?"} {
		leftForReview(t, resolveOne(t, service, asked(other, yesNo), placeSubject()), yesNo)
	}
	if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 1 {
		t.Errorf("provider calls %d, saved %v, touched %v", provider.calls, bank.saved, bank.touched)
	}
}

// A location gate is answered only when the whole question is a list of
// places this file knows, or the candidate's own city or country.
func TestLocationGateReadsTheWholeQuestionAsKnownPlaces(t *testing.T) {
	const home = "Lisbon, Portugal"
	for _, c := range []struct {
		question, location string
		yes, ok            bool
	}{
		{"Are you based in Lisbon?", home, true, true},
		{"are you based in lisbon?", home, true, true},
		{"ARE YOU BASED IN LISBON?", home, true, true},
		{"Are you based in\nPortugal or Spain?", home, true, true},
		{"Are you based in Portugal ?", home, true, true},
		// Read place by place, the question has one space between its words.
		{"Are  you   based in Portugal ?", home, false, false},
		{"Are you based in the UK, Germany or the EU?", home, true, true},
		{"Are you based in (Portugal)?", home, true, true},
		{"Are you based in Germany / Spain?", home, false, true},
		{"Are you based in North America?", home, false, true},
		// More than a list of places.
		{"Are you based in Portugal and a US Citizen?", home, false, false},
		{"Are you based in Portugal and A US Citizen?", home, false, false},
		{"Are you based in Portugal\nand a US citizen?", home, false, false},
		{"Are you based in Portugal?\nAre you a US citizen?", home, false, false},
		{"Are you based in Portugal, A Passport Holder?", home, false, false},
		{"Are you based in Portugal / Citizen Of The EU?", home, false, false},
		{"Are you based in Portugal (A US Citizen)?", home, false, false},
		{"Are you based in Portugal? Yes Means You Hold A Passport", home, false, false},
		{"Are you based in Portugal or Remote?", home, false, false},
		{"Are you based in Portugal or Willing To Relocate?", home, false, false},
		{"Are you based in Portugal And Able To Travel?", home, false, false},
		{"Are you based in Portugal\tor Elsewhere?", home, false, false},
		{"Please confirm: are you based in Portugal?", home, false, false},
		{"Are you based in Portugal? (optional)", home, false, false},
		// A place this file does not know may be where the candidate is.
		{"Are you currently located in Bangalore?", home, false, false},
		{"Are you based in The Hague?", home, false, false},
		{"Are you based in New Portugal?", home, false, false},
		{"Are you based in Lisbon or the Nordics?", home, false, false},
		{"Are you based in Germany or the Nordics?", home, false, false},
		{"Are you based in Rio de Janeiro?", home, false, false},
		// The candidate is in each of these, under a name this file does not know.
		{"Are you based in Greater Lisbon?", home, false, false},
		{"Are you based in the European Economic Area?", home, false, false},
		{"Are you based in Lisboa?", home, false, false},
		{"Are you based in mainland Portugal?", home, false, false},
		// A country this file does not know cannot be told from the ones listed.
		{"Are you based in EMEA?", "Accra, Ghana", false, false},
		{"Are you based in Germany?", "Accra, Ghana", false, false},
		{"Are you based in Brazil?", "Recife, Brasil", false, false},
		{"Are you based in Germany?", "Lisbon", false, false},
		{"Are you based in Accra?", "Accra, Ghana", true, true},
		{"Are you based in Ghana?", "Accra, Ghana", true, true},
		{"Are you based in Portugal?", "", false, false},
		// A name that is a country and also a place inside another one.
		{"Are you based in Georgia?", "Atlanta, United States", false, false},
		{"Are you based in Georgia?", "Atlanta, Georgia, United States", false, false},
		{"Are you based in Georgia?", "Tbilisi, Georgia", true, true},
		{"Are you based in Georgia or Portugal?", home, true, true},
		{"Are you based in Georgia or Spain?", home, false, false},
		{"Are you based in England?", "Edinburgh, Scotland", false, false},
		{"Are you based in England?", "Edinburgh, United Kingdom", false, false},
		{"Are you based in Scotland or Wales?", "Leeds, UK", false, false},
		{"Are you based in Scotland?", "Edinburgh, Scotland", true, true},
		{"Are you based in the UK?", "Edinburgh, Scotland", true, true},
		{"Are you based in England?", home, false, true},
		{"Are you based in Poland?", "Poland, United States", false, false},
		{"Are you based in Mexico?", "Santa Fe, Mexico, United States", false, false},
		{"Are you based in Lebanon?", "Beirut, Lebanon", true, true},
		{"Are you based in Mexico?", "Albuquerque, New Mexico, United States", false, true},
		// A town named like a region.
		{"Are you based in Europe?", "Europe, Missouri, United States", false, false},
		{"Are you based in Asia or EMEA?", "Asia, Texas, United States", false, false},
		{"Are you based in Europe or the United States?", "Europe, Missouri, United States", true, true},
		{"Are you based in Europe?", "Europe", true, true},
		// A part of the stored location other than its country answers only
		// beside the country: alone, the city of a location in three parts
		// is not the city the location splits into.
		{"Are you based in Bavaria?", "Munich, Bavaria, Germany", false, false},
		{"Are you based in Munich?", "Munich, Bavaria, Germany", false, false},
		{"Are you based in Munich, Bavaria?", "Munich, Bavaria, Germany", false, false},
		{"Are you based in Munich, Germany?", "Munich, Bavaria, Germany", true, true},
		{"Are you based in Munich, Bavaria, Germany?", "Munich, Bavaria, Germany", true, true},
		{"Are you based in Germany?", "Munich, Bavaria, Germany", true, true},
		{"Are you based in Saxony?", "Munich, Bavaria, Germany", false, false},
	} {
		if yes, ok := LocationGate(c.question, c.location); yes != c.yes || ok != c.ok {
			t.Errorf("LocationGate(%q, %q) = %v, %v; want %v, %v", c.question, c.location, yes, ok, c.yes, c.ok)
		}
	}

	if key := Classify("Please confirm: are you based in Portugal?"); key == KeyLocatedIn {
		t.Errorf("a location gate inside another sentence classifies as %q", key)
	}

	// A provider may still draft an answer to a gate nothing here answers,
	// unless it also asks about citizenship.
	allLeftForReview(t, &fakeBank{}, placeSubject(), []ownRow{
		{"Are you based in Portugal and A US Citizen?", yesNo},
		{"Are you based in Portugal\nand a US citizen?", yesNo},
	})
	service := withoutProvider(&fakeBank{})
	for _, row := range []ownRow{
		{"Are you based in Portugal, A Passport Holder?", yesNo},
		{"Are you based in Portugal (A Passport Holder)?", yesNo},
		{"Are you currently located in Bangalore?", yesNo},
		{"Are you based in Lisbon or the Nordics?", yesNo},
		// The option says more than yes or no.
		{"Are you based in Portugal?", []string{"Yes - and I hold a passport", "No"}},
		{"Are you based in Germany?", []string{"Yes", "No, but I can relocate"}},
		{"Are you based in Portugal?", []string{"Yes, in Lisbon", "No"}},
		{"Are you based in Portugal?", []string{"Yes, as a citizen", "No"}},
		{"Are you based in Portugal?", []string{"Yes (EU citizen)", "No"}},
		{"Are you based in Portugal?", []string{"Yes 🇵🇹", "No"}},
	} {
		leftForReview(t, resolveOne(t, service, asked(row.question, row.options), placeSubject()), row.options)
	}

	for _, c := range []struct {
		question string
		options  []string
		want     string
	}{
		{"are you based in lisbon?", yesNo, "Yes"},
		{"Are you based in\nPortugal or Spain?", yesNo, "Yes"},
		{"Are you based in Germany or Spain?", []string{"yes", "no"}, "no"},
		{"Are you based in Portugal?", []string{"True", "False"}, "True"},
		{"Are you based in Portugal?", nil, "Yes"},
	} {
		r := resolveOne(t, service, asked(c.question, c.options), placeSubject())
		if r.Answer != c.want || r.Source != SourceProfile || !r.Approved {
			t.Errorf("%q (options %q): want %q approved from the profile, got %q from %q", c.question, c.options, c.want, r.Answer, r.Source)
		}
	}
}

// provenQuestions holds, for every alternative of every template part, a whole
// question that uses it, and the answer the invented statement gives to it.
var provenQuestions = []struct{ part, question, want string }{
	// Authorization asked as a state.
	{"are you", "Are you authorized to work?", "Yes"},
	{"will you be", "Will you be authorized to work here?", "Yes"},
	{"legally, before", "Are you legally authorized to work here?", "Yes"},
	{"currently, before", "Are you currently eligible to work in your country of residence?", "Yes"},
	{"lawfully, before", "Are you lawfully permitted to work in this country?", "Yes"},
	{"authorised", "Are you authorised to work in the country?", "Yes"},
	{"eligible", "Are you eligible to work in this location?", "Yes"},
	{"eligible, the location", "Are you eligible to work in the location?", "Yes"},
	{"authorized, your country", "Are you authorized to work in your country?", "Yes"},
	{"permitted", "Are you permitted to work in your current location?", "Yes"},
	{"legally, after", "Are you authorized to work legally in your location?", "Yes"},
	{"lawfully, after", "Are you authorized to work lawfully in the country to which you are applying?", "Yes"},
	{"full time, hyphened", "Are you legally authorised to work full-time in the country where this job is based?", "Yes"},
	{"full time", "Are you authorized to work full time?", "Yes"},
	{"where the job is located", "Are you authorized to work in the country where the job is located?", "Yes"},
	{"in which the role is based", "Are you authorized to work in the location in which the role is based?", "Yes"},
	{"this position", "Are you authorized to work in the country where this position is based?", "Yes"},
	{"your current country", "Are you authorized to work in your current country?", "Yes"},
	// Authorization asked as a right.
	{"do you have the right", "Do you have the right to work?", "Yes"},
	{"do you currently have the legal right", "Do you currently have the legal right to work here?", "Yes"},
	{"right, no article", "Do you have right to work in this country?", "Yes"},
	{"legal right, no article", "Do you have legal right to work in your country of residence?", "Yes"},
	// The labels.
	{"label", "Work authorization", "Yes"},
	{"label, s", "Work authorisation", "Yes"},
	{"label, status", "Work authorization status", "Yes"},
	// Sponsorship asked as a need, with no time.
	{"will, require", "Will you require sponsorship?", "No"},
	{"do, need, visa", "Do you need visa sponsorship?", "No"},
	{"would, employment", "Would you require employment sponsorship?", "No"},
	{"work sponsorship", "Will you need work sponsorship?", "No"},
	{"for a visa", "Do you require sponsorship for a visa?", "No"},
	{"for an employment visa", "Will you require sponsorship for an employment visa?", "No"},
	{"for employment visa status", "Will you require sponsorship for employment visa status?", "No"},
	{"for a work visa", "Do you need sponsorship for a work visa?", "No"},
	{"to work", "Will you require sponsorship to work here?", "No"},
	{"to continue working", "Do you need visa sponsorship to continue working in your country?", "No"},
	{"to remain", "Will you require sponsorship for a visa to remain in your current location?", "No"},
	// The time, before the need.
	{"now, before", "Will you now require sponsorship?", "No"},
	{"currently, before", "Do you currently require sponsorship?", "No"},
	{"in the future, before", "Will you in the future require visa sponsorship?", "No"},
	{"now or in the future, before", "Will you now or in the future require sponsorship for a visa?", "No"},
	{"now or in future, before", "Will you now or in future require sponsorship?", "No"},
	{"currently or in the future, before", "Do you currently or in the future require visa sponsorship?", "No"},
	{"before, with a place", "Do you now or in the future require visa sponsorship to continue working in your country?", "No"},
	// The time, after it.
	{"now, after", "Do you require sponsorship now?", "No"},
	{"currently, after", "Do you need sponsorship currently?", "No"},
	{"in the future, after", "Will you require sponsorship in the future?", "No"},
	{"now or in the future, after", "Will you require sponsorship now or in the future?", "No"},
	{"now or in future, after", "Will you require visa sponsorship now or in future?", "No"},
	{"currently or in the future, after", "Will you require sponsorship to work in this country currently or in the future?", "No"},
}

// Every template is proven, and answered from the statement at no cost.
func TestEveryTemplateIsProvenAndAnswered(t *testing.T) {
	bank := &fakeBank{}
	service, provider := withProvider(bank)
	for _, c := range provenQuestions {
		if !isAuthorizationKey(Classify(c.question)) {
			t.Errorf("%s: Classify(%q) = %q; the template is never asked", c.part, c.question, Classify(c.question))
		}
		for _, text := range []string{c.question, strings.TrimSuffix(c.question, "?"), strings.ToLower(c.question), "  " + strings.ReplaceAll(c.question, " ", "\n ") + " "} {
			for _, options := range [][]string{nil, yesNo, {"no", "YES"}} {
				if !namesNoPlace(text, options) || OwnAnswerOnly(text, options) {
					t.Errorf("%s: %q (options %q) is not proven", c.part, text, options)
				}
				r := resolveOne(t, service, asked(text, options), placeSubject())
				if !strings.EqualFold(r.Answer, c.want) || r.Source != SourceProfile || !r.Approved || r.NeedsReview {
					t.Errorf("%s: %q (options %q): want %q approved from the profile, got %q from %q", c.part, text, options, c.want, r.Answer, r.Source)
				}
			}
		}
	}
	if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 0 {
		t.Errorf("provider calls %d, saved %v, touched %v; want none", provider.calls, bank.saved, bank.touched)
	}
}

// templateEscapes changes each proven question in one place: a word more
// before it, inside it at every gap and after it, a word said twice, another
// word in a word's place, two words joined, two words swapped, a mark in
// place of a space, and text after the end.
func templateEscapes(question string) []string {
	bare := strings.TrimSuffix(question, "?")
	words := strings.Fields(bare)
	join := func(parts []string) string { return strings.Join(parts, " ") + "?" }
	var changed []string
	for gap := 0; gap <= len(words); gap++ {
		for _, extra := range []string{"also", "remotely", "not", "Peru", "in"} {
			with := append(append(append([]string{}, words[:gap]...), extra), words[gap:]...)
			changed = append(changed, join(with))
		}
	}
	for i := range words {
		twice := append(append(append([]string{}, words[:i+1]...), words[i]), words[i+1:]...)
		changed = append(changed, join(twice))
		for _, other := range []string{"we", "birth", "Peru", "never"} {
			replaced := append([]string{}, words...)
			replaced[i] = other
			changed = append(changed, join(replaced))
		}
	}
	for i := 0; i+1 < len(words); i++ {
		joined := append(append(append([]string{}, words[:i]...), words[i]+words[i+1]), words[i+2:]...)
		changed = append(changed, join(joined))
		if !strings.EqualFold(words[i], words[i+1]) {
			swapped := append([]string{}, words...)
			swapped[i], swapped[i+1] = swapped[i+1], swapped[i]
			changed = append(changed, join(swapped))
		}
		for _, mark := range []string{"-", "/", ",", ":", "_", ".", "'", "(", "1", "\u00a0", "\u2011", "?"} {
			changed = append(changed, strings.Join(words[:i+1], " ")+mark+strings.Join(words[i+1:], " ")+"?")
		}
	}
	for _, tail := range []string{" please", " (required)", "*", "?", " ?", ".", "!", " in Peru", " and currently employed", " / currently employed full time", " currently employed full time"} {
		changed = append(changed, bare+"?"+tail, bare+tail+"?", bare+tail)
	}
	return changed
}

// Nothing may stand before, inside or after a template: a question changed in
// one place is no longer proven, and is not answered from the profile.
func TestNothingMayStandBeforeInsideOrAfterATemplate(t *testing.T) {
	proven := map[string]bool{}
	for _, c := range provenQuestions {
		proven[strings.ReplaceAll(strings.ToLower(strings.TrimSuffix(c.question, "?")), "full-time", "full time")] = true
	}
	// A change that gives the question back, or writes "full time" the
	// other way, is no change.
	within := func(text string) bool {
		if strings.Count(text, "?") > 1 {
			return false
		}
		return proven[strings.ReplaceAll(strings.ToLower(strings.TrimSuffix(text, "?")), "full-time", "full time")]
	}
	type escape struct{ part, text string }
	var escapes []escape
	for _, c := range provenQuestions {
		for _, text := range templateEscapes(c.question) {
			if !within(text) {
				escapes = append(escapes, escape{c.part, text})
			}
		}
	}
	var checked atomic.Int64
	sideBySide(t, escapes, func(t *testing.T, e escape) {
		checked.Add(1)
		service := withoutProvider(&fakeBank{})
		if namesNoPlace(e.text, nil) || namesNoPlace(e.text, yesNo) {
			t.Errorf("%s: namesNoPlace(%q) = true", e.part, e.text)
		}
		for _, options := range [][]string{nil, yesNo} {
			if r := resolveOne(t, service, asked(e.text, options), placeSubject()); r.Source == SourceProfile && isAuthorizationKey(r.QuestionKey) {
				t.Errorf("%s: %q (options %q) is answered %q from the profile", e.part, e.text, options, r.Answer)
			}
		}
	})
	if checked.Load() < 7000 {
		t.Fatalf("only %d changed questions were checked", checked.Load())
	}
}

// A template cut short, or with a word of its own left out, is no template.
func TestATemplateCutShortIsNotProven(t *testing.T) {
	for _, question := range []string{
		"Are you authorized?", "Are you authorized to?", "Are you authorized work here?", "Are authorized to work here?",
		"You authorized to work here?", "Are you to work here?", "Are you legally?", "Will you be here?", "Will you authorized to work?",
		"Do you have the right?", "Do you have the right to work in?", "Do you have right work here?", "Do have the right to work?",
		"Do you the right to work?", "Have the right to work?", "Do you have the legal?",
		"Work", "Authorization", "Work status", "Authorization status",
		"Will you require?", "Will require sponsorship?", "Do you sponsorship?", "You need sponsorship?", "Need sponsorship?",
		"Will you require visa?", "Will you require sponsorship for?", "Will you require sponsorship for a?",
		"Will you require sponsorship to remain?", "Will you require sponsorship to work?", "Will you now?", "Do you need sponsorship now or?",
		"Do you need sponsorship or in the future?", "Do you need sponsorship in future?", "Do you need sponsorship the future?",
		"Are you authorized to work in?", "Are you authorized to work in the?", "Are you authorized to work in the country where?",
		"Are you authorized to work in the country where this job is?", "Are you authorized to work in the country where is based?",
		"Are you authorized to work in your?", "Are you authorized to work in your current?", "Are you authorized to work in your country of?",
		"Are you authorized to work in the country to which you are?", "Are you authorized to work in country?",
		"here", "in this country", "now or in the future", "in the country where this job is based", "",
	} {
		for _, options := range [][]string{nil, yesNo} {
			if namesNoPlace(question, options) {
				t.Errorf("namesNoPlace(%q, %q) = true", question, options)
			}
			if isAuthorizationKey(Classify(question)) && !OwnAnswerOnly(question, options) {
				t.Errorf("%q (options %q) is not the user's own", question, options)
			}
		}
	}
}

// A code joined to a label, and a second question after a slash or after
// nothing at all, escape no template.
func TestAJoinedCodeOrASecondQuestionIsLeftForReview(t *testing.T) {
	var rows []ownRow
	for _, question := range []string{
		"be-work-authorization",
		"in-work-authorization",
		"Are you allowed to work here / currently employed full time?",
		"Are you entitled to work here / currently employed full time?",
		"Are you allowed to work here currently employed full time?",
		"Are you entitled to work here currently employed full time?",
		"be work authorization",
		"in work authorization",
		"Work authorization in",
		"work-authorization-be",
		"Are you allowed to work here full time?",
		"Are you allowed to work full time here currently?",
		"Are you currently employed and allowed to work here?",
		"Are you allowed to work here, currently employed full time?",
		"Are you allowed to work full time currently employed here?",
		"Are you authorized to work here / currently employed full time?",
		"Are you eligible to work here / currently employed full time?",
		"Are you authorized to work here currently employed full time?",
		"Are you eligible to work here currently employed full time?",
		"Are you authorized to work here full time?",
		"Are you authorized to work full time here currently?",
		"Are you currently employed and authorized to work here?",
		"Are you authorized to work here, currently employed full time?",
		"Are you authorized to work full time currently employed here?",
		// A part said twice, out of its place, or cut short.
		"Are you authorized to work here\v?",
		"Are you authorized to work here?\x00",
		"Are you authorized to work in the country where the job is based or located?",
		"Are you authorized to work in the country in which this position is located here?",
		"Work authorization status here",
		"WORK authorization",
		"Do you now need sponsorship now?",
		"Will you require sponsorship for a visa for a work visa?",
		"Will you require sponsorship to work?",
		"Will you require sponsorship to remain?",
		"Do you have the right to work in your location full time?",
		"Are you authorized to work full time legally?",
		"Are you authorized to work full - time?",
		"Are you authorized to work full--time?",
		"Are you authorized to work full -time?",
		"Current title and work authorization",
		// Another word in a word's place.
		"Are we authorized to work here?",
		"Did you have the right to work?",
		"Do you have the right to work here here?",
		"Do you have the right to work here in this country?",
		"Are you authorized to work in your country of birth?",
		"Are you authorized to work in your country of origin?",
		"Are you authorized to work in the country where this job is advertised?",
		"Are you authorized to work in the country where this office is based?",
		"Are you authorized to work in the country to which you are relocating?",
		"Will you require sponsorship now in the future?",
	} {
		rows = append(rows, ownRow{question, yesNo}, ownRow{question, nil})
		if namesNoPlace(question, nil) || !OwnAnswerOnly(question, yesNo) {
			t.Errorf("%q is proven, or is not the user's own", question)
		}
	}
	allLeftForReview(t, &fakeBank{}, placeSubject(), rows)
}

// A years question about one skill that also asks about citizenship is the
// user's own: the skill's years do not answer it.
func TestSkillYearsRespectTheUsersOwnQuestions(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	if r := resolveOne(t, service, asked("How many years of Kubernetes experience do you have?", nil), placeSubject()); r.Answer != "4" || r.Source != SourceProfile || !r.Approved {
		t.Fatalf("the skill's years: got %q from %q", r.Answer, r.Source)
	}
	allLeftForReview(t, &fakeBank{}, placeSubject(), []ownRow{
		{"How many years of Kubernetes experience do you have as a US citizen?", nil},
		{"How many years of Kubernetes experience do you have as a US citizen?", []string{"1", "4", "7"}},
		{"How many years of Go experience do you have with work authorization in Canada?", nil},
		{"How many years of experience do you have as a permanent resident?", nil},
		{"How many years of Go experience do you have on a visa?", nil},
	})
	// The user's own answer to that very question is still theirs to reuse.
	const question = "How many years of Kubernetes experience do you have as a US citizen?"
	bank := &fakeBank{entries: []models.AnswerEntry{ownAnswer("own", question, "0")}}
	owned, provider := withProvider(bank)
	if r := resolveOne(t, owned, asked(question, nil), placeSubject()); r.Answer != "0" || r.Source != SourceBank || r.EntryID != "own" {
		t.Errorf("%q: want the user's own answer from the bank, got %q from %q", question, r.Answer, r.Source)
	}
	if provider.calls != 0 {
		t.Errorf("the provider was asked %d times", provider.calls)
	}
}
