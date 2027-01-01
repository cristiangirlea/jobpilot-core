package answers

import (
	"context"
	"slices"
	"strings"
	"testing"

	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

const (
	germanLevel     = "Sprichst du Deutsch auf B2/C1 Niveau?"
	germanResidence = "Hast du einen festen Wohnsitz in Deutschland?"
	germanSource    = "Wo bist du auf uns aufmerksam geworden?"
)

var jaNein = []string{"Ja", "Nein"}

func germanSubject(location string, languages ...string) Subject {
	return Subject{
		Profile: models.Profile{Name: "Alex Example", Location: location, Languages: languages},
		Job:     models.Job{ID: "job-1", JobInput: models.JobInput{Title: "Backend Engineer", Company: "Example GmbH"}},
	}
}

// germanAsked are the German questions the tests ask, with the key each gets.
// The comparison with the wide rules takes its exceptions from here, never
// from the patterns it checks.
var germanAsked = map[string]string{
	germanLevel:                                               KeyLanguageLevel,
	"Sprichst du Deutsch auf B2/C1-Niveau?*":                  KeyLanguageLevel,
	"<b>Sprechen Sie Deutsch auf B2 Niveau?</b>":              KeyLanguageLevel,
	"Sprechen Sie Deutsch mindestens auf B2-Niveau":           KeyLanguageLevel,
	"Sprichst du Englisch auf dem Niveau C1?":                 KeyLanguageLevel,
	"Sprichst du Englisch auf C1 Niveau?":                     KeyLanguageLevel,
	"Sprichst du Englisch auf B2/C1 Niveau?":                  KeyLanguageLevel,
	"Sprichst du Französisch auf B1 Niveau?":                  KeyLanguageLevel,
	"Sprichst du Deutsch auf A2 Niveau?":                      KeyLanguageLevel,
	"Sprichst du Deutsch auf B2 Niveau?":                      KeyLanguageLevel,
	"Sprichst du Deutsch auf C1 Niveau?":                      KeyLanguageLevel,
	"Hast du Deutschkenntnisse auf mindestens B2-Niveau?":     KeyLanguageLevel,
	"Verfügen Sie über Deutschkenntnisse auf C1 Niveau?":      KeyLanguageLevel,
	"Verfu\u0308gst du über Deutschkenntnisse auf C1 Niveau?": KeyLanguageLevel,
	"Sprichst du Deutsch?":                                    KeyLanguageLevel,

	germanResidence: KeyLocatedIn,
	"HAST DU EINEN FESTEN WOHNSITZ IN DEUTSCHLAND?":                  KeyLocatedIn,
	"Haben Sie Ihren Wohnsitz in Österreich?":                        KeyLocatedIn,
	"Haben Sie Ihren Wohnsitz in O\u0308sterreich?":                  KeyLocatedIn,
	"Wohnst du aktuell in Deutschland?":                              KeyLocatedIn,
	"Wohnst du aktuell in Deutschland, Österreich oder der Schweiz?": KeyLocatedIn,
	"Wohnst du in Deutschland oder in Frankreich?":                   KeyLocatedIn,
	"Wohnst du in Deutschland oder Frankreich?":                      KeyLocatedIn,
	"Leben Sie derzeit in der Schweiz?":                              KeyLocatedIn,
	"Leben Sie in der Europäischen Union?":                           KeyLocatedIn,
	"Lebst du in der EU?":                                            KeyLocatedIn,
	"Ist dein Wohnsitz in Berlin?":                                   KeyLocatedIn,
	"Wohnst du in Berlin?":                                           KeyLocatedIn,
	"Wohnst du in Bayern?":                                           KeyLocatedIn,
	"Wohnst du in der DACH-Region?":                                  KeyLocatedIn,
	"Wohnst du in Georgia?":                                          KeyLocatedIn,
	"Wohnst du in Georgien?":                                         KeyLocatedIn,
	"Wohnst du in Großbritannien?":                                   KeyLocatedIn,
	"Wohnst du im Vereinigten Königreich?":                           "",
	"Leben Sie in dem Vereinigten Königreich?":                       KeyLocatedIn,
	"Wohnst du in der Nähe von Berlin?":                              KeyLocatedIn,
	// Read, and then answered by no location.
	"Hast du einen festen Wohnsitz in Deutschland und eine Arbeitserlaubnis?": KeyLocatedIn,

	germanSource: KeyReferralSource,
	"Wie sind Sie auf uns aufmerksam geworden? *":                 KeyReferralSource,
	"Wie bist du auf diese Stelle aufmerksam geworden?":           KeyReferralSource,
	"Wie sind Sie auf unsere Stellenanzeige aufmerksam geworden?": KeyReferralSource,
	"Wie hast du von uns erfahren?":                               KeyReferralSource,
	"Wie haben Sie von uns erfahren?":                             KeyReferralSource,
	"Woher kennst du uns?":                                        KeyReferralSource,
}

func TestGermanQuestionsGetTheirKey(t *testing.T) {
	for question, want := range germanAsked {
		if got := Classify(question); got != want {
			t.Errorf("Classify(%q) = %q, want %q", question, got, want)
		}
	}
	// Another question, or more than one.
	for _, question := range []string{
		"Sprichst du Deutsch auf B2/C1 Niveau und Englisch auf C1 Niveau?",
		"Sprichst du Python auf C1 Niveau?",
		"Sprichst du Deutsch auf Z9 Niveau?",
		"Spricht dein Partner Deutsch auf B2 Niveau?",
		"Sprichst du Deutsch auf B2 Niveau <oder Polnisch>?",
		"Sprichst du Deutsch 日本語 auf B2 Niveau?",
		"Hat dein Partner einen festen Wohnsitz in Deutschland?",
		"Hast du einen festen Wohnsitz?",
		"Arbeitest du in Deutschland?",
		"Wohnst du in Berlin? Und wo arbeitest du?",
		"Wohnst du in Berlin? and where are you based?",
		"Wohnst du in Berlin and where are you based?",
		"Warum bist du auf Jobsuche?",
		"Wer ist auf uns aufmerksam geworden?",
		"Wie hast du von der Kündigung bei deinem letzten Arbeitgeber erfahren?",
		"Wie bist du auf uns aufmerksam geworden? Und wie bist du auf die Konkurrenz aufmerksam geworden?",
		"Wie bist du auf die Konkurrenz aufmerksam geworden?",
		"Wie bist du auf die Stelle „Backend Engineer – Experience with Go“ aufmerksam geworden?",
		"1. Wie bist du auf die Stelle „Backend Engineer – Experience with Go“ aufmerksam geworden?",
		"Frage 3) Wie hast du von der Stelle (Experience with Go) erfahren?",
		"Wo bist du auf uns aufmerksam geworden? <!-- <b>Experience with Go</b> -->",
		"Sprichst du Deutsch auf B2 Niveau? <!-- Experience with Go -->",
		"Hast du einen festen Wohnsitz in Deutschland? <!-- Experience with Go -->",
	} {
		if got := Classify(question); got != "" {
			t.Errorf("%q is read as %q", question, got)
		}
	}
	// The wide rules gave none of the source wordings another kind before.
	listed := wordings(t, germanSourceAsk.String(), 4000)
	if len(listed) < 500 {
		t.Fatalf("only %d source wordings listed", len(listed))
	}
	for _, question := range listed {
		if got, wide := Classify(question), oracleClassify(question); got != KeyReferralSource || wide != "" {
			t.Errorf("%q is read as %q, and as %q by the wide rules", question, got, wide)
		}
	}
}

func TestGermanLanguageLevelComesFromTheProfile(t *testing.T) {
	service := &Service{Bank: &fakeBank{}, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
	for _, tt := range []struct {
		question  string
		languages []string
		want      string
	}{
		{germanLevel, []string{"English (C2)", "German (C1)"}, "Ja"},
		{germanLevel, []string{"Deutsch - B2"}, "Ja"},
		{germanLevel, []string{"German (native)"}, "Ja"},
		{germanLevel, []string{"Deutsch (Muttersprache)"}, "Ja"},
		{germanLevel, []string{"German (A2)"}, "Nein"},
		{"Sprichst du Deutsch auf C1 Niveau?", []string{"German (B2)"}, "Nein"},
		{"Sprichst du Englisch auf C1 Niveau?", []string{"English (C2)", "German (A1)"}, "Ja"},
		// What the profile does not say is the user's to answer.
		{germanLevel, []string{"English (C2)"}, ""},
		{germanLevel, nil, ""},
		{germanLevel, []string{"German"}, ""},
		{germanLevel, []string{"German (fluent)"}, ""},
		{germanLevel, []string{"German (non-native)"}, ""},
		{germanLevel, []string{"German (learning, aiming for C1)"}, ""},
		{germanLevel, []string{"German (B1/B2)"}, ""},
		{germanLevel, []string{"German (A2)", "Deutsch (C1)"}, ""},
		{germanLevel, []string{"English and German (C1)"}, ""},
		{"Sprichst du Deutsch auf B2 Niveau?", []string{"German (<B2)"}, ""},
		{"Sprichst du Deutsch auf A2 Niveau?", []string{"German (≤B1)"}, ""},
		{"Sprichst du Deutsch auf C1 Niveau?", []string{"German (B2+)"}, ""},
		{germanLevel, []string{"German (C1?)"}, ""},
		{"Sprichst du Deutsch?", []string{"German (C1)"}, ""},
	} {
		for _, options := range [][]string{jaNein, nil} {
			got, err := service.Resolve(context.Background(), "u1", Question{Text: tt.question, Options: options}, germanSubject("Berlin, Germany", tt.languages...))
			if err != nil {
				t.Fatal(err)
			}
			if got.Answer != tt.want || got.Approved != (tt.want != "") || got.NeedsReview == got.Approved {
				t.Errorf("%q with %v and options %v: %q from %s, approved %v, want %q", tt.question, tt.languages, options, got.Answer, got.Source, got.Approved, tt.want)
			}
			if tt.want != "" && (got.Source != SourceProfile || !AnswersFromProfile(tt.question) ||
				!ProfileGives(tt.question, options, "", tt.want, germanSubject("Berlin, Germany", tt.languages...))) {
				t.Errorf("%q with %v: a stored fact is not recognised as one", tt.question, tt.languages)
			}
		}
	}
	// A list of levels is no yes or no, whatever its first entry is called.
	for _, options := range [][]string{{"None", "A1", "A2", "B1", "B2", "C1", "C2"}, {"None", "Yes"}, {"Nein", "A2", "B2"}, {"Nein", "No"}, {"Ja", "Nein", "Muttersprache"}} {
		for _, level := range []string{"A2", "C2"} {
			subject := germanSubject("", "German ("+level+")")
			got, err := service.Resolve(t.Context(), "u1", Question{Text: "Sprichst du Deutsch auf B2 Niveau?", Options: options}, subject)
			if err != nil || got.Answer != "" || !got.NeedsReview || ProfileGives("Sprichst du Deutsch auf B2 Niveau?", options, "", options[0], subject) {
				t.Errorf("%s answers %q from %q, %v", level, got.Answer, options, err)
			}
		}
	}
	// An option that says more than yes is not the stored fact.
	got, _ := service.Resolve(context.Background(), "u1", Question{Text: germanLevel, Options: []string{"Ja, Muttersprache", "Nein"}}, germanSubject("", "German (C1)"))
	if got.Answer != "" {
		t.Errorf("took the option %q for a level of C1", got.Answer)
	}
}

func TestGermanResidenceComesFromTheProfile(t *testing.T) {
	service := &Service{Bank: &fakeBank{}, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
	for _, tt := range []struct{ question, location, want string }{
		{germanResidence, "Berlin, Germany", "Ja"},
		{germanResidence, "Berlin, Deutschland", "Ja"},
		{germanResidence, "Lisbon, Portugal", "Nein"},
		{"Haben Sie Ihren Wohnsitz in Österreich?", "Vienna, Austria", "Ja"},
		{"Haben Sie Ihren Wohnsitz in O\u0308sterreich?", "Vienna, Austria", "Ja"},
		{"Wohnst du aktuell in Deutschland, Österreich oder der Schweiz?", "Zurich, Switzerland", "Ja"},
		{"Wohnst du in Deutschland oder in Frankreich?", "Lyon, Frankreich", "Ja"},
		{"Wohnst du in Deutschland oder Frankreich?", "Porto, Portugal", "Nein"},
		{"Lebst du in der EU?", "Porto, Portugal", "Ja"},
		{"Leben Sie in der Europäischen Union?", "Oslo, Norway", "Nein"},
		{"Wohnst du in Berlin?", "Berlin, Germany", "Ja"},
		{"Leben Sie in dem Vereinigten Königreich?", "London, United Kingdom", "Ja"},
		// A place not known here, or more than a place. Northern Ireland is not
		// in Great Britain.
		{"Wohnst du in Großbritannien?", "Belfast, United Kingdom", ""},
		{"Wohnst du in Großbritannien?", "London, United Kingdom", ""},
		{"Wohnst du in Bayern?", "Munich, Germany", ""},
		{"Wohnst du in der DACH-Region?", "Berlin, Germany", ""},
		{"Wohnst du in Georgia?", "Atlanta, USA", ""},
		{"Wohnst du in Georgien?", "Atlanta, Georgia", ""},
		{"Wohnst du in der Nähe von Berlin?", "Berlin, Germany", ""},
		{"Hast du einen festen Wohnsitz in Deutschland und eine Arbeitserlaubnis?", "Berlin, Germany", ""},
		{germanResidence, "", ""},
		{germanResidence, "Berlin", ""},
	} {
		for _, options := range [][]string{jaNein, {"Yes", "No"}, nil} {
			want := tt.want
			if len(options) > 0 && options[0] == "Yes" {
				want = map[string]string{"Ja": "Yes", "Nein": "No"}[want]
			}
			got, err := service.Resolve(context.Background(), "u1", Question{Text: tt.question, Options: options}, germanSubject(tt.location))
			if err != nil {
				t.Fatal(err)
			}
			if got.Answer != want || got.Approved != (want != "") {
				t.Errorf("%q in %q with options %v: %q from %s, want %q", tt.question, tt.location, options, got.Answer, got.Source, want)
			}
		}
	}
}

func TestGermanSourceQuestionTakesTheBankAnswer(t *testing.T) {
	const english = "How did you hear about us?"
	banked := func(question, answer string) *fakeBank {
		return &fakeBank{entries: []models.AnswerEntry{{ID: "a-1", QuestionKey: KeyReferralSource, QuestionText: question,
			QuestionNormalized: Normalize(question), Answer: answer, Scope: models.AnswerScopeGlobal, Approved: true}}}
	}
	options := []string{"LinkedIn", "Jobbörse", "Empfehlung"}
	for _, tt := range []struct {
		name, saved, answer, asked string
		options                    []string
		want, source               string
	}{
		{"the same question", germanSource, "Jobbörse", germanSource, options, "Jobbörse", SourceBank},
		{"another German wording", "Wie haben Sie von uns erfahren?", "Jobbörse", germanSource, options, "Jobbörse", SourceBankSimilar},
		{"another German wording, free text", "Wie haben Sie von uns erfahren?", "Über eine Jobbörse", germanSource, nil, "Über eine Jobbörse", SourceBankSimilar},
		{"an English answer that is an option", english, "LinkedIn", germanSource, options, "LinkedIn", SourceBankSimilar},
		{"an English answer that is none", english, "A job board", germanSource, options, "", SourceUnanswered},
		{"English text on a German form", english, "A job board", germanSource, nil, "", SourceUnanswered},
		{"German text on an English form", germanSource, "Über eine Jobbörse", english, nil, "", SourceUnanswered},
		{"an English answer in an option that says more", english, "LinkedIn", germanSource, []string{"LinkedIn – persönliche Nachricht vom Recruiter", "Jobbörse"}, "", SourceUnanswered},
		{"an English answer in a longer option", english, "LinkedIn", germanSource, []string{"LinkedIn Premium", "Jobbörse"}, "", SourceUnanswered},
		{"a German answer in an option that says more", "Wie haben Sie von uns erfahren?", "LinkedIn", germanSource, []string{"LinkedIn – persönliche Nachricht vom Recruiter", "Jobbörse"}, "", SourceUnanswered},
		{"the same question, in an option that says more", germanSource, "LinkedIn", germanSource, []string{"LinkedIn – persönliche Nachricht vom Recruiter", "Jobbörse"}, "", SourceUnanswered},
		{"another English wording, as before", "Where did you hear about this role?", "A job board", english, nil, "A job board", SourceBankSimilar},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := (&Service{Bank: banked(tt.saved, tt.answer)}).Resolve(context.Background(), "u1", Question{Text: tt.asked, Options: tt.options}, germanSubject(""))
			if err != nil {
				t.Fatal(err)
			}
			if got.Answer != tt.want || got.Source != tt.source || got.NeedsReview != (tt.want == "") || got.QuestionKey != KeyReferralSource {
				t.Errorf("got %q from %s, review %v, key %q; want %q from %s", got.Answer, got.Source, got.NeedsReview, got.QuestionKey, tt.want, tt.source)
			}
		})
	}
}

// Text that comparing drops makes another question of it, whichever has it.
func TestAGermanSourceAnswerIsForNoOtherQuestion(t *testing.T) {
	const plain, more = "Wie hast du von uns erfahren?", "Wie hast du von uns <und der Konkurrenz> erfahren?"
	const commented = "Wo bist du auf uns aufmerksam geworden? <!-- <b>Experience with Go</b> -->"
	const named = "Wie bist du auf die Stelle „Backend Engineer – Experience with Go“ aufmerksam geworden?"
	if Normalize(plain) != Normalize(more) {
		t.Fatal("the questions do not compare alike")
	}
	type reuse struct{ saved, key, asked string }
	cases := []reuse{
		{plain, KeyReferralSource, more}, {more, "", plain}, {"How did you hear about us?", KeyReferralSource, more},
		{"Describe your experience with Go", KeyTechExperience, commented}, {"Describe your experience with Go", KeyTechExperience, named},
		{"Describe your experience with Go", KeyTechExperience, "1. " + named},
		// Saved under the key the English rules gave it before.
		{named, KeyTechExperience, "Describe your experience with Go"}, {"1. " + named, KeyTechExperience, "Describe your experience with Go"},
		{commented, KeyTechExperience, "Describe your experience with Go"}, {commented, KeyReferralSource, plain},
	}
	// However the page's source writes its spaces and letters.
	for _, written := range []*strings.Replacer{
		strings.NewReplacer("Wie bist", "Wie&nbsp;bist"), strings.NewReplacer("Wie bist", "Wie&#160;bist"), strings.NewReplacer("Wie bist", "Wie&amp;nbsp;bist"),
		strings.NewReplacer("aufmerksam geworden", "aufmerksam&#x20;geworden"), strings.NewReplacer("aufmerksam", "aufmerk&shy;sam"),
		strings.NewReplacer("aufmerksam", "aufmerk\u200bsam"), strings.NewReplacer("aufmerksam geworden", "aufmerksam – geworden"), strings.NewReplacer("Wie", "&#87;ie"),
		// Or its markup.
		strings.NewReplacer("geworden", "<b>geworden</b>"), strings.NewReplacer("aufmerksam", "aufmerk<b>sam</b>"), strings.NewReplacer("geworden", "&lt;b&gt;geworden&lt;/b&gt;"),
		strings.NewReplacer("geworden", `<span title="a > b">geworden</span>`), strings.NewReplacer("Wie bist du", "<Wie bist du>", "geworden", "<b>geworden</b>"),
		strings.NewReplacer("aufmerksam geworden", "<em>GEHO\u0308RT</em>"),
		// Also between a letter and its mark.
		strings.NewReplacer("aufmerksam geworden", "geho<b>\u0308</b>rt"), strings.NewReplacer("aufmerksam geworden", "geho&lt;b&gt;\u0308rt&lt;/b&gt;"),
		strings.NewReplacer("aufmerksam geworden", "geho<!-- -->\u0308rt"), strings.NewReplacer("aufmerksam geworden", "GEHO<wbr>&#776;RT"),
		strings.NewReplacer("aufmerksam geworden", "geho\u200b\u0308rt"), strings.NewReplacer("aufmerksam geworden", "gehoert"),
	} {
		label := "1. " + written.Replace(named)
		cases = append(cases, reuse{"Describe your experience with Go", KeyTechExperience, label}, reuse{label, KeyTechExperience, "Describe your experience with Go"})
	}
	for _, tt := range cases {
		for _, options := range [][]string{nil, {"LinkedIn", "Jobbörse"}} {
			bank := &fakeBank{entries: []models.AnswerEntry{{ID: "a-1", QuestionKey: tt.key, QuestionText: tt.saved, QuestionNormalized: Normalize(tt.saved),
				Answer: "LinkedIn", Scope: models.AnswerScopeGlobal, Approved: true}}}
			got, err := (&Service{Bank: bank}).Resolve(t.Context(), "u1", Question{Text: tt.asked, Options: options}, germanSubject(""))
			if err != nil || got.Answer != "" || !got.NeedsReview {
				t.Errorf("%q with %q took %q saved for %q, %v", tt.asked, options, got.Answer, tt.saved, err)
			}
		}
	}
}

// The answer saved for a question's very text is found behind one of a narrower
// scope whose question only compares alike.
func TestAnAlikeQuestionHidesNoAnswerToTheVeryText(t *testing.T) {
	for asked, narrower := range map[string]string{
		"Wie hast du von uns erfahren? <!-- Quelle -->": "Wie hast du von uns erfahren? (optional)",
		"Wie hast du von uns erfahren? (optional)":      "Wie hast du von uns erfahren?",
		germanLevel:     germanLevel + " (optional)",
		germanResidence: germanResidence + " (optional)",
	} {
		if Normalize(asked) != Normalize(narrower) {
			t.Fatalf("%q and %q do not compare alike", asked, narrower)
		}
		entry := func(id, question, answer, scope string) models.AnswerEntry {
			return models.AnswerEntry{ID: id, QuestionKey: Classify(question), QuestionText: question, QuestionNormalized: Normalize(question), Answer: answer, Scope: scope, Approved: true}
		}
		bank := &fakeBank{entries: []models.AnswerEntry{entry("job", narrower, "Nein", models.AnswerScopeJob), entry("global", asked, "Ja", models.AnswerScopeGlobal)}}
		got, err := (&Service{Bank: bank}).Resolve(t.Context(), "u1", Question{Text: asked, Options: jaNein}, germanSubject(""))
		if err != nil || got.Answer != "Ja" || got.EntryID != "global" || !got.Approved {
			t.Errorf("%q: %q from entry %q, %v", asked, got.Answer, got.EntryID, err)
		}
		bank.entries = bank.entries[:1]
		if got, err := (&Service{Bank: bank}).Resolve(t.Context(), "u1", Question{Text: asked, Options: jaNein}, germanSubject("")); err != nil || got.Answer != "" || !got.NeedsReview {
			t.Errorf("%q took %q saved for %q, %v", asked, got.Answer, narrower, err)
		}
	}
}

// A better-used answer in the other language hides none in the question's own.
func TestAnAnswerInTheSameLanguageComesFirst(t *testing.T) {
	entry := func(id, question, answer string, used int) models.AnswerEntry {
		return models.AnswerEntry{ID: id, QuestionKey: KeyReferralSource, QuestionText: question, QuestionNormalized: Normalize(question),
			Answer: answer, Scope: models.AnswerScopeGlobal, Approved: true, UsageCount: used}
	}
	bank := &fakeBank{entries: []models.AnswerEntry{
		entry("de", germanSource, "Jobbörse", 90), entry("en", "Where did you hear about this role?", "Job board", 1)}}
	got, err := (&Service{Bank: bank}).Resolve(context.Background(), "u1", Question{Text: "How did you hear about us?", Options: []string{"Job board", "Other"}}, germanSubject(""))
	if err != nil || got.Answer != "Job board" || got.EntryID != "en" {
		t.Errorf("got %q from entry %q, %v", got.Answer, got.EntryID, err)
	}
}

// A level in one language, or one level, says nothing of another.
func TestGermanLevelTakesNoOtherAnswer(t *testing.T) {
	for _, saved := range []models.AnswerEntry{
		{QuestionKey: KeyEnglishLevel, QuestionText: "Do you speak English?", Answer: "Yes"},
		{QuestionKey: KeyLanguageLevel, QuestionText: "Sprichst du Englisch auf B2/C1 Niveau?", Answer: "Ja"},
		{QuestionKey: KeyLanguageLevel, QuestionText: "Sprichst du Deutsch auf A2 Niveau?", Answer: "Ja"},
		{QuestionText: "Sprichst du Deutsch auf B2/C1 Niveau <oder Polnisch>?", Answer: "Ja"},
	} {
		saved.ID, saved.QuestionNormalized, saved.Scope, saved.Approved = "a-1", Normalize(saved.QuestionText), models.AnswerScopeGlobal, true
		service := &Service{Bank: &fakeBank{entries: []models.AnswerEntry{saved}}, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
		got, err := service.Resolve(context.Background(), "u1", Question{Text: germanLevel, Options: jaNein}, germanSubject(""))
		if err != nil || got.Answer != "" || !got.NeedsReview {
			t.Errorf("%q answered %q from %q, %v", germanLevel, got.Answer, saved.QuestionText, err)
		}
	}
}

// An answer saved as "Yes" is the form's "Ja", for the very question it was saved for.
func TestAnApprovedYesIsTheFormsJa(t *testing.T) {
	for answer, want := range map[string]string{"Yes": "Ja", "no": "Nein", "Ja": "Ja", "Nein": "Nein", "Yes, C1": "", "A little": ""} {
		for _, question := range []string{germanLevel, germanResidence} {
			bank := &fakeBank{entries: []models.AnswerEntry{{ID: "a-1", QuestionText: question, QuestionNormalized: Normalize(question),
				Answer: answer, Scope: models.AnswerScopeGlobal, Approved: true}}}
			got, err := (&Service{Bank: bank}).Resolve(context.Background(), "u1", Question{Text: question, Options: jaNein}, germanSubject(""))
			if err != nil || got.Answer != want || got.Approved != (want != "") {
				t.Errorf("%q saved for %q: got %q, approved %v, %v; want %q", answer, question, got.Answer, got.Approved, err, want)
			}
		}
	}
	// A list of levels holds no No, whatever its first entry is called.
	for _, answer := range []string{"No", "Nein"} {
		bank := &fakeBank{entries: []models.AnswerEntry{{ID: "a-1", QuestionText: germanLevel, QuestionNormalized: Normalize(germanLevel),
			Answer: answer, Scope: models.AnswerScopeGlobal, Approved: true}}}
		got, err := (&Service{Bank: bank}).Resolve(t.Context(), "u1", Question{Text: germanLevel, Options: []string{"None", "A1", "A2", "B1", "B2", "C1", "C2"}}, germanSubject(""))
		if err != nil || got.Answer != "" || !got.NeedsReview {
			t.Errorf("%s became %q, %v", answer, got.Answer, err)
		}
	}
	// Without options the approved text is sent as it was written.
	bank := &fakeBank{entries: []models.AnswerEntry{{ID: "a-1", QuestionText: germanLevel, QuestionNormalized: Normalize(germanLevel),
		Answer: "Yes", Scope: models.AnswerScopeGlobal, Approved: true}}}
	if got, err := (&Service{Bank: bank}).Resolve(t.Context(), "u1", Question{Text: germanLevel}, germanSubject("")); err != nil || got.Answer != "Yes" || !got.Approved {
		t.Errorf("free text: %q, approved %v, %v", got.Answer, got.Approved, err)
	}
	if option, ok := MatchOption("Yes", []string{"Nein", "Ja", "Ja, mit Visum"}); !ok || option != "Ja" {
		t.Errorf("Yes chose %q", option)
	}
}

// Comparing drops what stands in angle brackets and other scripts, so a longer
// question can look like one that was answered.
func TestAGermanAnswerIsForItsVeryText(t *testing.T) {
	for saved, asked := range map[string]string{
		"Sprichst du Deutsch auf B2 Niveau?": "Sprichst du Deutsch auf B2 Niveau <oder Polnisch>?",
		germanLevel:                          "Sprichst du Deutsch 日本語 auf B2/C1 Niveau?",
		germanResidence:                      "Hast du einen festen Wohnsitz in Deutschland <und Polen>?",
	} {
		if Normalize(saved) != Normalize(asked) {
			t.Fatalf("%q and %q do not compare alike", saved, asked)
		}
		bank := &fakeBank{entries: []models.AnswerEntry{{ID: "a-1", QuestionKey: Classify(saved), QuestionText: saved, QuestionNormalized: Normalize(saved),
			Answer: "Yes", Scope: models.AnswerScopeGlobal, Approved: true}}}
		got, err := (&Service{Bank: bank}).Resolve(t.Context(), "u1", Question{Text: asked, Options: jaNein}, germanSubject(""))
		if err != nil || got.Answer != "" || !got.NeedsReview {
			t.Errorf("%q took %q saved for %q, %v", asked, got.Answer, saved, err)
		}
	}
}

// "Ja" may be a company: a name is never translated.
func TestAnEmployerNamedJaIsNoYes(t *testing.T) {
	const asked = "Current company"
	for _, name := range []string{"JA", "Yes"} {
		subject := germanSubject("")
		subject.Profile.Experiences = []models.WorkExperience{{Title: "Engineer", Company: name, Current: true}}
		bank := &fakeBank{entries: []models.AnswerEntry{{ID: "a-1", QuestionKey: KeyCurrentEmployer, QuestionText: asked, QuestionNormalized: Normalize(asked),
			Answer: name, Scope: models.AnswerScopeGlobal, Approved: true}}}
		options := map[string][]string{"JA": yesNo, "Yes": jaNein}[name]
		for _, service := range []*Service{{Bank: &fakeBank{}}, {Bank: bank}} {
			got, err := service.Resolve(t.Context(), "u1", Question{Text: asked, Options: options}, subject)
			if err != nil || got.Answer != "" {
				t.Errorf("the employer %q became %q from %s, %v", name, got.Answer, got.Source, err)
			}
		}
	}
}

func TestAGermanMultiSelect(t *testing.T) {
	for _, tt := range []struct {
		question string
		options  []string
		subject  Subject
		want     string
	}{
		{germanLevel, jaNein, germanSubject("", "German (C1)"), "Ja"},
		{germanResidence, jaNein, germanSubject("Porto, Portugal"), "Nein"},
		{germanLevel, []string{"Ja, C1", "Nein"}, germanSubject("", "German (C1)"), ""},
		{germanLevel, nil, germanSubject("", "German (C1)"), ""},
	} {
		got, err := (&Service{Bank: &fakeBank{}}).Resolve(t.Context(), "u1", Question{Text: tt.question, Kind: multiSelect, Options: tt.options}, tt.subject)
		if err != nil || got.Answer != tt.want || tt.want != "" && !slices.Equal(got.Selections, []string{tt.want}) {
			t.Errorf("%q with %q: %q, selections %q, %v; want %q", tt.question, tt.options, got.Answer, got.Selections, err, tt.want)
		}
	}
	for _, tt := range []struct {
		answer  string
		options []string
		want    []string
	}{
		{"LinkedIn, Jobbörse", []string{"LinkedIn", "Jobbörse", "Messe"}, []string{"LinkedIn", "Jobbörse"}},
		{"Messe", []string{"LinkedIn", "Messe"}, []string{"Messe"}},
		{"LinkedIn, Messe", []string{"LinkedIn", "Jobbörse"}, nil},
		{"LinkedIn", []string{"LinkedIn Premium", "LinkedIn Nachricht"}, nil},
	} {
		for saved, source := range map[string]string{germanSource: SourceBank, "Woher kennst du uns?": SourceBankSimilar, "How did you hear about us?": SourceBankSimilar} {
			bank := &fakeBank{entries: []models.AnswerEntry{{ID: "a-1", QuestionKey: KeyReferralSource, QuestionText: saved, QuestionNormalized: Normalize(saved),
				Answer: tt.answer, Scope: models.AnswerScopeGlobal, Approved: true}}}
			got, err := (&Service{Bank: bank}).Resolve(t.Context(), "u1", Question{Text: germanSource, Kind: multiSelect, Options: tt.options}, germanSubject(""))
			if err != nil || !slices.Equal(got.Selections, tt.want) || tt.want != nil && got.Source != source || tt.want == nil && got.Answer != "" {
				t.Errorf("%q saved for %q with %q: %q, selections %q from %s, %v", tt.answer, saved, tt.options, got.Answer, got.Selections, got.Source, err)
			}
		}
	}
}
