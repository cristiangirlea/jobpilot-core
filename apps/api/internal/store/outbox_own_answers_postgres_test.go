package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/answers"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

// janeProfile is an invented profile: where Jane lives, and a statement that
// answers an authorization or sponsorship question naming no place.
func janeProfile() models.Profile {
	return models.Profile{
		Name: "Jane Example", Location: "Lisbon, Portugal", CurrentTitle: "Senior Backend Engineer",
		WorkAuthorization: "Authorized to work in Portugal and across the EU, no sponsorship required",
		WorkPreference:    []string{"remote"},
		Phone:             "+351 000 000 000", LinkedIn: "https://linkedin.example/in/jane-example",
		Portfolio: "https://jane.example", YearsExperience: 9, NoticePeriod: "30 days",
		Languages: []string{"English", "Portuguese"},
	}
}

// A question about work authorization, sponsorship or citizenship that may
// name a place is the user's to answer, and the profile answers only what it
// still gives. An application prepared by an older version can carry answers
// those rules no longer give, so approving, taking for sending and posting
// check each answer against them again.
// Runs on a migrated database named by JOBPILOT_TEST_DATABASE_URL, and is
// skipped without one.
func TestOldAnswersAreCheckedAgainstTheOwnAnswerRulesAgainstPostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)

	run := time.Now().Format("20060102150405.000000")
	jane, err := st.CreateUser(ctx, "own-answers-jane-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProfile(ctx, jane.ID, janeProfile()); err != nil {
		t.Fatal(err)
	}
	cv, err := st.SaveCV(ctx, jane.ID, models.CVDocument{Kind: "base", Filename: "jane.pdf", Format: "pdf", Approved: true, Fingerprint: "own-answers-" + run}, []byte("%PDF-1.4 jane"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddExperience(ctx, jane.ID, models.WorkExperience{Company: "Harbourline", Title: "Senior Backend Engineer", StartDate: "Jan 2024", Current: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddSkill(ctx, jane.ID, models.Skill{Name: "Go", Years: 7}); err != nil {
		t.Fatal(err)
	}
	jobs := 0
	// composed queues an entry for a new job Jane matches, carrying answers.
	composed := func(t *testing.T, answers ...models.OutboxAnswer) models.OutboxEntry {
		t.Helper()
		jobs++
		name := "own-answers-" + run + "-" + fmt.Sprint(jobs)
		job, err := st.CreateDiscoveredJob(ctx, jane.ID, "", "", "", "", name, models.JobInput{
			Title: "Backend Engineer", Company: "Own Answers Test " + run, Description: "Build services.", ApplyURL: "https://example.test/" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,80)`, jane.ID, job.ID); err != nil {
			t.Fatal(err)
		}
		application, err := st.CreateApplication(ctx, jane.ID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, jane.ID, models.OutboxEntry{
			JobID: job.ID, ApplicationID: application.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm,
			ATSProvider: "greenhouse", CVDocumentID: cv.ID, Form: map[string]any{"board": "fakeco", "job_id": name}, Answers: answers,
		})
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	// own saves an answer Jane approved for every job. Each gets a row of its
	// own, as rows saved before two questions compared alike could.
	saved := 0
	own := func(t *testing.T, question, answer string) models.AnswerEntry {
		t.Helper()
		saved++
		entry, err := st.SaveAnswer(ctx, jane.ID, models.AnswerEntry{
			QuestionKey: "work_authorization", QuestionText: question, QuestionNormalized: fmt.Sprint(strings.ToLower(question), " ", run, " ", saved),
			Answer: answer, RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "human", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	// given is an answer as the resolver hands one over approved: not held for
	// review, a select when the form lists options.
	given := func(label, source, answer, entryID string, options ...string) models.OutboxAnswer {
		kind := "text"
		if len(options) > 0 {
			kind = "select"
		}
		return models.OutboxAnswer{Field: label, Label: label, Type: kind, Options: options, Required: true, Answer: answer, Source: source, EntryID: entryID}
	}
	yesNo := []string{"Yes", "No"}
	citizen := []string{"Yes - US citizen", "No"}
	const canada = "Are you authorized to work in Canada?"

	unitedStates := own(t, "Are you authorized to work in the United States?", "Yes")
	japan := own(t, "Are you authorized to work in 日本?", "yes")
	plain := own(t, "Are you authorized to work?", "Yes")
	const first = "Are you authorized to work in 日本/中国 but not in 香港?"
	const second = "Are you authorized to work in 日本 but not in 中国/香港?"
	firstSaved, secondSaved := own(t, first, "Yes"), own(t, second, "Yes")
	lisbon, bangalore := own(t, "Are you based in Lisbon?", "Yes"), own(t, "Are you based in Bangalore?", "No")
	nippon := own(t, "Are you based in 日本?", "Yes")
	const wohnsitz, deutsch = "Haben Sie Ihren Wohnsitz in Österreich?", "Sprichst du Deutsch auf B2 Niveau?"
	wohnsitzSaved, deutschSaved := own(t, wohnsitz, "No"), own(t, deutsch, "Yes")
	jaNein := []string{"Ja", "Nein"}
	const quelle = "Wo bist du auf uns aufmerksam geworden?"
	heard := own(t, "How did you hear about us?", "LinkedIn")
	const erfahren = "Wie haben Sie von uns erfahren?"
	gehoert, compound := own(t, erfahren, "LinkedIn"), own(t, "Wie haben Sie von uns <und der Konkurrenz> erfahren?", "LinkedIn")
	platforms, withGo := own(t, "Woher kennst du uns?", "LinkedIn, Messe"), own(t, "Describe your experience with Go", "LinkedIn")
	const stelle = "1. Wie bist du auf die Stelle „Go – Experience with Go“ aufmerksam geworden?"
	numbered := own(t, stelle, "LinkedIn")
	const spaced = "1. Wie&nbsp;bist du auf die Stelle „Go – Experience with Go“ aufmerksam geworden?"
	spacedSaved := own(t, spaced, "Messe")
	const formatted = "2. Wie bist du auf die Stelle „Go – Experience with Go“ aufmerksam <b>geworden</b>?"
	formattedSaved := own(t, formatted, "Zeitung")
	// Questions a rule reads only in part: the profile answers none of them.
	hybridOptional, hybrid := own(t, "Do you work in a hybrid setup? (optional)", "Yes"), own(t, "Do you work in a hybrid setup?", "Yes")
	hybridOptions := []string{"Yes, four days on site", "No, fully remote"}
	const tenure = "How many years of experience do you have at your current company?"
	nameSaved := own(t, "Name of your current employer", "Harbourline")
	pairSaved := own(t, "Current company", "Smith, Jones")
	irisSaved, placesSaved := own(t, "Current company", "Iris"), own(t, "Are you authorized to work in which countries?", "Canada, Portugal")
	pair := func(source, label string, options ...string) models.OutboxAnswer {
		return models.OutboxAnswer{Field: "pair", Label: label, Type: "multiselect", Options: options, Required: true, Answer: "Smith, Jones", Source: source, EntryID: pairSaved.ID}
	}
	thereSaved, careerSaved := own(t, tenure, "3"), own(t, "Years of professional experience", "9")
	careerExact := own(t, "How many years of experience do you have?", "9")
	droppedSaved := own(t, "How many years of experience do you have <at your current employer>?", "4")
	citizenship := models.OutboxAnswer{Field: "status", Label: "What is your citizenship status?", Type: "textarea",
		Answer: "Template wording.", Source: "template", NeedsReview: true}
	draft := models.OutboxAnswer{Field: "permit", Label: "Do you have the right to work in the UK?", Type: "textarea",
		Answer: "Template wording.", Source: "template", NeedsReview: true}

	// Each case is one answer as an older version stored it, and the refusal
	// it now gets; "" for an answer that still stands.
	const speak, tools = "Which languages do you speak?", "Which tools have you used?"
	tongues, toolOptions := []string{"English", "Portuguese", "English, Portuguese", "German"}, []string{"Go", "Python", "Rust"}
	toolsSaved := own(t, tools, "go, python")
	several := func(label, source, entryID string, options []string, selected ...string) models.OutboxAnswer {
		answer := given(label, source, strings.Join(selected, ", "), entryID, options...)
		answer.Type, answer.Selections = "multiselect", selected
		return answer
	}
	// unlistedAnswer is the answer as an entry prepared before contract 43 holds it.
	unlistedAnswer := func(answer models.OutboxAnswer) models.OutboxAnswer {
		answer.Selections = nil
		return answer
	}

	cases := []struct {
		name    string
		answer  models.OutboxAnswer
		refusal string
	}{
		{"a similar answer, saved for another place", given(canada, "bank_similar", "Yes", unitedStates.ID, yesNo...), "yours to answer"},
		{"optional template wording", draft, "yours to answer"},
		{"a profile fact, not held for review", given(canada, "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact another rule gave to an authorization question",
			given("Are you authorized to work in Canada in your current role?", "profile", "Senior Backend Engineer", ""), "yours to answer"},
		{"an exact answer saved for a place the comparison drops",
			given("Are you authorized to work in 中国?", "bank", "Yes", japan.ID, yesNo...), "worded differently"},
		{"an exact answer fitted onto an option that says more",
			given("Are you authorized to work?", "bank", "Yes - US citizen", plain.ID, citizen...), "says less than the option"},
		{"the user's own answer to the very question",
			given("ARE YOU  AUTHORIZED TO WORK IN 日本?", "bank", "Yes", japan.ID, yesNo...), ""},
		{"an exact answer saved for the question without the text around it",
			given("Are you authorized to work in 日本? (required)", "bank", "Yes", japan.ID, yesNo...), "worded differently"},
		{"an exact answer saved for the places grouped another way",
			given(second, "bank", "Yes", firstSaved.ID, yesNo...), "worded differently"},
		{"an exact answer saved for the places grouped the first way",
			given(first, "bank", "Yes", secondSaved.ID, yesNo...), "worded differently"},
		{"the user's own answer to the places as grouped", given(first, "bank", "Yes", firstSaved.ID, yesNo...), ""},

		// A "select all that apply" answer is checked as the options it lists.
		{"a stored list in another order", several(speak, "profile", "", tongues, "Portuguese", "English"), ""},
		{"a stored list in its order", several(speak, "profile", "", tongues, "English", "Portuguese"), ""},
		{"the same text as one option", several(speak, "profile", "", tongues, "English, Portuguese"), "no longer gives"},
		{"part of a stored list", several(speak, "profile", "", []string{"English", "German"}, "English"), "no longer gives"},
		{"a saved answer's options in another order", several(tools, "bank", toolsSaved.ID, toolOptions, "Python", "Go"), ""},
		{"an approved draft with its options", several(tools, "ai", toolsSaved.ID, toolOptions, "Go", "Python"), ""},
		{"a saved answer kept only as text", unlistedAnswer(several(tools, "bank", toolsSaved.ID, toolOptions, "Go", "Python")), "one by one"},
		{"a stored list kept only as text", unlistedAnswer(several(speak, "profile", "", tongues, "English", "Portuguese")), "one by one"},
		{"a stored list whose options were not known", unlistedAnswer(several(speak, "profile", "", nil, "English", "Portuguese")), "one by one"},
		{"an optional answer kept only as text", models.OutboxAnswer{Field: "f", Label: tools, Type: "multiselect", Answer: "Go", Source: "bank", EntryID: toolsSaved.ID}, "one by one"},
		{"an optional list left blank", models.OutboxAnswer{Field: "f", Label: speak, Type: "multiselect", Options: tongues, Source: "unanswered", NeedsReview: true}, ""},

		// A trigger word makes the question the user's own, whichever rule read it.
		{"a remote preference given to an authorization question",
			given("Do you have authorization to work remotely in Canada?", "profile", "remote", ""), "yours to answer"},
		{"a similar answer to a citizenship question", given("Are you a US citizen?", "bank_similar", "Yes", unitedStates.ID, yesNo...), "yours to answer"},
		{"optional template wording to a citizenship question", citizenship, "yours to answer"},
		{"a profile fact to a code written with underscores", given("CAN_WORK_AUTHORIZATION", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact to two questions in one",
			given("Are you allowed to work here and do you currently live here?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact to two questions in one, the first in a template's wording",
			given("Are you authorized to work here and do you currently live here?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact to a wording no rule reads", given("Are you allowed to work here?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a similar answer to a wording no rule reads", given("Are you entitled to work here?", "bank_similar", "Yes", unitedStates.ID, yesNo...), "yours to answer"},
		{"a profile fact to the usual sponsorship wording", given("Will you now or in the future require visa sponsorship?", "profile", "No", "", yesNo...), ""},
		{"a profile fact to a sponsorship question with a second one after \"or\"",
			given("Do you require sponsorship or a work permit?", "profile", "No", "", yesNo...), "yours to answer"},
		{"a profile fact to the usual sponsorship wording naming a place",
			given("Will you now or in the future require sponsorship in Canada?", "profile", "No", "", yesNo...), "yours to answer"},
		{"an optional draft to a citizenship question, never approved",
			models.OutboxAnswer{Field: "draft", Label: "What is your citizenship status?", Type: "text", Answer: "generated answer", Source: "ai", NeedsReview: true}, "yours to answer"},
		{"a backup draft to a place question, stored as reviewed",
			models.OutboxAnswer{Field: "draft", Label: "Are you authorized to work in Canada?", Type: "text", Answer: "generated answer", Source: "ai_backup"}, "yours to answer"},
		{"an optional draft approved under another question",
			models.OutboxAnswer{Field: "draft", Label: "Are you authorized to work in 中国?", Type: "text", Answer: "yes", Source: "ai", NeedsReview: true, EntryID: japan.ID}, "worded differently"},
		{"an optional draft to a question about something else",
			models.OutboxAnswer{Field: "draft", Label: "Why do you want this role?", Type: "text", Answer: "generated answer", Source: "ai", NeedsReview: true}, ""},
		{"a profile fact to a legal name", given("Legal name", "profile", "Jane Example", ""), ""},

		// A question about the current employer takes only its own answer.
		{"the employer's name given to another question about them", given("Current employer notice period", "profile", "Harbourline", ""), "about your current employer is yours to answer"},
		{"career years given to a question about the current employer", given(tenure, "profile", "9", ""), "yours to answer"},
		{"a similar answer to a question about the current employer", given(tenure, "bank_similar", "9", careerSaved.ID), "yours to answer"},
		{"an answer about the current employer reused for the career", given("How many years of professional experience do you have?", "bank_similar", "3", thereSaved.ID), "worded differently"},
		{"career years to a question whose tags hide the current employer",
			given("How many years of experience do you have at your<br>em<b>ploy</b>er?", "profile", "9", ""), "yours to answer"},
		{"career years to a question whose tags hold a closing bracket",
			given(`How many years of experience do you have at your<br>em<span title="&gt; details">ploy</span>er?`, "profile", "9", ""), "yours to answer"},
		{"an answer about the current employer found by compared text", given("How many years of experience do you have?", "bank", "4", droppedSaved.ID), "worded differently"},
		{"an optional draft to a question about the current employer",
			models.OutboxAnswer{Field: "draft", Label: "Why do you want to leave your current company?", Type: "text", Answer: "generated answer", Source: "ai", NeedsReview: true}, "about your current employer is yours to answer"},
		{"an optional backup draft to one, stored as reviewed",
			models.OutboxAnswer{Field: "draft", Label: "Why do you want to leave your current company?", Type: "text", Answer: "generated answer", Source: "ai_backup"}, "yours to answer"},
		{"optional template wording to one",
			models.OutboxAnswer{Field: "draft", Label: "Why do you want to leave your current company?", Type: "text", Answer: "Template wording.", Source: "template", NeedsReview: true}, "yours to answer"},
		{"an optional draft to one, approved for this very question",
			models.OutboxAnswer{Field: "draft", Label: tenure, Type: "text", Answer: "3", Source: "ai", NeedsReview: true, EntryID: thereSaved.ID}, ""},
		{"an optional draft to one, approved under another question",
			models.OutboxAnswer{Field: "draft", Label: tenure, Type: "text", Answer: "9", Source: "ai", NeedsReview: true, EntryID: careerSaved.ID}, "worded differently"},
		{"an optional draft approved for a question about the current employer, carried by another",
			models.OutboxAnswer{Field: "draft", Label: "How many years of professional experience do you have?", Type: "text", Answer: "3", Source: "ai", NeedsReview: true, Required: true, EntryID: thereSaved.ID}, "worded differently"},
		{"an optional draft approved for one, carried by another and never sent",
			models.OutboxAnswer{Field: "draft", Label: "How many years of professional experience do you have?", Type: "text", Answer: "3", Source: "ai", NeedsReview: true, EntryID: thereSaved.ID}, ""},
		{"an optional draft of the current employer's name",
			models.OutboxAnswer{Field: "draft", Label: "Current employer", Type: "text", Answer: "generated answer", Source: "ai", NeedsReview: true}, "about your current employer is yours to answer"},
		{"an optional backup draft of the name, stored as reviewed",
			models.OutboxAnswer{Field: "draft", Label: "Who is your current employer?", Type: "text", Answer: "generated answer", Source: "ai_backup"}, "yours to answer"},
		{"an optional draft of the name, approved for this very question",
			models.OutboxAnswer{Field: "draft", Label: "Name of your current employer", Type: "text", Answer: "Harbourline", Source: "ai", NeedsReview: true, EntryID: nameSaved.ID}, ""},
		{"the user's own answer about the current employer", given(tenure, "bank", "3", thereSaved.ID), ""},
		{"a similar answer to the career question", given("How many years of professional experience do you have?", "bank_similar", "9", careerSaved.ID), ""},
		{"the current employer's name", given("Current employer", "profile", "Harbourline", ""), ""},
		{"the current employer's name on its option", given("Current employer", "profile", "Harbourline", "", "Contoso", "Harbourline"), ""},
		{"the current employer's name on an option that only holds it", given("Current employer", "profile", "Harbourline Group", "", "Harbourline Group", "Contoso"), "no longer gives"},
		{"an approved employer's name on an option that only holds it", given("Name of your current employer", "bank", "Harbourline Group", nameSaved.ID, "Harbourline Group", "Contoso"), "says less than the option"},
		{"one approved for another wording on such an option", given("Current employer", "bank_similar", "Harbourline Group", nameSaved.ID, "Harbourline Group", "Contoso"), "says less than the option"},
		{"an approved employer's name on its option", given("Name of your current employer", "bank", "Harbourline", nameSaved.ID, "Contoso", "Harbourline"), ""},
		{"one employer's name as two options that spell it", pair("bank", "Current company", "Smith", "Jones", "Contoso"), "says less than the option"},
		{"one approved for another wording as two options", pair("bank_similar", "Current employer", "Smith", "Jones", "Contoso"), "says less than the option"},
		{"an employer's name with a comma on its option", pair("bank", "Current company", "Contoso", "Smith, Jones"), ""},
		{"an older employer's name in another case than the saved one",
			models.OutboxAnswer{Field: "name", Label: "Current company", Type: "multiselect", Required: true, Answer: "IRIS", Source: "bank", EntryID: irisSaved.ID}, ""},
		{"an older optional draft of a list, approved for this very question",
			models.OutboxAnswer{Field: "places", Label: "Are you authorized to work in which countries?", Type: "multiselect", Options: []string{"Canada", "Portugal"}, Answer: "Canada, Portugal", Source: "ai", NeedsReview: true, EntryID: placesSaved.ID}, ""},
		{"career years to a question that hides the current employer in brackets",
			given("How many years of experience do you have <at your current\u200bemployer>?", "profile", "9", ""), "yours to answer"},
		{"the career's saved answer to that question",
			given("How many years of experience do you have <at your current\u200bemployer>?", "bank", "9", careerExact.ID), "worded differently"},
		{"the cover letter in a text box about the current employer",
			models.OutboxAnswer{Field: "why", Label: "Why are you leaving your current employer? No cover letter needed.", Type: "textarea", Answer: "(the composed cover letter is attached)", Source: "cover_letter"}, "yours to answer"},
		{"the CV in a text box about the current employer",
			models.OutboxAnswer{Field: "why", Label: "Notice period at your current employer, if not in your CV", Type: "text", Answer: "(the approved CV is attached)", Source: "cv"}, "yours to answer"},
		{"the cover letter in a text box for one",
			models.OutboxAnswer{Field: "letter", Label: "Cover letter", Type: "textarea", Answer: "(the composed cover letter is attached)", Source: "cover_letter"}, ""},
		{"the CV as an upload that names the current employer",
			models.OutboxAnswer{Field: "letter", Label: "CV that shows your current employer", Type: "file", Answer: "(the approved CV is attached)", Source: "cv"}, ""},

		// A yes or no the profile does not give today.
		{"an old title answer to an authorization question",
			given("Are you authorized to work in your current role?", "profile", "Senior Backend Engineer", ""), "yours to answer"},
		{"an old title answer to an authorization question naming no place",
			given("Are you authorized to work in your current location?", "profile", "Senior Backend Engineer", ""), "no longer"},
		{"a No to an authorization question", given("Are you authorized to work here?", "profile", "No", "", yesNo...), "no longer"},
		{"a Yes to a sponsorship question", given("Do you need visa sponsorship?", "profile", "Yes", "", yesNo...), "no longer"},
		{"a No to a sponsorship question", given("Do you need visa sponsorship?", "profile", "No", "", yesNo...), ""},
		{"a location gate the stored location answers otherwise", given("Are you based in Portugal?", "profile", "No", "", yesNo...), "no longer"},
		{"a location gate naming a city nothing here knows", given("Are you currently located in Bangalore?", "profile", "No", "", yesNo...), "no longer"},
		{"a location gate with a grouping beside the candidate's city", given("Are you based in Lisbon or the Nordics?", "profile", "Yes", "", yesNo...), "no longer"},
		{"a location gate fitted onto an option that says more",
			given("Are you based in Portugal?", "profile", "Yes, as a resident", "", "Yes, as a resident", "No"), "no longer"},
		{"a location gate that goes on after a line break", given("Are you based in Portugal\nand a US citizen?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a location gate with a second question in capitals", given("Are you based in Portugal and A US Citizen?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a location gate with a second sentence", given("Are you based in Portugal? You Must Hold A Passport", "profile", "Yes", "", yesNo...), "no longer"},
		{"a location gate naming the candidate's country", given("Are you based in Portugal?", "profile", "Yes", "", yesNo...), ""},
		{"a German location gate naming the candidate's country", given("Haben Sie Ihren Wohnsitz in Portugal?", "profile", "Ja", "", jaNein...), ""},
		{"a German location gate the stored location answers otherwise", given("Haben Sie Ihren Wohnsitz in Portugal?", "profile", "Nein", "", jaNein...), "no longer"},
		{"a saved No as the Nein of a German form", given(wohnsitz, "bank", "Nein", wohnsitzSaved.ID, jaNein...), ""},
		{"a German level saved for another level", given("Sprichst du Deutsch auf C1 Niveau?", "bank", "Ja", deutschSaved.ID, jaNein...), "worded differently"},
		{"a German level reused by kind", given("Sprichst du Deutsch auf C1 Niveau?", "bank_similar", "Ja", deutschSaved.ID, jaNein...), "very question"},
		{"a German level saved for a question that only compares alike", given(deutsch[:len(deutsch)-1]+" <oder Polnisch>?", "bank", "Ja", deutschSaved.ID, jaNein...), "worded differently"},
		{"an English answer that is a German form's option", given(quelle, "bank_similar", "LinkedIn", heard.ID, "LinkedIn", "Jobbörse"), ""},
		{"an English answer in a German option that says more", given(quelle, "bank_similar", "LinkedIn – Nachricht vom Recruiter", heard.ID, "LinkedIn – Nachricht vom Recruiter", "Jobbörse"), "says less"},
		{"a German answer in an option that says more", given(quelle, "bank_similar", "LinkedIn – Nachricht vom Recruiter", gehoert.ID, "LinkedIn – Nachricht vom Recruiter", "Jobbörse"), "says less"},
		{"the very question's answer in an option that says more", given(erfahren, "bank", "LinkedIn – Nachricht vom Recruiter", gehoert.ID, "LinkedIn – Nachricht vom Recruiter", "Jobbörse"), "says less"},
		{"a German answer to another German wording", given(quelle, "bank_similar", "LinkedIn", gehoert.ID), ""},
		{"a German answer to a question that asks more", given("Wie haben Sie von uns <und der Konkurrenz> erfahren?", "bank", "LinkedIn", gehoert.ID), "worded differently"},
		{"an answer to a question that asks more", given(erfahren, "bank", "LinkedIn", compound.ID), "worded differently"},
		{"an English answer as free text on a German form", given(quelle, "bank_similar", "LinkedIn", heard.ID), "worded differently"},
		{"an answer about a skill to a German question with a comment", given(quelle+" <!-- <b>Experience with Go</b> -->", "bank_similar", "LinkedIn", withGo.ID), "asks more"},
		{"an answer about a skill to a German question naming a posting", given("Wie bist du auf die Stelle „Go – Experience with Go“ aufmerksam geworden?", "bank_similar", "LinkedIn", withGo.ID), "asks more"},
		{"an answer about a skill to such a question with a number", given(stelle, "bank_similar", "LinkedIn", withGo.ID), "asks more"},
		{"an answer about a skill to such a question with a written-out space", given(spaced, "bank_similar", "LinkedIn", withGo.ID), "asks more"},
		{"the answer to such a question to one about the skill", given("Describe your experience with Go", "bank_similar", "Messe", spacedSaved.ID), "worded differently"},
		{"an answer about a skill to such a question with a tag", given(formatted, "bank_similar", "LinkedIn", withGo.ID), "asks more"},
		{"the answer to a question with a tag to one about the skill", given("Describe your experience with Go", "bank_similar", "Zeitung", formattedSaved.ID), "worded differently"},
		{"the answer saved for the very question with a tag", given(formatted, "bank", "Zeitung", formattedSaved.ID), ""},
		{"the answer saved for that very question", given(stelle, "bank", "LinkedIn", numbered.ID), ""},
		{"that answer to a question about the skill", given("Describe your experience with Go", "bank_similar", "LinkedIn", numbered.ID), "worded differently"},
		{"several options of a German form", several(quelle, "bank_similar", platforms.ID, []string{"LinkedIn", "Jobbörse", "Messe"}, "LinkedIn", "Messe"), ""},
		{"a level the profile does not state", given(deutsch, "profile", "Ja", "", jaNein...), "no longer"},
		{"a location gate naming the candidate's city in small letters", given("are you based in lisbon?", "profile", "Yes", "", yesNo...), ""},
		{"a required draft approved under a question that only compares alike",
			models.OutboxAnswer{Field: "draft", Label: "Are you authorized to work in 中国?", Type: "text", Required: true, Answer: "yes", Source: "ai", NeedsReview: true, EntryID: japan.ID}, "worded differently"},
		{"a required draft approved under the very question",
			models.OutboxAnswer{Field: "draft", Label: "Are you authorized to work in 日本?", Type: "text", Required: true, Answer: "yes", Source: "ai", NeedsReview: true, EntryID: japan.ID}, ""},
		{"a profile fact to a question naming no place",
			given("Are you authorized to work in the country where this job is based?", "profile", "Yes", "", yesNo...), ""},

		{"a profile fact to a degree's country", given("Which country did you get your degree in?", "profile", "Portugal", "", "Germany", "Portugal", "Spain"), "no longer"},
		{"a profile fact to where the candidate works", given("Are you working in Berlin?", "profile", "No", "", yesNo...), "no longer"},
		{"a profile fact to a question that mentions the current role", given("Why are you leaving your current role?", "profile", "Senior Backend Engineer", ""), "no longer"},
		{"a profile fact to a location gate that asks more", given("Are you based in Portugal and a US citizen?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact to a country of residence", given("Country of residence", "profile", "Portugal", "", "Germany", "Portugal", "Spain"), ""},
		{"a profile fact to a location gate", given("Are you based in Germany or the UK?", "profile", "No", "", yesNo...), ""},
		{"a profile fact to a first name held for review", models.OutboxAnswer{Field: "first", Label: "First name", Type: "text", Required: true, Answer: "Jane", Source: "profile", NeedsReview: true}, ""},

		// A whole question outside the templates, and options beyond yes and no.
		{"a profile fact to a code joined to the label", given("be-work-authorization", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact to a second question after a slash",
			given("Are you allowed to work here / currently employed full time?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact to a second question after nothing",
			given("Are you entitled to work here currently employed full time?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact to a second question after a slash, the first in a template's wording",
			given("Are you authorized to work here / currently employed full time?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact to a second question after nothing, the first in a template's wording",
			given("Are you eligible to work here currently employed full time?", "profile", "Yes", "", yesNo...), "yours to answer"},
		{"a profile fact fitted onto an option that says the question again",
			given("Do you need visa sponsorship?", "profile", "No, I will not require sponsorship", "", "No, I will not require sponsorship", "Yes, I will require sponsorship"), "yours to answer"},
		{"a profile fact to the skill's years and a citizenship",
			given("How many years of Go experience do you have as a US citizen?", "profile", "7", ""), "yours to answer"},

		// What the profile gives today, for every kind of profile answer.
		{"a title carried by a notice period question", given("What is your notice period in your current role?", "profile", "Senior Backend Engineer", ""), "no longer"},
		{"a notice period given to a question the title rule reads first", given("What is your notice period in your current role?", "profile", "30 days", ""), "no longer"},
		{"a title carried by a plain notice period question", given("What is your notice period?", "profile", "Senior Backend Engineer", ""), "no longer"},
		{"today's notice period", given("What is your notice period?", "profile", "30 days", ""), ""},
		{"another person's first name", given("First name", "profile", "Someone Else", ""), "no longer"},
		{"the stored name's first word as a last name", given("Last name", "profile", "Jane", ""), "no longer"},
		{"the stored name's last word as a last name", given("Last name", "profile", "Example", ""), ""},
		{"an old full name", given("Full name", "profile", "Joan Sample", ""), "no longer"},
		{"today's full name, in other case", given("Full name", "profile", "jane  EXAMPLE", ""), ""},
		{"an old last name", given("Last name", "profile", "Sample", ""), "no longer"},
		{"an old phone number", given("Phone", "profile", "+351 000 000 009", ""), "no longer"},
		{"today's phone number", given("Phone", "profile", "+351 000 000 000", ""), ""},
		{"an old location", given("Current location", "profile", "Leeds, United Kingdom", ""), "no longer"},
		{"an old country", given("Country of residence", "profile", "Spain", "", "Germany", "Portugal", "Spain"), "no longer"},
		{"an old city", given("City of residence", "profile", "Porto", ""), "no longer"},
		{"today's city", given("City of residence", "profile", "Lisbon", ""), ""},
		{"an old title", given("Current title", "profile", "Staff Engineer", ""), "no longer"},
		{"today's title", given("Current title", "profile", "Senior Backend Engineer", ""), ""},
		{"an old employer", given("Current employer", "profile", "Tessera Works", ""), "no longer"},
		{"today's employer", given("Current employer", "profile", "Harbourline", ""), ""},
		{"an old LinkedIn address", given("LinkedIn profile", "profile", "https://linkedin.example/in/joan-sample", ""), "no longer"},
		{"an old portfolio", given("Portfolio", "profile", "https://joan.example", ""), "no longer"},
		{"old years of experience", given("How many years of experience do you have?", "profile", "3", ""), "no longer"},
		{"today's years of experience", given("How many years of experience do you have?", "profile", "9", ""), ""},
		{"another skill's years", given("How many years of experience do you have with Go?", "profile", "9", ""), "no longer"},
		{"the skill's years", given("How many years of experience do you have with Go?", "profile", "7", ""), ""},
		{"old languages", given("Which languages do you speak?", "profile", "English", ""), "no longer"},
		{"an old remote preference", given("Remote work preference", "profile", "hybrid", ""), "no longer"},
		{"today's remote preference", given("Remote work preference", "profile", "remote", ""), ""},
		{"an old statement to a sponsorship question", given("Do you need visa sponsorship?", "profile", "Sponsorship required", ""), "no longer"},
		{"having worked for this employer, which the profile does not say", given("Have you worked here before?", "profile", "Yes", "", yesNo...), "no longer"},
		{"not having worked for this employer", given("Have you worked here before?", "profile", "No", "", yesNo...), ""},
		{"having worked for an employer the profile names", given("Have you previously worked at Harbourline?", "profile", "Yes", "", yesNo...), ""},

		// A location gate takes the user's answer to that very gate only.
		{"a similar answer to a location gate, saved for the candidate's own city",
			given("Are you based in Bangalore?", "bank_similar", "Yes", lisbon.ID, yesNo...), "names a place"},
		{"a similar answer to a location gate, saved for that gate", given("Are you based in Bangalore?", "bank_similar", "No", bangalore.ID, yesNo...), "names a place"},
		{"the user's own answer to a location gate", given("Are you based in Bangalore?", "bank", "No", bangalore.ID, yesNo...), ""},
		{"a similar answer to a location gate behind marks the comparison drops",
			given("Are you (currently) based in Bangalore?", "bank_similar", "No", bangalore.ID, yesNo...), "names a place"},
		{"an exact answer to a location gate, saved for a place the comparison drops",
			given("Are you based in 中国?", "bank", "Yes", nippon.ID, yesNo...), "worded differently"},
		{"an exact answer to a location gate, fitted onto an option that says more",
			given("Are you based in 日本?", "bank", "Yes, in 東京", nippon.ID, "Yes, in 東京", "No"), "says less than the option"},
		{"the user's own answer to a location gate in another script", given("are you based in 日本?", "bank", "Yes", nippon.ID, yesNo...), ""},
		{"a location gate naming the candidate's city in another country", given("Are you based in Lisbon, Spain?", "profile", "Yes", "", yesNo...), "no longer"},
		{"a location gate naming the candidate's city in another country, answered no", given("Are you based in Lisbon, Spain?", "profile", "No", "", yesNo...), "no longer"},
		{"a location gate naming the candidate's city and country", given("Are you based in Lisbon, Portugal?", "profile", "Yes", "", yesNo...), ""},
		{"a location gate naming two countries with \"and\"", given("Are you based in Portugal and Spain?", "profile", "Yes", "", yesNo...), "no longer"},

		// A question a rule reads only in part takes the user's answer to that very text only.
		{"an exact answer to a question read in part, saved with other text around it and fitted onto a longer option",
			given("Do you work in a hybrid setup?", "bank", "Yes, four days on site", hybridOptional.ID, hybridOptions...), "worded differently"},
		{"an exact answer to a question read in part, saved with other text around it",
			given("Do you work in a hybrid setup?", "bank", "Yes", hybridOptional.ID, yesNo...), "worded differently"},
		{"an exact answer to a question read in part, fitted onto an option that says more",
			given("Do you work in a hybrid setup?", "bank", "Yes, four days on site", hybrid.ID, hybridOptions...), "says less than the option"},
		{"the user's own answer to a question read in part", given("do you work in a  hybrid setup?", "bank", "Yes", hybrid.ID, yesNo...), ""},
		{"a similar answer to a question read in part",
			given("Do you work in a hybrid setup?", "bank_similar", "Yes", lisbon.ID, yesNo...), "asks more than the one it resembles"},
		{"a similar answer to a degree's country",
			given("Which country did you get your degree in?", "bank_similar", "Yes", hybrid.ID), "asks more than the one it resembles"},
		{"a profile fact to a code joined to the label, written the other way", given("in-work-authorization", "profile", "Yes", "", yesNo...), "yours to answer"},
	}

	t.Run("options the saved answer does not select", func(t *testing.T) {
		nameOptions := []string{"Smith", "Smith, Jones", "Jones"}
		optional := func(answer models.OutboxAnswer) models.OutboxAnswer {
			answer.Required, answer.NeedsReview = false, true
			return answer
		}
		unread := func(answer models.OutboxAnswer) models.OutboxAnswer {
			answer.NeedsReview = true
			return answer
		}
		for _, c := range []struct {
			name    string
			answer  models.OutboxAnswer
			refusal string
		}{
			{"fewer options than the saved answer", several(tools, "bank", toolsSaved.ID, toolOptions, "Go"), "changed your answer"},
			{"a saved answer the form can no longer express", several(tools, "bank", toolsSaved.ID, []string{"Go", "Rust"}, "Go"), "changed your answer"},
			{"an approved draft with other options", unread(several(tools, "ai", toolsSaved.ID, toolOptions, "Go", "Rust")), "changed your answer"},
			{"an approved draft with its options", unread(several(tools, "ai", toolsSaved.ID, toolOptions, "Python", "Go")), ""},
			{"an employer's name whose parts are options too", several("Current company", "bank", pairSaved.ID, nameOptions, "Smith, Jones"), ""},
			{"an approved draft of such a name", unread(several("Current company", "ai", pairSaved.ID, nameOptions, "Smith, Jones")), ""},
			{"an older optional draft of a name, approved since", optional(pair("ai", "Current company", "Contoso", "Smith, Jones")), ""},
			{"an older optional draft of a name, changed since to one the form lacks", optional(models.OutboxAnswer{Field: "pair", Label: "Current company", Type: "multiselect", Options: []string{"Harbourline", "Contoso"}, Answer: "Harbourline", Source: "ai", EntryID: pairSaved.ID}), "changed your answer"},
			{"an older name whose option differs in case", pair("bank", "Current company", "Smith", "Jones", "SMITH, JONES"), ""},
			{"an older name whose option differs in case, for another wording", pair("bank_similar", "Current employer", "Smith", "Jones", "SMITH, JONES"), ""},
			{"an older profile name written another way since", models.OutboxAnswer{Field: "name", Label: "Current employer", Type: "multiselect", Required: true, Answer: "HARBOURLINE", Source: "profile"}, ""},
			{"another employer from the profile", models.OutboxAnswer{Field: "name", Label: "Current employer", Type: "multiselect", Required: true, Answer: "Contoso", Source: "profile"}, "no longer gives"},
			{"an employer's name the user has changed since", several("Current company", "bank", pairSaved.ID, []string{"Harbourline", "Contoso"}, "Harbourline"), "changed your answer"},
		} {
			entry := composed(t, c.answer)
			_, err := st.ApproveOutboxEntry(ctx, jane.ID, entry.ID, entry.Version)
			var refusal OutboxRefusal
			if c.refusal == "" && err != nil || c.refusal != "" && (!errors.As(err, &refusal) || !strings.Contains(refusal.Error(), c.refusal)) {
				t.Errorf("%s: want %q, got %v", c.name, c.refusal, err)
			}
			if _, err := st.CancelOutboxEntry(ctx, jane.ID, entry.ID); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("an older employer's name edited in the bank after approval", func(t *testing.T) {
		for edited, want := range map[string]string{"  HARBOUR Line ": models.OutboxApproved, "Harbour L\u0130ne": models.OutboxNeedsReview} {
			name := own(t, "Current company", "Harbour Line")
			entry := composed(t, models.OutboxAnswer{Field: "name", Label: "Current company", Type: "multiselect", Required: true, Answer: "Harbour Line", Source: "bank", EntryID: name.ID})
			if _, err := st.ApproveOutboxEntry(ctx, jane.ID, entry.ID, entry.Version); err != nil {
				t.Fatal(err)
			}
			if _, err := st.UpdateAnswer(ctx, jane.ID, name.ID, edited, true, "", ""); err != nil {
				t.Fatal(err)
			}
			stored, err := st.OutboxEntry(ctx, jane.ID, entry.ID)
			if err != nil || stored.Status != want {
				t.Errorf("edited to %q: want %q, got %q, %v", edited, want, stored.Status, err)
			}
			if _, err := st.CancelOutboxEntry(ctx, jane.ID, entry.ID); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("approving", func(t *testing.T) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				entry := composed(t, c.answer)
				approved, err := st.ApproveOutboxEntry(ctx, jane.ID, entry.ID, entry.Version)
				if c.refusal == "" {
					if err != nil || approved.Status != models.OutboxApproved {
						t.Fatalf("want it approved, got %q, %v", approved.Status, err)
					}
					// Out of the sender's way.
					if _, err := st.CancelOutboxEntry(ctx, jane.ID, entry.ID); err != nil {
						t.Fatal(err)
					}
					return
				}
				var refusal OutboxRefusal
				if !errors.As(err, &refusal) || !strings.Contains(refusal.Error(), c.refusal) || !strings.Contains(refusal.Error(), "Prepare this application again") {
					t.Errorf("want a refusal containing %q that says to prepare it again, got %v", c.refusal, err)
				}
				if stored, err := st.OutboxEntry(ctx, jane.ID, entry.ID); err != nil || stored.Status == models.OutboxApproved {
					t.Errorf("a refused approval must leave the entry unapproved, got %q, %v", stored.Status, err)
				}
				if _, err := st.CancelOutboxEntry(ctx, jane.ID, entry.ID); err != nil {
					t.Fatal(err)
				}
			})
		}
	})

	// approvedBefore is an approved entry holding answers as an older version
	// approved them: stored in SQL, past today's approval.
	approvedBefore := func(t *testing.T, answers ...models.OutboxAnswer) models.OutboxEntry {
		t.Helper()
		entry := composed(t)
		if _, err := st.ApproveOutboxEntry(ctx, jane.ID, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(answers)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET answers=$2::jsonb, approved_at=approved_at-interval '1 minute' WHERE id=$1`, entry.ID, string(raw)); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	claim := func(t *testing.T) OutboxClaim {
		t.Helper()
		got, ok, err := st.ClaimOutboxEntry(ctx, 0, false, jane.ID)
		if err != nil || !ok {
			t.Fatalf("expected an entry taken, got %v, %v", ok, err)
		}
		return got
	}
	// finish ends a send that was allowed to start, so the next claim is the
	// next case's own.
	finish := func(t *testing.T, got OutboxClaim) {
		t.Helper()
		if got.Entry.Status != models.OutboxSending {
			return
		}
		if err := st.RecordSubmitAttempt(ctx, got, nil); err != nil {
			t.Fatal(err)
		}
		if err := st.FinishOutboxSend(ctx, got, false, "test outcome"); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("the sender's claim", func(t *testing.T) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				entry := approvedBefore(t, c.answer)
				got := claim(t)
				defer finish(t, got)
				if got.Entry.ID != entry.ID {
					t.Fatalf("took entry %s, want %s", got.Entry.ID, entry.ID)
				}
				if c.refusal == "" {
					if got.Refused != "" || got.Entry.Status != models.OutboxSending {
						t.Errorf("want it taken for sending, got status %q, refused %q", got.Entry.Status, got.Refused)
					}
					return
				}
				if !strings.Contains(got.Refused, c.refusal) || got.Entry.Status != models.OutboxFailed {
					t.Errorf("want it failed with a refusal containing %q, got status %q, refused %q", c.refusal, got.Entry.Status, got.Refused)
				}
			})
		}
	})

	// The same mismatches past approval: at the claim, and once the form is read.
	t.Run("options the saved answer does not select, past approval", func(t *testing.T) {
		for name, answer := range map[string]models.OutboxAnswer{
			"fewer options":            several(tools, "bank", toolsSaved.ID, toolOptions, "Go"),
			"more options":             several(tools, "bank", toolsSaved.ID, []string{"Go", "Python", "Go, Python"}, "Go", "Python"),
			"a draft of other options": several(tools, "ai", toolsSaved.ID, toolOptions, "Go", "Rust"),
		} {
			answer.NeedsReview = answer.Source == "ai"
			approvedBefore(t, answer)
			if got := claim(t); !strings.Contains(got.Refused, "changed your answer") || got.Entry.Status != models.OutboxFailed {
				t.Errorf("%s, at the claim: got status %q, refused %q", name, got.Entry.Status, got.Refused)
			}
			entry := approvedBefore(t)
			got := claim(t)
			raw, err := json.Marshal([]models.OutboxAnswer{answer})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE application_outbox SET answers=$2::jsonb WHERE id=$1`, entry.ID, string(raw)); err != nil {
				t.Fatal(err)
			}
			stopped(t, st, got, jane.ID, entry.ID, name)
		}
	})

	t.Run("a saved answer edited while the form is read", func(t *testing.T) {
		const labels = "Which areas have you worked in?"
		areas := []string{"Backend, services", "Backend", "Data"}
		saved := own(t, labels, "Backend, services, Data")
		entry := approvedBefore(t, several(labels, "bank", saved.ID, areas, "Backend, services", "Data"))
		got := claim(t)
		if got.Refused != "" {
			t.Fatalf("want it taken for sending, got %q", got.Refused)
		}
		if _, err := pool.Exec(ctx, `UPDATE answer_bank SET answer='Backend, Data' WHERE id=$1`, saved.ID); err != nil {
			t.Fatal(err)
		}
		stopped(t, st, got, jane.ID, entry.ID, "an edited answer")
	})

	notice := func(refusal string) string {
		if refusal == "one by one" {
			return SelectionsNotice
		}
		return AnswerWithdrawnNotice
	}

	// The form is fetched after the claim, so the answers are checked once more
	// just before the post: here they change in between.
	t.Run("the sender's post", func(t *testing.T) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				entry := approvedBefore(t)
				got := claim(t)
				if got.Entry.ID != entry.ID || got.Refused != "" {
					t.Fatalf("want the entry taken for sending, got %+v", got)
				}
				raw, err := json.Marshal([]models.OutboxAnswer{c.answer})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := pool.Exec(ctx, `UPDATE application_outbox SET answers=$2::jsonb WHERE id=$1`, entry.ID, string(raw)); err != nil {
					t.Fatal(err)
				}
				err = st.RecordSubmitAttempt(ctx, got, nil)
				stored, readErr := st.OutboxEntry(ctx, jane.ID, entry.ID)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if c.refusal == "" {
					if err != nil || stored.Status != models.OutboxSending {
						t.Errorf("want the post allowed, got %v, status %q", err, stored.Status)
					}
				} else if !errors.Is(err, ErrSendStopped) || stored.Status != models.OutboxNeedsReview || !slices.Contains(stored.Notices, notice(c.refusal)) {
					t.Errorf("want the send stopped and the entry back in review with the notice, got %v, status %q, %q", err, stored.Status, stored.Notices)
				}
				if stored.Status == models.OutboxSending {
					if err := st.FinishOutboxSend(ctx, got, false, "test outcome"); err != nil {
						t.Fatal(err)
					}
					return
				}
				if _, err := st.CancelOutboxEntry(ctx, jane.ID, entry.ID); err != nil {
					t.Fatal(err)
				}
			})
		}
	})

	// The employer's name stands while one company is current, and no longer.
	t.Run("the current employer after a second current role", func(t *testing.T) {
		answer := given("Current employer", "profile", "Harbourline", "")
		entry := composed(t, answer)
		if _, err := st.ApproveOutboxEntry(ctx, jane.ID, entry.ID, entry.Version); err != nil {
			t.Fatalf("with one current role: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET approved_at=approved_at-interval '1 minute' WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		posting, other := claim(t), composed(t, answer)
		if posting.Entry.ID != entry.ID || posting.Refused != "" {
			t.Fatalf("with one current role: want it taken for sending, got %+v", posting)
		}
		second, err := st.AddExperience(ctx, jane.ID, models.WorkExperience{Company: "Northgate Labs", Title: "Advisor", StartDate: "Jan 2025", Current: true})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if _, err := pool.Exec(ctx, `DELETE FROM work_experiences WHERE id=$1`, second.ID); err != nil {
				t.Fatal(err)
			}
		}()
		var refusal OutboxRefusal
		if _, err := st.ApproveOutboxEntry(ctx, jane.ID, other.ID, other.Version); !errors.As(err, &refusal) || !strings.Contains(string(refusal), "no longer gives") {
			t.Errorf("approving with two current roles: got %v, want a refusal", err)
		}
		err = st.RecordSubmitAttempt(ctx, posting, nil)
		if stored, readErr := st.OutboxEntry(ctx, jane.ID, entry.ID); readErr != nil || !errors.Is(err, ErrSendStopped) || stored.Status != models.OutboxNeedsReview {
			t.Errorf("posting with two current roles: got %v, status %q, %v", err, stored.Status, readErr)
		}
		approved := approvedBefore(t, answer)
		got := claim(t)
		defer finish(t, got)
		if got.Entry.ID != approved.ID || !strings.Contains(got.Refused, "no longer gives") || got.Entry.Status != models.OutboxFailed {
			t.Errorf("taking it with two current roles: got status %q, refused %q", got.Entry.Status, got.Refused)
		}
	})

	// The profile is read again at each check: an answer it gave when the
	// application was prepared does not outlive a change to it.
	t.Run("a location answer after the stored location changes", func(t *testing.T) {
		answer := given("Are you based in Portugal?", "profile", "Yes", "", yesNo...)
		entry := composed(t, answer)
		moved := janeProfile()
		moved.Location = "Leeds, United Kingdom"
		if err := st.SaveProfile(ctx, jane.ID, moved); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := st.SaveProfile(ctx, jane.ID, janeProfile()); err != nil {
				t.Fatal(err)
			}
		}()
		var refusal OutboxRefusal
		if _, err := st.ApproveOutboxEntry(ctx, jane.ID, entry.ID, entry.Version); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "no longer") {
			t.Errorf("approving it must be refused, got %v", err)
		}
		if _, err := st.CancelOutboxEntry(ctx, jane.ID, entry.ID); err != nil {
			t.Fatal(err)
		}
		entry = approvedBefore(t, answer)
		got := claim(t)
		defer finish(t, got)
		if got.Entry.ID != entry.ID || !strings.Contains(got.Refused, "no longer") || got.Entry.Status != models.OutboxFailed {
			t.Errorf("want it failed, got status %q, refused %q", got.Entry.Status, got.Refused)
		}
	})

	// The bank keeps one answer per compared question, so saving an answer to
	// a question that compares alike rewords the saved one.
	t.Run("an approved own answer whose bank record changes before sending", func(t *testing.T) {
		const peru = "Are you authorized to work in <Peru>?"
		carried := func(t *testing.T) (models.AnswerEntry, models.OutboxEntry) {
			t.Helper()
			saved := own(t, peru, "Yes")
			entry := composed(t, given(peru, "bank", "Yes", saved.ID, yesNo...))
			entry, err := st.ApproveOutboxEntry(ctx, jane.ID, entry.ID, entry.Version)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE application_outbox SET approved_at=approved_at-interval '1 minute' WHERE id=$1`, entry.ID); err != nil {
				t.Fatal(err)
			}
			return saved, entry
		}
		reword := func(t *testing.T, id string) {
			t.Helper()
			if _, err := pool.Exec(ctx, `UPDATE answer_bank SET question_text='Are you authorized to work in <Chile>?' WHERE id=$1`, id); err != nil {
				t.Fatal(err)
			}
		}

		t.Run("saved again for another place, it goes back to review", func(t *testing.T) {
			saved, entry := carried(t)
			again := saved
			again.ID, again.QuestionText = "", "Are you authorized to work in <Chile>?"
			if resaved, err := st.SaveAnswer(ctx, jane.ID, again); err != nil || resaved.ID != saved.ID {
				t.Fatalf("saving the answer again: %+v, %v", resaved, err)
			}
			stored, err := st.OutboxEntry(ctx, jane.ID, entry.ID)
			if err != nil || stored.Status != models.OutboxNeedsReview || !slices.Contains(stored.Notices, AnswerWithdrawnNotice) {
				t.Errorf("want the entry back in review with the notice, got %q, %q, %v", stored.Status, stored.Notices, err)
			}
			var refusal OutboxRefusal
			if _, err := st.ApproveOutboxEntry(ctx, jane.ID, entry.ID, stored.Version); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "worded differently") {
				t.Errorf("approving it again must be refused, got %v", err)
			}
			if _, err := st.CancelOutboxEntry(ctx, jane.ID, entry.ID); err != nil {
				t.Fatal(err)
			}
		})
		t.Run("changed before the claim, it is not taken for sending", func(t *testing.T) {
			saved, entry := carried(t)
			reword(t, saved.ID)
			got := claim(t)
			defer finish(t, got)
			if got.Entry.ID != entry.ID || !strings.Contains(got.Refused, "worded differently") || got.Entry.Status != models.OutboxFailed {
				t.Errorf("want it failed as worded differently, got status %q, refused %q", got.Entry.Status, got.Refused)
			}
		})
		t.Run("changed after the claim, it is not posted", func(t *testing.T) {
			saved, entry := carried(t)
			got := claim(t)
			if got.Entry.ID != entry.ID || got.Refused != "" {
				t.Fatalf("want the unchanged entry taken for sending, got %+v", got)
			}
			reword(t, saved.ID)
			err := st.RecordSubmitAttempt(ctx, got, nil)
			stored, readErr := st.OutboxEntry(ctx, jane.ID, entry.ID)
			if !errors.Is(err, ErrSendStopped) || readErr != nil || stored.Status != models.OutboxNeedsReview {
				t.Errorf("want the send stopped and the entry back in review, got %v, status %q, %v", err, stored.Status, readErr)
			}
			if err == nil {
				// The post was allowed to begin: end it.
				if err := st.FinishOutboxSend(ctx, got, false, "test outcome"); err != nil {
					t.Fatal(err)
				}
				return
			}
			if _, err := st.CancelOutboxEntry(ctx, jane.ID, entry.ID); err != nil {
				t.Fatal(err)
			}
		})
	})
}

// The user's own answer to a question that is theirs alone, saved and found
// through the bank itself: it answers that text for the jobs it reaches, and
// nothing else. Runs on a migrated database named by
// JOBPILOT_TEST_DATABASE_URL, and is skipped without one.
// sameWordingProvider drafts the wording the user approved elsewhere.
type sameWordingProvider struct{}

func (sameWordingProvider) Name() string  { return "same-wording" }
func (sameWordingProvider) Model() string { return "test" }
func (sameWordingProvider) Complete(context.Context, llm.Request) (string, error) {
	return "Yes", nil
}

func TestOwnAnswersThroughTheBankAgainstPostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)
	service := &answers.Service{Bank: st, LLM: llm.New(nil, nil, 0, 0)}

	run := time.Now().Format("20060102150405.000000")
	type person struct {
		id, cv string
	}
	signUp := func(name string) person {
		user, err := st.CreateUser(ctx, "bank-answers-"+name+"-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SaveProfile(ctx, user.ID, janeProfile()); err != nil {
			t.Fatal(err)
		}
		cv, err := st.SaveCV(ctx, user.ID, models.CVDocument{Kind: "base", Filename: name + ".pdf", Format: "pdf", Approved: true, Fingerprint: "bank-answers-" + name + run}, []byte("%PDF-1.4 "+name))
		if err != nil {
			t.Fatal(err)
		}
		return person{user.ID, cv.ID}
	}
	jane, joan := signUp("jane"), signUp("joan")
	jobs := 0
	posting := func(owner person) models.Job {
		jobs++
		name := "bank-answers-" + run + "-" + fmt.Sprint(jobs)
		job, err := st.CreateDiscoveredJob(ctx, owner.id, "", "", "", "", name, models.JobInput{
			Title: "Backend Engineer", Company: "Bank Answers Test " + run, Description: "Build services.", ApplyURL: "https://example.test/" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, user := range []person{jane, joan} {
			if _, err := pool.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,80)`, user.id, job.ID); err != nil {
				t.Fatal(err)
			}
		}
		return job
	}
	// approve saves the answer as the user's own save does.
	approve := func(owner person, question, answer, scope string, job models.Job) models.AnswerEntry {
		t.Helper()
		entry, err := st.SaveAnswer(ctx, owner.id, models.AnswerEntry{
			QuestionKey: answers.Classify(question), QuestionText: question, QuestionNormalized: answers.Normalize(question),
			Answer: answer, RoleFamily: answers.RoleFamily(job.Title), Scope: scope, JobID: job.ID, Source: "human", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	resolve := func(owner person, question string, options []string, job models.Job) answers.Resolution {
		t.Helper()
		resolution, err := service.Resolve(ctx, owner.id, answers.Question{Text: question, Kind: "select", Options: options},
			answers.Subject{Profile: janeProfile(), Job: job})
		if err != nil {
			t.Fatal(err)
		}
		return resolution
	}
	// queued is an application of owner's for job carrying one answer.
	queued := func(owner person, job models.Job, answer models.OutboxAnswer) models.OutboxEntry {
		t.Helper()
		application, err := st.CreateApplication(ctx, owner.id, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, owner.id, models.OutboxEntry{
			JobID: job.ID, ApplicationID: application.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm,
			ATSProvider: "greenhouse", CVDocumentID: owner.cv, Form: map[string]any{"board": "fakeco", "job_id": job.ID}, Answers: []models.OutboxAnswer{answer},
		})
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	carried := func(question string, options []string, answer, entryID string) models.OutboxAnswer {
		return models.OutboxAnswer{Field: "q", Label: question, Type: "select", Options: options, Required: true, Answer: answer, Source: "bank", EntryID: entryID}
	}
	// refused checks that owner's application for job carrying answer is
	// refused at approval, and at the sender's claim once it is stored approved.
	refused := func(t *testing.T, owner person, job models.Job, answer models.OutboxAnswer, why string) {
		t.Helper()
		entry := queued(owner, job, answer)
		var refusal OutboxRefusal
		if _, err := st.ApproveOutboxEntry(ctx, owner.id, entry.ID, entry.Version); !errors.As(err, &refusal) || !strings.Contains(err.Error(), why) {
			t.Errorf("approving %q: want a refusal containing %q, got %v", answer.Label, why, err)
		}
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='approved', approved_at=now()-interval '1 minute' WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		got, ok, err := st.ClaimOutboxEntry(ctx, 0, false, owner.id)
		if err != nil || !ok || got.Entry.ID != entry.ID || !strings.Contains(got.Refused, why) || got.Entry.Status != models.OutboxFailed {
			t.Errorf("claiming %q: want it failed with %q, got %+v, %v, %v", answer.Label, why, got, ok, err)
		}
		if got.Entry.Status == models.OutboxSending {
			if err := st.FinishOutboxSend(ctx, got, false, "test outcome"); err != nil {
				t.Fatal(err)
			}
		}
	}
	unanswered := func(t *testing.T, owner person, question string, options []string, job models.Job) {
		t.Helper()
		if r := resolve(owner, question, options, job); r.Answer != "" || r.Source != answers.SourceUnanswered || r.EntryID != "" || r.Approved {
			t.Errorf("%q (options %q): want it left unanswered, got %q from %q (entry %q)", question, options, r.Answer, r.Source, r.EntryID)
		}
	}
	yesNo := []string{"Yes", "No"}
	const first = "Are you authorized to work in 日本/中国 but not in 香港?"
	const second = "Are you authorized to work in 日本 but not in 中国/香港?"
	const citizen = "Are you a US citizen?"
	const peru = "Are you authorized to work in Peru?"
	job := posting(jane)

	saved := approve(jane, first, "Yes", models.AnswerScopeGlobal, job)
	own := approve(jane, citizen, "No", models.AnswerScopeGlobal, job)

	t.Run("the very question is answered and sent", func(t *testing.T) {
		for _, c := range []struct {
			question, want, id string
		}{{first, "Yes", saved.ID}, {citizen, "No", own.ID}, {"ARE YOU A  US CITIZEN?", "No", own.ID}} {
			r := resolve(jane, c.question, yesNo, job)
			if r.Answer != c.want || r.Source != answers.SourceBank || !r.Approved || r.EntryID != c.id {
				t.Fatalf("%q: want the user's own %q from the bank, got %q from %q (entry %q)", c.question, c.want, r.Answer, r.Source, r.EntryID)
			}
			entry := queued(jane, posting(jane), carried(c.question, yesNo, r.Answer, r.EntryID))
			approved, err := st.ApproveOutboxEntry(ctx, jane.id, entry.ID, entry.Version)
			if err != nil || approved.Status != models.OutboxApproved {
				t.Fatalf("%q: want it approved, got %q, %v", c.question, approved.Status, err)
			}
			if _, err := st.CancelOutboxEntry(ctx, jane.id, entry.ID); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("another place", func(t *testing.T) {
		for _, question := range []string{second, peru, "Are you authorized to work in 日本/中国 but not in 香港? (required)", "Are you a UK citizen?", "Are you a U.S. citizen?"} {
			unanswered(t, jane, question, yesNo, job)
		}
		refused(t, jane, posting(jane), carried(second, yesNo, "Yes", saved.ID), "worded differently")
		refused(t, jane, posting(jane), carried(peru, yesNo, "Yes", saved.ID), "worded differently")
		refused(t, jane, posting(jane), carried("Are you a UK citizen?", yesNo, "No", own.ID), "worded differently")
	})
	t.Run("an option that says more", func(t *testing.T) {
		more := []string{"Yes - permanent resident", "No, I would need a visa"}
		unanswered(t, jane, first, more, job)
		unanswered(t, jane, citizen, more, job)
		refused(t, jane, posting(jane), carried(first, more, "Yes - permanent resident", saved.ID), "says less than the option")
		refused(t, jane, posting(jane), carried(citizen, more, "No, I would need a visa", own.ID), "says less than the option")
	})
	t.Run("another job than the one it was approved for", func(t *testing.T) {
		here, there := posting(jane), posting(jane)
		scoped := approve(jane, peru, "Yes", models.AnswerScopeJob, here)
		if r := resolve(jane, peru, yesNo, here); r.Answer != "Yes" || r.Source != answers.SourceBank || r.EntryID != scoped.ID {
			t.Errorf("for its own job: want the user's own Yes, got %q from %q", r.Answer, r.Source)
		}
		unanswered(t, jane, peru, yesNo, there)
		refused(t, jane, there, carried(peru, yesNo, "Yes", scoped.ID), "another job only")
	})
	t.Run("a draft never stands under the text of an approved answer", func(t *testing.T) {
		drafting := &answers.Service{Bank: st, LLM: llm.New(sameWordingProvider{}, nil, 0, 0)}
		for _, c := range []struct {
			question, location string
		}{
			{"Do you work in a hybrid setup?", "Lisbon, Portugal"},
			{"Are you based in Bangalore?", "Lisbon, Portugal"},
			{"Are you based in Capital REG\u0130ON?", "Capital Region, Denmark"},
			{"Are you authorized to work in Chile?", "Lisbon, Portugal"},
		} {
			// The user approved "Yes" for this job, for other text found under the same comparison.
			here := posting(jane)
			other := c.question + " (optional)"
			kept := approve(jane, other, "Yes", models.AnswerScopeJob, here)
			profile := janeProfile()
			profile.Location = c.location
			for round := 1; round <= 2; round++ {
				r, err := drafting.Resolve(ctx, jane.id, answers.Question{Text: c.question, Kind: "select", Options: yesNo},
					answers.Subject{Profile: profile, Job: here})
				if err != nil || r.Answer != "" || r.Source != answers.SourceUnanswered || r.Approved || r.EntryID != "" {
					t.Errorf("%q, resolved for the %d. time: want it left unanswered, got %q from %q (approved %v, entry %q), %v",
						c.question, round, r.Answer, r.Source, r.Approved, r.EntryID, err)
				}
			}
			bank, err := st.ListAnswers(ctx, jane.id, "")
			if err != nil {
				t.Fatal(err)
			}
			var under []models.AnswerEntry
			for _, entry := range bank {
				if entry.QuestionNormalized == answers.Normalize(c.question) {
					under = append(under, entry)
				}
			}
			if len(under) != 1 || under[0].ID != kept.ID || under[0].QuestionText != other || under[0].Answer != "Yes" || !under[0].Approved {
				t.Errorf("%q: want the approved answer unchanged and alone under that text, got %+v", c.question, under)
			}
			refused(t, jane, here, carried(c.question, yesNo, "Yes", kept.ID), "worded differently")
		}
	})
	t.Run("another user's answer", func(t *testing.T) {
		unanswered(t, joan, first, yesNo, job)
		unanswered(t, joan, citizen, yesNo, job)
		refused(t, joan, posting(joan), carried(first, yesNo, "Yes", saved.ID), "deleted or is no longer approved")
		refused(t, joan, posting(joan), carried(citizen, yesNo, "No", own.ID), "deleted or is no longer approved")
	})

	// Answers about the current employer that an older version saved under the
	// key of a fact, in each scope: none is reused for the fact's own question,
	// and each still answers its own.
	t.Run("answers about the current employer saved under an old key", func(t *testing.T) {
		const career, tenure = "How many years of professional experience do you have?", "How many years of experience do you have at your current company?"
		for _, scope := range []string{models.AnswerScopeJob, models.AnswerScopeRoleFamily, models.AnswerScopeGlobal} {
			owner := signUp("tenure-" + scope)
			job := posting(jane)
			subject := answers.Subject{Profile: janeProfile(), Job: job}
			subject.Profile.YearsExperience = 0
			old, err := st.SaveAnswer(ctx, owner.id, models.AnswerEntry{
				QuestionKey: answers.KeyYearsExperience, QuestionText: tenure, QuestionNormalized: answers.Normalize(tenure),
				Answer: "3", RoleFamily: answers.RoleFamily(job.Title), Scope: scope, JobID: job.ID, Source: "human", Approved: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := service.Resolve(ctx, owner.id, answers.Question{Text: career}, subject)
			if err != nil {
				t.Fatal(err)
			}
			if got.Answer != "" || got.Source != answers.SourceUnanswered {
				t.Errorf("%s: the career question got %+v", scope, got)
			}
			got, err = service.Resolve(ctx, owner.id, answers.Question{Text: tenure}, subject)
			if err != nil {
				t.Fatal(err)
			}
			if got.Answer != "3" || got.EntryID != old.ID || !got.Approved {
				t.Errorf("%s: its own question got %+v", scope, got)
			}
		}
	})

	// Two questions that compare alike keep an answer each, in scopes of their
	// own. The one saved for the text asked is used, whichever is narrower.
	t.Run("a narrower answer to a question that only compares alike", func(t *testing.T) {
		const asked, alike = "Why are you leaving your current employer?", "Why are you leaving your current employer? (optional)"
		if answers.Normalize(asked) != answers.Normalize(alike) {
			t.Fatal("the two questions must compare alike")
		}
		const job, family, global = models.AnswerScopeJob, models.AnswerScopeRoleFamily, models.AnswerScopeGlobal
		approve(joan, asked, "Joan's reason", global, posting(joan))
		for n, c := range []struct{ narrow, wide string }{{job, family}, {job, global}, {family, global}} {
			owner := signUp(fmt.Sprintf("alike-%d", n))
			at := posting(owner)
			approve(owner, alike, "Relocation", c.narrow, at)
			if got := resolve(owner, asked, nil, at); got.Answer != "" || got.Source != answers.SourceUnanswered {
				t.Errorf("%s alone: got %+v", c.narrow, got)
			}
			right := approve(owner, asked, "Career growth", c.wide, at)
			if got := resolve(owner, asked, nil, at); got.Answer != "Career growth" || got.EntryID != right.ID || !got.Approved {
				t.Errorf("%s hides %s: got %+v", c.narrow, c.wide, got)
			}
			if got := resolve(owner, alike, nil, at); got.Answer != "Relocation" {
				t.Errorf("%s: its own question got %+v", c.narrow, got)
			}
			if _, err := pool.Exec(ctx, `UPDATE answer_bank SET approved=false WHERE id=$1`, right.ID); err != nil {
				t.Fatal(err)
			}
			if got := resolve(owner, asked, nil, at); got.Answer != "" {
				t.Errorf("a draft was used: %+v", got)
			}
		}
		// An answer kept for one job is none for the next.
		owner := signUp("alike-jobs")
		first, second := posting(owner), posting(owner)
		approve(owner, asked, "Career growth", job, first)
		approve(owner, alike, "Relocation", global, first)
		if got := resolve(owner, asked, nil, second); got.Answer != "" {
			t.Errorf("another job's answer was used: %+v", got)
		}
	})
}

// stopped expects the send to stop before its post and the entry to go back to
// the user, and cancels it.
func stopped(t *testing.T, st *Store, claim OutboxClaim, user, id, name string) {
	t.Helper()
	ctx := context.Background()
	err := st.RecordSubmitAttempt(ctx, claim, nil)
	stored, readErr := st.OutboxEntry(ctx, user, id)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if !errors.Is(err, ErrSendStopped) || stored.Status != models.OutboxNeedsReview || !slices.Contains(stored.Notices, AnswerWithdrawnNotice) {
		t.Errorf("%s, before the post: got %v, status %q, %q", name, err, stored.Status, stored.Notices)
	}
	if _, err := st.CancelOutboxEntry(ctx, user, id); err != nil {
		t.Fatal(err)
	}
}
