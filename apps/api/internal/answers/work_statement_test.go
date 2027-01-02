package answers

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"jobpilot/core/api/internal/models"
)

const (
	authorizedHere   = "Are you authorized to work here?"
	sponsorshipAsked = "Will you now or in the future require sponsorship for a visa?"
)

// doubtedStatements say one of the phrases the profile answers from, and
// something that takes it back or limits it.
var doubtedStatements = []string{
	"Not authorized to work",
	"not authorised to work yet",
	"NOT  AUTHORIZED  TO  WORK",
	"Unauthorized to work",
	"Un-authorised to work",
	"Non-authorized to work",
	"Ineligible to work",
	"I am not currently eligible to work",
	"I'm not legally authorized to work without a permit",
	"I don't have the right to work",
	"I don’t have the right to work",
	"I do not yet have the right to work",
	"I have no right to work",
	"No right to work, no sponsorship required",
	"Without the right to work",
	"Never authorized to work",
	"Nobody has made me eligible to work, neither here nor elsewhere",
	"Cannot claim to be eligible to work",
	"Unable to prove the right to work",
	"Lost the right to work",
	"Right to work expired",
	"Right to work pending",
	"Awaiting the right to work",
	"Will be eligible to work in June",
	"Was authorized to work",
	"Eligible to work once the permit is issued",
	"Eligible to work if sponsored",
	"Authorized to work with sponsorship",
	"Need a visa to be eligible to work",
	"Requires sponsorship to be authorized to work",
	"Sponsorship required, eligible to work after that",
	"Authorized to work in Portugal, not in any other country",
	"Authorized to work in Portugal only",
	"Authorized to work part-time",
	"Authorized to work?",
	"Cannot work without sponsorship",
	"Not able to work without sponsorship",
	"I can't start without sponsorship",
	"Unable to work without sponsorship",
	"No sponsorship required in Portugal; sponsorship required elsewhere",
	"No sponsorship required until 2028",
	"No visa required for visits, a visa is needed for work",
	"Work without sponsorship is impossible",
	"I havent the right to work",
	"I haven`t the right to work",
	"Preauthorized to work",
	"No sponsorship required now, needed later",
	"No sponsorship required now",
	"No sponsorship required for now",
	"No sponsorship required at present",
	"Currently no sponsorship required",
	"Authorized to work, does not currently require sponsorship",
	"Authorized to work with restrictions",
	"Limited right to work",
	"Right to work suspended",
	"Right to work withdrawn",
	"Provisional right to work",
	"Eligible to work starting in June",
	"Eligible to work from June",
	"Eligible to work from 2028",
	"Not  authorized\n to  work",
	"Cannot work without  sponsorship",
	"Authorized to work without sponsorship for six months",
	"Authorized To Work Without Sponsorship For Six Months",
	"No sponsorship required for the first year",
	"Right to work under appeal",
	"Right to work contested",
	"Right to work runs out in spring",
	"RIGHT TO WORK SUSPENDED",
	"Eligible to work with a visa",
	"Eligible To Work With A Visa",
	"Work Permit holder, eligible to work on that permit",
	"Authorized to work for 20 h a week",
	"Authorized to work without sponsorship for the rest of my contract",
	"Authorized to work without sponsorship for my contract",
	"Authorized to work for my employer",
	"Authorized to work in my employment",
	"Authorized to work as a contractor",
	"right to work under review",
	"Right to work: Under Review",
	"Right to Work Under Appeal",
	"RIGHT TO WORK UNDER APPEAL",
	"right to work in dispute",
	"RIGHT TO WORK IN DISPUTE",
	"Right to Work in Limbo",
	"RIGHT TO WORK IN LIMBO",
	"Right to work: Frozen",
	"Right to work in Portugal Frozen",
	"Right to work in Portugal, Frozen",
	"Frozen right to work in Portugal",
	"Eligible to work in June",
	"Eligible to work in Spring",
	"I can't work without sponsorship",
	"I can not work without sponsorship",
	"Cant work without sponsorship",
	"I am not able to work without sponsorship",
	"I can work without sponsorship until June",
	"I can work without sponsorship for a year",
	"Right to work on hold",
	"RIGHT TO WORK  ON HOLD",
	"Authorized to work with my employer",
	"Authorized to work at my employer",
	"Authorized to work within my employer",
	"Currently, no sponsorship required",
	"Currently: no visa required",
	"I currently do not require sponsorship",
	"I don't require sponsorship currently",
	"No sponsorship required in Portugal currently",
	"No sponsorship required currently in Portugal",
}

// settledStatements say the phrase outright; what they deny is a need.
var settledStatements = []string{
	"Authorized to work",
	"Authorised to work in Portugal and across the EU",
	"I am legally authorized to work in the EU",
	"EU citizen with the right to work",
	"Permanent resident, eligible to work for any employer",
	"Authorized to work without sponsorship",
	"Authorized to work without the need for visa sponsorship",
	"Authorized to work without a visa",
	"Authorized to work, no visa sponsorship needed",
	"Eligible to work, I do not need a work permit",
	"Eligible to work; I don't require visa sponsorship",
	"Eligible to work; I don’t need sponsorship",
	"Eligible to work, will not now or in the future require sponsorship",
	"Right to work, no longer need a visa",
	"Right to work with no restrictions",
	"No restrictions on the right to work",
	"No sponsorship or work permit required",
	"EU citizen, no visa required",
	"EU citizen, no work permit required",
	"Non-EU citizen, authorized to work in Portugal",
	"Authorized to work, needs no sponsorship",
	"Authorized to work, requires no visa",
	"Authorized to work, sponsorship not required",
	"Authorized to work. Sponsorship: not needed",
	"Eligible to work in this part of the EU",
	"I am authorized to work and do not and will not require sponsorship",
	"Authorized to work, no sponsorship required now or in the future",
	"Currently in Portugal, authorized to work there, no sponsorship required",
	"Unrestricted right to work",
	"Eligible to work from anywhere in the EU",
	"Eligible to work in Marseille",
	"Authorized to work without sponsorship now and in the future",
	"authorized to work in portugal and spain",
	"Citizen of Portugal, full right to work in Portugal, Spain and the rest of the EU",
	"Holder of a residence permit, authorized to work in Portugal",
	"I've the right to work in all EU member states",
	"AUTHORIZED TO WORK IN PORTUGAL",
	"Authorized to Work in Portugal",
	"I can work without sponsorship",
	"I can legally work without visa sponsorship",
	"I am authorized to work and can work without sponsorship",
	"Able to work without sponsorship",
	"Yes, I am authorized to work in the EU",
	"Authorized to work in the U.S. for any employer",
	"Authorized to work full-time",
	"Green card holder, authorized to work without sponsorship",
	"Swiss citizen, eligible to work in Portugal",
	"British/Irish dual citizen with the right to work in the UK and the EU",
	"IRISH CITIZEN, RIGHT TO WORK IN IRELAND",
	"Eligible to work in Marseille and Lyon",
	"Eligible to work in New York",
	"Eligible to work throughout the Schengen area",
	"Right to work and employment authorization in Portugal",
	"Currently based in Portugal, no visa required",
	"Authorized to work in Lucknow without sponsorship",
	"I currently have the right to work in the EU",
	"Currently authorized to work in the EU, no sponsorship required",
}

// contraryStatements deny or limit something and say none of the phrases that
// would answer a sponsorship question.
var contraryStatements = []string{
	"Requires sponsorship to be authorized to work",
	"REQUIRES  SPONSORSHIP",
	"I need sponsorship",
	"Will need a visa",
	"Student visa until June",
	"No work permit yet",
	"Not authorized to work",
	"Cannot work in the EU",
	"Authorized to work in Portugal only",
	"Work authorization tied to my current employer",
	"Employer-specific work authorization",
	"On a working holiday",
}

func statedBy(statement string) Subject {
	s := placeSubject()
	s.Profile.WorkAuthorization = statement
	return s
}

// A statement that denies or limits the phrase gives no yes and no no, and
// nothing else answers in its place.
func TestADoubtedStatementDecidesNothing(t *testing.T) {
	similar := func() *fakeBank {
		return &fakeBank{entries: []models.AnswerEntry{
			{ID: "authorized", QuestionKey: KeyAuthorization, QuestionText: "Do you have the right to work?", QuestionNormalized: "do you have the right to work",
				Answer: "Yes", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Approved: true},
			{ID: "sponsorship", QuestionKey: KeySponsorship, QuestionText: "Do you need visa sponsorship?", QuestionNormalized: "do you need visa sponsorship",
				Answer: "No", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Approved: true},
		}}
	}
	for _, statement := range doubtedStatements {
		s := statedBy(statement)
		for _, c := range []struct{ question, answer string }{{authorizedHere, "Yes"}, {sponsorshipAsked, "No"}} {
			if !oracleDecides(c.question, strings.Join(strings.Fields(statement), " ")) {
				continue
			}
			for _, options := range [][]string{yesNo, {"No", "Yes"}} {
				bank := similar()
				service, provider := withProvider(bank)
				leftForReview(t, resolveOne(t, service, asked(c.question, options), s), options)
				if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 0 {
					t.Errorf("%q, %q: %d provider calls, saved %v, touched %v", statement, c.question, provider.calls, bank.saved, bank.touched)
				}
				if ProfileGives(c.question, options, "select", c.answer, s) {
					t.Errorf("%q still gives %q to %q", statement, c.answer, c.question)
				}
				s.Documents.Answers = map[string]string{"Work authorization.": "Yes"}
				leftForReview(t, resolveOne(t, withoutProvider(nil), asked(c.question, options), s), options)
			}
			if ProfileGives(c.question, nil, "", c.answer, s) {
				t.Errorf("%q still gives %q to %q as free text", statement, c.answer, c.question)
			}
			bank := similar()
			service, provider := withProvider(bank)
			r := resolveOne(t, service, asked(c.question, nil), s)
			if c.question == authorizedHere {
				// Where the form takes any text, the statement answers as it stands.
				if r.Answer != strings.TrimSpace(statement) || r.Source != SourceProfile {
					t.Errorf("%q: want the statement itself, got %q from %q", statement, r.Answer, r.Source)
				}
			} else {
				leftForReview(t, r, nil)
			}
			if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 0 {
				t.Errorf("%q, %q: %d provider calls, saved %v, touched %v", statement, c.question, provider.calls, bank.saved, bank.touched)
			}
		}
	}
}

// A statement that speaks against an answer keeps an answer to a similar
// question and the provider from giving it, and the user's own answer stands.
func TestAContraryStatementTakesNoSimilarAnswer(t *testing.T) {
	entry := func(id, text, answer string) models.AnswerEntry {
		return models.AnswerEntry{ID: id, QuestionKey: KeySponsorship, QuestionText: text, QuestionNormalized: Normalize(text),
			Answer: answer, RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Approved: true}
	}
	for _, statement := range contraryStatements {
		bank := &fakeBank{entries: []models.AnswerEntry{entry("similar", "Do you need visa sponsorship?", "No")}}
		service, provider := withProvider(bank)
		for _, options := range [][]string{yesNo, nil} {
			leftForReview(t, resolveOne(t, service, asked(sponsorshipAsked, options), statedBy(statement)), options)
		}
		right := entry("right", "Do you have the right to work?", "Yes")
		right.QuestionKey = KeyAuthorization
		bank.entries = append(bank.entries, right)
		s := statedBy(statement)
		s.Documents.Answers = map[string]string{"Work authorization.": "Yes"}
		leftForReview(t, resolveOne(t, service, asked(authorizedHere, yesNo), s), yesNo)
		leftForReview(t, resolveOne(t, withoutProvider(nil), asked(authorizedHere, yesNo), s), yesNo)
		if provider.calls != 0 || len(bank.saved) != 0 || len(bank.touched) != 0 {
			t.Errorf("%q: %d provider calls, saved %v, touched %v", statement, provider.calls, bank.saved, bank.touched)
		}
		bank.entries = append(bank.entries, entry("own", sponsorshipAsked, "Yes"))
		if r := resolveOne(t, service, asked(sponsorshipAsked, yesNo), statedBy(statement)); r.Answer != "Yes" || r.EntryID != "own" || !r.Approved {
			t.Errorf("%q: want the user's own Yes, got %+v", statement, r)
		}
	}
	for _, statement := range []string{"", "EU citizen", "Swiss citizen living in Portugal", "Authorized to work in Portugal"} {
		bank := &fakeBank{entries: []models.AnswerEntry{entry("similar", "Do you need visa sponsorship?", "No")}}
		if r := resolveOne(t, withoutProvider(bank), asked(sponsorshipAsked, yesNo), statedBy(statement)); r.Answer != "No" || r.Source != SourceBankSimilar {
			t.Errorf("%q: want the similar answer, got %+v", statement, r)
		}
	}
}

// What holds today answers a question about today, and none about the future.
func TestAPresentStatementAnswersOnlyThePresent(t *testing.T) {
	for _, statement := range []string{"I am currently authorized to work without sponsorship", "Currently eligible to work in the EU without visa sponsorship",
		"Currently authorized to work in the U.S. without sponsorship", "Currently authorized to work in Portugal and require no sponsorship"} {
		service := withoutProvider(&fakeBank{})
		if r := resolveOne(t, service, asked(authorizedHere, yesNo), statedBy(statement)); r.Answer != "Yes" || !r.Approved {
			t.Errorf("%q: want Yes, got %+v", statement, r)
		}
		leftForReview(t, resolveOne(t, service, asked(sponsorshipAsked, yesNo), statedBy(statement)), yesNo)
	}
}

func TestASettledStatementDecides(t *testing.T) {
	service := withoutProvider(&fakeBank{})
	for _, statement := range settledStatements {
		for _, c := range []struct{ question, want string }{{authorizedHere, "Yes"}, {sponsorshipAsked, "No"}} {
			if !oracleDecides(c.question, statement) {
				continue
			}
			for _, options := range [][]string{nil, yesNo} {
				r := resolveOne(t, service, asked(c.question, options), statedBy(statement))
				if r.Answer != c.want || r.Source != SourceProfile || !r.Approved || r.NeedsReview {
					t.Errorf("%q, %q (options %q): want %q from the profile, got %q from %q", statement, c.question, options, c.want, r.Answer, r.Source)
				}
			}
		}
	}
}

// The user's own approved answer to the very question still answers it, and
// one to a question that only compares alike does not.
func TestADoubtedStatementLeavesTheUsersOwnAnswer(t *testing.T) {
	for _, c := range []struct{ question, statement, own, other string }{
		{authorizedHere, "Not authorized to work", "No", "Yes"},
		{sponsorshipAsked, "Cannot work without sponsorship", "Yes", "No"},
	} {
		entry := func(id, text, answer string) models.AnswerEntry {
			return models.AnswerEntry{ID: id, QuestionKey: Classify(c.question), QuestionText: text, QuestionNormalized: Normalize(c.question),
				Answer: answer, RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Approved: true}
		}
		for _, alike := range []string{c.question + " (required)", strings.TrimSuffix(c.question, "?") + " (日本)?"} {
			if Normalize(alike) != Normalize(c.question) {
				t.Fatalf("%q does not compare alike", alike)
			}
			bank := &fakeBank{entries: []models.AnswerEntry{entry("alike", alike, c.other)}}
			leftForReview(t, resolveOne(t, withoutProvider(bank), asked(c.question, yesNo), statedBy(c.statement)), yesNo)
			if len(bank.touched) != 0 {
				t.Errorf("%q: touched %v", alike, bank.touched)
			}
			bank.entries = append(bank.entries, entry("own", c.question, c.own))
			r := resolveOne(t, withoutProvider(bank), asked(c.question, yesNo), statedBy(c.statement))
			if r.Answer != c.own || r.Source != SourceBank || !r.Approved || r.EntryID != "own" {
				t.Errorf("want the user's own %q, got %+v", c.own, r)
			}
		}
	}
}

// However a statement is put together, it decides only where the phrase
// search alone did: reading the rest of it can only take an answer away.
func TestReadingTheRestOfAStatementOnlyTakesAnswersAway(t *testing.T) {
	parts := []string{"", "not", "no", "I don't", "without", "a", "need", "require", "visa", "sponsorship", "no sponsorship", "authorized to work", "right to work",
		"no visa required", "no work permit required", "required", ",", "or", "in Portugal", "without sponsorship"}
	var decided atomic.Bool
	var seen sync.Map
	t.Run("all", func(t *testing.T) {
		for _, a := range parts {
			t.Run(a, func(t *testing.T) {
				t.Parallel()
				for _, b := range parts {
					for _, c := range parts {
						for _, d := range parts {
							statement := strings.Join(strings.Fields(strings.Join([]string{a, b, c, d}, " ")), " ")
							if _, again := seen.LoadOrStore(statement, true); again {
								continue
							}
							// Where the search said yes, either outcome is right, so
							// only whether any statement still does is looked at.
							p := models.Profile{WorkAuthorization: statement}
							if !oracleDecides(authorizedHere, statement) {
								if answer, _ := profileAnswer(KeyAuthorization, p); answer == "Yes" {
									t.Fatalf("%q now answers Yes", statement)
								}
							} else if !decided.Load() {
								if answer, _ := profileAnswer(KeyAuthorization, p); answer == "Yes" {
									decided.Store(true)
								}
							}
							if answer, ok := profileAnswer(KeySponsorship, p); ok && (answer != "No" || !oracleDecides(sponsorshipAsked, statement)) {
								t.Fatalf("%q now answers sponsorship with %q", statement, answer)
							}
						}
					}
				}
			})
		}
	})
	if !decided.Load() {
		t.Fatal("no statement decided anything")
	}
}

// oracleDecides is the search for a phrase anywhere in the statement.
func oracleDecides(question, statement string) bool {
	phrases := []string{"no sponsorship", "without sponsorship", "not require sponsorship", "no visa required", "no work permit required"}
	if question == authorizedHere {
		phrases = []string{"authorized to work", "authorised to work", "eligible to work", "right to work", "no sponsorship", "no visa required", "no work permit required"}
	}
	for _, phrase := range phrases {
		if strings.Contains(strings.ToLower(statement), phrase) {
			return true
		}
	}
	return false
}
