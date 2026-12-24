package answers

import (
	"context"
	"slices"
	"testing"

	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

func role(company string, current bool) models.WorkExperience {
	return models.WorkExperience{Title: "Engineer", Company: company, StartDate: "Jan 2020", Current: current}
}

// The current employer is the one company of the roles marked current. With
// none, or with two, the question is left for the candidate and no provider
// is asked.
func TestCurrentEmployerNeedsExactlyOneCurrentCompany(t *testing.T) {
	cases := []struct {
		name        string
		experiences []models.WorkExperience
		options     []string
		want        string
	}{
		{"one current role", []models.WorkExperience{role("Contoso", false), role("Northwind", true)}, nil, "Northwind"},
		{"two current roles at one company", []models.WorkExperience{role("Northwind", true), role(" northwind ", true)}, nil, "Northwind"},
		{"one current role and an option for it", []models.WorkExperience{role("Northwind", true)}, []string{"Contoso", "Northwind"}, "Northwind"},
		{"history with no current role", []models.WorkExperience{role("Contoso", false), role("Northwind", false)}, nil, ""},
		{"no history", nil, nil, ""},
		{"two current companies", []models.WorkExperience{role("Contoso", true), role("Northwind", true)}, nil, ""},
		{"two current companies, the other way round", []models.WorkExperience{role("Northwind", true), role("Contoso", true)}, nil, ""},
		{"a current role with no company and an ended one", []models.WorkExperience{role("", true), role("Contoso", false)}, nil, ""},
		{"a current role with no company and a current one with", []models.WorkExperience{role(" ", true), role("Northwind", true)}, nil, ""},
		{"a current role with a company and one with none", []models.WorkExperience{role("Northwind", true), role("", true)}, nil, ""},
		{"an option that only holds the name", []models.WorkExperience{role("Star", true)}, []string{"Northstar", "Contoso"}, ""},
		{"an option that says more than the name", []models.WorkExperience{role("Star", true)}, []string{"Star Group", "Contoso"}, ""},
		{"an option that differs in punctuation", []models.WorkExperience{role("Star", true)}, []string{"Star!", "Contoso"}, ""},
		{"the name's own option beside one that holds it", []models.WorkExperience{role("Star", true)}, []string{"Northstar", " STAR "}, " STAR "},
		{"one current role and no option for it", []models.WorkExperience{role("Northwind", true)}, []string{"Contoso", "Fabrikam"}, ""},
	}
	for _, c := range cases {
		for _, question := range []string{"Current employer", "Current company", "What is the name of your current company?", "Present employer"} {
			bank := &fakeBank{}
			service := &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
			s := subject()
			s.Profile.Experiences = c.experiences
			resolution, err := service.Resolve(context.Background(), "u1", Question{Text: question, Options: c.options}, s)
			if err != nil {
				t.Fatal(err)
			}
			if c.want != "" {
				if resolution.Answer != c.want || resolution.Source != SourceProfile || !resolution.Approved || resolution.NeedsReview {
					t.Errorf("%s, %q: want %q from the profile, approved, got %+v", c.name, question, c.want, resolution)
				}
				continue
			}
			if resolution.Answer != "" || resolution.Source != SourceUnanswered || !resolution.NeedsReview || resolution.Approved {
				t.Errorf("%s, %q: want it left for the candidate, got %+v", c.name, question, resolution)
			}
			if len(bank.saved) != 0 {
				t.Errorf("%s, %q: a draft was saved: %+v", c.name, question, bank.saved)
			}
		}
	}
}

// An application prepared while the profile gave one employer does not carry
// that name once the profile gives none.
func TestAPreparedEmployerNameNeedsTheOneCurrentCompany(t *testing.T) {
	s := subject()
	for _, c := range []struct {
		experiences []models.WorkExperience
		want        bool
	}{
		{[]models.WorkExperience{role("Northwind", true), role("Contoso", false)}, true},
		{[]models.WorkExperience{role("Northwind", false)}, false},
		{[]models.WorkExperience{role("Northwind", true), role("Contoso", true)}, false},
	} {
		s.Profile.Experiences = c.experiences
		if got := ProfileGives("Current employer", nil, "text", "Northwind", s); got != c.want {
			t.Errorf("ProfileGives with %+v = %v, want %v", c.experiences, got, c.want)
		}
	}
}

// What the candidate approved as their employer still answers when the
// history does not: for this very question, or for another wording of it.
func TestCurrentEmployerWithoutOneCurrentCompanyTakesTheApprovedAnswer(t *testing.T) {
	s := subject()
	s.Profile.Experiences = []models.WorkExperience{role("Contoso", true), role("Northwind", true)}
	for _, c := range []struct {
		name, saved, source string
	}{
		{"the same question", "Current employer", SourceBank},
		{"another wording", "Current company", SourceBankSimilar},
	} {
		bank := &fakeBank{entries: []models.AnswerEntry{{
			ID: "e1", QuestionKey: KeyCurrentEmployer, QuestionText: c.saved, QuestionNormalized: Normalize(c.saved),
			Answer: "Northwind", Approved: true, Scope: models.AnswerScopeGlobal,
		}}}
		service := &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
		resolution, err := service.Resolve(context.Background(), "u1", Question{Text: "Current employer"}, s)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != "Northwind" || resolution.Source != c.source || !resolution.Approved {
			t.Errorf("%s: want the approved answer, source %q, got %+v", c.name, c.source, resolution)
		}
	}
}

// An approved name is given to no option that only holds it, whichever wording
// it was approved for.
// A name with a comma in it is one option, never two that spell it together.
func TestAnEmployerNameIsNeverTwoOptions(t *testing.T) {
	const name = "Smith, Jones"
	for _, c := range []struct {
		options []string
		want    string
	}{
		{[]string{"Smith", "Jones", "Contoso"}, ""},
		{[]string{"Jones", "Smith"}, ""},
		{[]string{"Smith, Jones", "Contoso"}, name},
		{[]string{"Smith", "Smith, Jones", "Jones"}, name},
		{nil, name},
	} {
		for _, saved := range []string{"", "Current employer", "Current company"} {
			s := subject()
			s.Profile.Experiences = nil
			bank := &fakeBank{}
			if saved == "" {
				s.Profile.Experiences = []models.WorkExperience{{Company: name, Current: true}}
			} else {
				bank.entries = []models.AnswerEntry{{
					ID: "e1", QuestionKey: KeyCurrentEmployer, QuestionText: saved, QuestionNormalized: Normalize(saved),
					Answer: name, Approved: true, Scope: models.AnswerScopeGlobal,
				}}
			}
			service := &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
			got, err := service.Resolve(context.Background(), "u1", Question{Text: "Current employer", Kind: "multiselect", Options: c.options}, s)
			if err != nil {
				t.Fatal(err)
			}
			if got.Answer != c.want || got.NeedsReview != (c.want == "") {
				t.Errorf("saved for %q, %q: got %+v, want %q", saved, c.options, got, c.want)
			}
			if one := c.want != ""; one != slices.Equal(got.Selections, []string{name}) || !one && got.Selections != nil {
				t.Errorf("saved for %q, %q: got the selections %q", saved, c.options, got.Selections)
			}
		}
	}
}

func TestAnApprovedEmployerNameFitsOnlyTheSameOption(t *testing.T) {
	s := subject()
	s.Profile.Experiences = nil
	for _, saved := range []string{"Current employer", "Current company"} {
		for _, c := range []struct {
			options []string
			kind    string
			want    string
		}{
			{[]string{"Northstar", "Contoso"}, "select", ""},
			{[]string{"Star Group", "Contoso"}, "select", ""},
			{[]string{"Northstar", "Contoso"}, "multiselect", ""},
			{[]string{"Northstar", "star"}, "select", "star"},
		} {
			bank := &fakeBank{entries: []models.AnswerEntry{{
				ID: "e1", QuestionKey: KeyCurrentEmployer, QuestionText: saved, QuestionNormalized: Normalize(saved),
				Answer: "Star", Approved: true, Scope: models.AnswerScopeGlobal,
			}}}
			service := &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
			got, err := service.Resolve(context.Background(), "u1", Question{Text: "Current employer", Kind: c.kind, Options: c.options}, s)
			if err != nil {
				t.Fatal(err)
			}
			if got.Answer != c.want || got.Approved != (c.want != "") || got.NeedsReview != (c.want == "") || len(bank.saved) != 0 {
				t.Errorf("saved for %q, %s %q: got %+v, want %q", saved, c.kind, c.options, got, c.want)
			}
		}
	}
}

// aboutTheEmployer mention the current company, employer or organisation and
// are neither a label for its name nor a notice question.
var aboutTheEmployer = []string{
	"Why are you interested in this role over your current company?",
	"What makes you a good fit, and what does your current company do?",
	// Tenure, in the wordings three earlier attempts at a tenure rule misread.
	"How many years have you worked at your current company?",
	"How many years of experience do you have at your current company?",
	"How many years of experience do you have with your current employer?",
	"How many years at your current employer?",
	"How long with your current employer?",
	"How long have you been at your current company?",
	"How long have you been employed by your present employer?",
	"Current company - how long have you been there?",
	"Years with current organisation",
	"Your current employer — how long have you known your supervisor?",
	// Something else about the employer.
	"Current employer notice period",
	"Current employer email address",
	"Current employer's phone number",
	"Current employer phone",
	"Current company website",
	"Current company size",
	"Current organization",
	"Current or most recent employer",
	"Employer (current)",
	"Which company do you currently work for?",
	"Name of the organisation you presently work for",
	"What is the name of your current company and why are you leaving?",
	"Why do you want to leave your current company?",
	"Why are you leaving your current employer?",
	"Why are you leaving your current employer? No cover letter needed.",
	"How long is your notice period at your current company?",
	"What is your salary at your current company?",
	"Are you subject to any post-employment restrictions with your current company?",
	"Have you previously worked at your current company's competitors?",
	"Do you have experience with Go at your current company?",
	"Describe a time you disagreed with a decision at your current company.",
	"What are you best at in your current organisation?",
	// Text comparing drops does not hide the mention.
	"Current employer 日本",
	"Current company <b>website</b>",
	"How many years of experience do you have <at your current employer>?",
	"How many years of experience do you have <at your current\u200bemployer>?",
	"How many years of experience do you have <at your current\u200bem<wbr>ployer>?",
	"How many years of experience do you have <at your cur<WBR/>rent employer>?",
	`Why are you interested in this role <over your cur<wbr class="a > b">rent employer>?`,
	`Why are you leaving <your cur<wbr class = "a">rent employer>? No cover letter needed.`,
	`Why are you leaving <your cur<wbr hidden>rent employer>? No cover letter needed.`,
	`Why are you leaving <your cur<b class = 'a' hidden>rent</b> employer>? No cover letter needed.`,
	`Why are you leaving <your cur<i a"b>rent</i> employer>? No cover letter needed.`,
	`Why are you leaving <a firm that is current>, an em<wbr hidden>ployer? No cover letter needed.`,
	`Why are you leaving <a current role> at this em<span class = "x">ployer</span>? No cover letter needed.`,
	`Why are you leaving <a current role> at this em<span hidden>ployer</span>? No cover letter needed.`,
	`Why are you leaving <an employer> in <a cur&#8203;rent role>? No cover letter needed.`,
	`Why leave a cur<b>rent</b> role with <an employer>? No cover letter needed.`,
	`Why leave a current role with an em<b>ployer</b>? No cover letter needed.`,
	`Why leave <a firm, your> em<wbr hidden>ployer? No cover letter needed.`,
	"How many years of experience do you have <at your cur<b>rent</b> employer>?",
	"How many years of experience do you have <at your cur<!-- x -->rent employer>?",
	"How many years of experience do you have &lt;at your current&#8203;<i>emp</i>loyer&gt;?",
	"How many years of experience do you have at your current em\u00adployer?",
	"How many years of experience do you have with your employer?",
	"How many years of experience do you have at your <b>employer</b>?",
	"How many years of experience do you have at your&nbsp;employer?",
	"How many years of experience do you have at your\u00a0employer?",
	"How many years of experience do you have at your<br>employer?",
	"How many years of experience do you have at your current em<b>ploy</b>er?",
	"How many years of experience do you have at your<br>em<b>ploy</b>er?",
	"How many years of experience do you have at your<br>cur<i>rent</i><br>com<b>pany</b>?",
	"How many years of experience do you have at y<b>our</b><p>or<i>gani</i>sation</p>?",
	`How many years of experience do you have at your<br>em<span title="&gt; details">ploy</span>er?`,
	`How many years of experience do you have at your<br>em<span title="> details">ploy</span>er?`,
	"How many years of experience do you have at your<br>em<!-- > details -->ployer?",
	"How many years of experience do you have at your&lt;br&gt;em&lt;b&gt;ploy&lt;/b&gt;er?",
	"How many years of experience do you have at your ｅｍｐｌｏｙｅｒ?",
	// Mixed with a question another rule reads.
	"Are you based in the same city as your current employer?",
	"Current title at your current employer",
	"Country of residence of your current employer",
	"How many years have you used Go at your current company?",
	"How many years of experience do you have at the company you currently work for?",
}

// A question that mentions the current employer takes only the candidate's
// approved answer to that very question: no stored fact, no answer approved
// for another wording, no provider and no template wording.
func TestQuestionsAboutTheCurrentEmployerTakeOnlyTheirOwnApprovedAnswer(t *testing.T) {
	s := subject()
	s.Profile.Phone, s.Profile.SalaryExpectation, s.Profile.Currency = "+40 700 000 001", 90000, "EUR"
	s.Profile.Experiences = []models.WorkExperience{role("Northwind", true)}
	s.Documents = models.Documents{CoverLetter: "template wording", Answers: map[string]string{}}
	for _, asked := range []string{"Why are you interested in this role?", "Why are you a good fit?"} {
		s.Documents.Answers[asked] = "template wording"
	}
	// The first two hold a question the template wording answers.
	for _, question := range aboutTheEmployer[:2] {
		if _, ok := templateAnswer(looseKey(question), s.Documents); !ok {
			t.Errorf("%q: no template wording to withhold", question)
		}
	}
	for _, question := range aboutTheEmployer {
		if key := Classify(question); key != "" || !ReadInPart(question) || TakesSimilar(question) {
			t.Errorf("%q: key %q, read in part %v, takes similar %v; want no key and only its own answer", question, key, ReadInPart(question), TakesSimilar(question))
		}
		other := models.AnswerEntry{
			ID: "other", QuestionKey: looseKey(question), QuestionText: "Another wording", QuestionNormalized: "another wording",
			Answer: "approved for another question", Approved: true, Scope: models.AnswerScopeGlobal,
		}
		bank := &fakeBank{entries: []models.AnswerEntry{other}}
		service := &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
		resolution, err := service.Resolve(context.Background(), "u1", Question{Text: question}, s)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != "" || resolution.Source != SourceUnanswered || !resolution.NeedsReview || resolution.Approved {
			t.Errorf("%q: want it left for the candidate, got %+v", question, resolution)
		}
		if len(bank.saved) != 0 {
			t.Errorf("%q: a draft was saved: %+v", question, bank.saved)
		}

		// Their own approved answer to this very question is reused.
		own := models.AnswerEntry{
			ID: "own", QuestionKey: looseKey(question), QuestionText: question, QuestionNormalized: Normalize(question),
			Answer: "my own answer", Approved: true, Scope: models.AnswerScopeGlobal,
		}
		bank = &fakeBank{entries: []models.AnswerEntry{own}}
		service = &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
		resolution, err = service.Resolve(context.Background(), "u1", Question{Text: question}, s)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != "my own answer" || resolution.Source != SourceBank || !resolution.Approved {
			t.Errorf("%q: want the candidate's own approved answer, got %+v", question, resolution)
		}

		// One saved for other text that compares equal is not theirs to this one.
		own.QuestionText = question + " <of your referee>"
		bank = &fakeBank{entries: []models.AnswerEntry{own}}
		service = &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
		resolution, err = service.Resolve(context.Background(), "u1", Question{Text: question}, s)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != "" || resolution.Source != SourceUnanswered {
			t.Errorf("%q: answered from an answer saved for other text: %+v", question, resolution)
		}
	}
}

// The label for the employer's name and the notice question are read before
// the mention counts, so they keep their stored facts.
func TestTheEmployerNameAndTheNoticePeriodKeepTheirFacts(t *testing.T) {
	s := subject()
	s.Profile.Experiences = []models.WorkExperience{role("Northwind", true)}
	service := &Service{Bank: &fakeBank{}, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
	for _, c := range []struct{ question, key, want string }{
		{"Current employer", KeyCurrentEmployer, "Northwind"},
		{"Present employer", KeyCurrentEmployer, "Northwind"},
		{"Who is your current employer?", KeyCurrentEmployer, "Northwind"},
		{"Current company / organisation", KeyCurrentEmployer, "Northwind"},
		{"Current company notice period", KeyNotice, "30 days"},
		{"What is your notice period at your current company?", KeyNotice, "30 days"},
		{"How much notice do you need to give your current employer?", KeyNotice, "30 days"},
		{"Notice period with your current employer", KeyNotice, "30 days"},
	} {
		if ReadInPart(c.question) || !TakesSimilar(c.question) {
			t.Errorf("%q is held back to its own answer", c.question)
		}
		resolution, err := service.Resolve(context.Background(), "u1", Question{Text: c.question}, s)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.QuestionKey != c.key || resolution.Answer != c.want || resolution.Source != SourceProfile || !resolution.Approved {
			t.Errorf("%q: want %q from the profile under %q, got %+v", c.question, c.want, c.key, resolution)
		}
	}
}

// Text in another script, or a mark no reader sees, may stand against a word
// of the mention or inside one.
func TestTheMentionIsReadBesideOtherScriptsAndUnseenMarks(t *testing.T) {
	for _, question := range []string{
		"Years of experience, Current employer電話",
		"Years of experience at 電話current company",
		"Years of experience at your current\u200bemployer",
		"Years of experience at your current emp\u200bloyer",
		"Years of experience at your\u00adcompany",
		"Years of experience at your current&#8203;employer",
		`Years of experience at your<br>em<span title="&quot;&gt; x">ploy</span>er`,
	} {
		if !EmployerQuestion(question) {
			t.Errorf("%q is not read as about the current employer", question)
		}
	}
	for _, question := range []string{
		"What’s your experience representing a company?",
		"Describe a presentation you gave – to a company or a school…",
		"Company\u00a0presentation",
	} {
		if AboutCurrentEmployer(question) {
			t.Errorf("%q is read as about the current employer", question)
		}
	}
}

// A company, or the present, in a question that is not about the current
// employer leaves it as it was.
func TestQuestionsThatDoNotMentionTheCurrentEmployer(t *testing.T) {
	for _, question := range []string{
		"Why do you want to work at this company?",
		"Why our company?",
		"Previous company",
		"Company website",
		"Most recent employer",
		"Have you previously worked at Northwind?",
		"What is your current salary?",
		"Current title",
		"Are you currently a student?",
		"How many years of experience do you have?",
		"Tell us about yourself.",
	} {
		if got := AboutCurrentEmployer(question); got {
			t.Errorf("AboutCurrentEmployer(%q) = true", question)
		}
	}
	// A draft is still written for such a question.
	provider := &countingProvider{}
	service := &Service{Bank: &fakeBank{}, LLM: llm.New(provider, nil, 0, 0)}
	resolution, err := service.Resolve(context.Background(), "u1", Question{Text: "Why do you want to work at this company?"}, subject())
	if err != nil {
		t.Fatal(err)
	}
	if provider.calls != 1 || resolution.Answer == "" || !resolution.NeedsReview {
		t.Errorf("want one draft held for review, got %d calls and %+v", provider.calls, resolution)
	}
}

// An answer about the current employer, saved under a key before such
// questions lost theirs, is no answer to another question of that kind.
func TestAnAnswerAboutTheCurrentEmployerIsNotReusedByKind(t *testing.T) {
	s := subject()
	s.Profile.YearsExperience = 0
	for _, c := range []struct{ key, saved, asked string }{
		{KeyYearsExperience, "How many years of experience do you have at your current company?", "How many years of professional experience do you have?"},
		{KeyCurrentEmployer, "Current employer notice period", "Current company"},
	} {
		entry := func(id, text, answer string) models.AnswerEntry {
			return models.AnswerEntry{ID: id, QuestionKey: c.key, QuestionText: text, QuestionNormalized: Normalize(text), Answer: answer, Approved: true, Scope: models.AnswerScopeGlobal}
		}
		bank := &fakeBank{entries: []models.AnswerEntry{entry("old", c.saved, "about the employer")}}
		service := &Service{Bank: bank, LLM: llm.New(nil, nil, 0, 0)}
		resolution, err := service.Resolve(context.Background(), "u1", Question{Text: c.asked}, s)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != "" || resolution.Source != SourceUnanswered {
			t.Errorf("%q answered from %q: %+v", c.asked, c.saved, resolution)
		}
		// Nor does it hand its place to an answer that ranked behind it.
		behind := entry("right", "Another wording", "of the kind")
		bank.entries[0].Scope, bank.entries[0].UsageCount = models.AnswerScopeJob, 1
		bank.entries = append(bank.entries, behind)
		resolution, err = service.Resolve(context.Background(), "u1", Question{Text: c.asked}, s)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != "" || resolution.Source != SourceUnanswered {
			t.Errorf("%q: answered by the runner-up: %+v", c.asked, resolution)
		}
		// Where the answer of the kind ranks first, it is reused as before.
		bank.entries[0].Scope, bank.entries[1].Scope = models.AnswerScopeGlobal, models.AnswerScopeJob
		resolution, err = service.Resolve(context.Background(), "u1", Question{Text: c.asked}, s)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.EntryID != "right" || resolution.Source != SourceBankSimilar {
			t.Errorf("%q: want the answer saved for its kind, got %+v", c.asked, resolution)
		}
	}
}

// Comparing drops text in angle brackets, so a question about the employer can
// compare like one that is not. Neither takes the other's answer.
func TestAnAnswerAboutTheCurrentEmployerIsNotGivenToAQuestionThatComparesAlike(t *testing.T) {
	s := subject()
	s.Profile.YearsExperience = 0
	s.Profile.Experiences = []models.WorkExperience{role("Contoso", false)}
	for _, c := range []struct{ saved, asked string }{
		{"How many years of experience do you have <at your current employer>?", "How many years of experience do you have?"},
		{"How many years of experience do you have?", "How many years of experience do you have <at your current employer>?"},
		{"How many years of experience do you have <at your current\u200bemployer>?", "How many years of experience do you have?"},
		{"How many years of experience do you have?", "How many years of experience do you have <at your current\u200bemployer>?"},
		{"Current employer <notice period>", "Current employer"},
		{"Current employer", "Current employer <notice period>"},
	} {
		if Normalize(c.saved) != Normalize(c.asked) {
			t.Fatalf("%q and %q must compare alike", c.saved, c.asked)
		}
		bank := &fakeBank{entries: []models.AnswerEntry{{
			ID: "e1", QuestionKey: looseKey(c.saved), QuestionText: c.saved, QuestionNormalized: Normalize(c.saved),
			Answer: "30", Approved: true, Scope: models.AnswerScopeGlobal,
		}}}
		service := &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
		resolution, err := service.Resolve(context.Background(), "u1", Question{Text: c.asked}, s)
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != "" || resolution.Source != SourceUnanswered || len(bank.saved) != 0 {
			t.Errorf("%q answered from %q: %+v", c.asked, c.saved, resolution)
		}
	}
}

// Looking past an answer that only compares alike finds the one saved for the
// question, or none: it never goes on to an answer of the same kind.
func TestNoSimilarAnswerFollowsOneThatOnlyComparesAlike(t *testing.T) {
	const asked, alike = "How many years of experience do you have?", "How many years of experience do you have <at your current employer>?"
	s := subject()
	s.Profile.YearsExperience = 0
	for _, c := range []struct{ own, want, source string }{
		{"7", "", SourceUnanswered},
		{"5", "5", SourceBank},
		{"", "", SourceUnanswered},
	} {
		row := func(id, key, question, answer string) models.AnswerEntry {
			return models.AnswerEntry{ID: id, QuestionKey: key, QuestionText: question, QuestionNormalized: Normalize(question), Answer: answer, Approved: true, Scope: models.AnswerScopeJob}
		}
		bank := &fakeBank{entries: []models.AnswerEntry{
			row("alike", "", alike, "3"),
			row("similar", KeyYearsExperience, "Years of professional experience", "5"),
		}}
		if c.own != "" {
			bank.entries = append(bank.entries, row("own", KeyYearsExperience, asked, c.own))
			bank.entries[2].Scope = models.AnswerScopeGlobal
		}
		service := &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
		got, err := service.Resolve(context.Background(), "u1", Question{Text: asked, Options: []string{"3", "5"}}, s)
		if err != nil {
			t.Fatal(err)
		}
		if got.Answer != c.want || got.Source != c.source || got.Approved != (c.want != "") || c.want != "" && got.EntryID != "own" {
			t.Errorf("own answer %q: got %+v, want %q from %s", c.own, got, c.want, c.source)
		}
	}
}

// An answer found past one that only compares alike is given as approved, not
// fitted onto an option that says more.
func TestAnAnswerFoundPastOneThatComparesAlikeIsGivenAsApproved(t *testing.T) {
	const asked, alike = "How many years of experience do you have representing a company?", "How many years of experience do you have representing a <b>company</b>?"
	s := subject()
	s.Profile.YearsExperience = 0
	row := func(id, question, answer, scope string) models.AnswerEntry {
		return models.AnswerEntry{ID: id, QuestionKey: KeyYearsExperience, QuestionText: question, QuestionNormalized: Normalize(question), Answer: answer, Approved: true, Scope: scope}
	}
	for _, c := range []struct {
		options []string
		want    string
	}{{[]string{"3", "15"}, ""}, {[]string{"3", "5"}, "5"}} {
		bank := &fakeBank{entries: []models.AnswerEntry{row("alike", alike, "3", models.AnswerScopeJob), row("own", asked, "5", models.AnswerScopeGlobal)}}
		service := &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
		got, err := service.Resolve(context.Background(), "u1", Question{Text: asked, Options: c.options}, s)
		if err != nil {
			t.Fatal(err)
		}
		if got.Answer != c.want || got.Approved != (c.want != "") || got.NeedsReview != (c.want == "") {
			t.Errorf("options %q: got %+v, want %q", c.options, got, c.want)
		}
	}
}

// The candidate's own answer is given to the form as they wrote it, or not.
func TestAnAnswerAboutTheCurrentEmployerFitsOnlyTheSameOption(t *testing.T) {
	const question = "How many years of experience do you have at your current company?"
	for _, c := range []struct {
		options []string
		want    string
	}{
		{[]string{"3", "5"}, "3"},
		{[]string{"3 to 5 years", "8"}, ""},
		{[]string{"8", "9"}, ""},
		{[]string{"<3", "3", "3+"}, "3"},
		{[]string{"3+", "<3", " 3 "}, " 3 "},
		{[]string{"<3", "3+"}, ""},
	} {
		bank := &fakeBank{entries: []models.AnswerEntry{{
			ID: "e1", QuestionText: question, QuestionNormalized: Normalize(question), Answer: "3", Approved: true, Scope: models.AnswerScopeGlobal,
		}}}
		service := &Service{Bank: bank, LLM: llm.New(failingProvider{t}, nil, 0, 0)}
		resolution, err := service.Resolve(context.Background(), "u1", Question{Text: question, Options: c.options}, subject())
		if err != nil {
			t.Fatal(err)
		}
		if resolution.Answer != c.want {
			t.Errorf("options %q: got %+v, want %q", c.options, resolution, c.want)
		}
	}
}
