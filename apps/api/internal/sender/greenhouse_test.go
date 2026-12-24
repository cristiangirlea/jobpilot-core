package sender

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"jobpilot/core/api/internal/generator"
	"jobpilot/core/api/internal/models"
)

// formPage is a plain application form like the one a CAPTCHA-free employer
// serves: a hidden token, text fields, a select whose option values are ids,
// the CV upload, a cover letter box, and a declaration left to the applicant.
const formPage = `<!doctype html><html><body>
<form id="search" method="get" action="/search"><input name="q"></form>
<form method="post" action="/fakeco/jobs/1/applications" enctype="multipart/form-data">
  <input type="hidden" name="token" value="t-123">
  <input name="first_name" required>
  <input name="email" type="email" required>
  <select name="question_9"><option value="">Choose</option><option value="901">Yes</option><option value="902">No</option></select>
  <input type="file" name="resume" required>
  <textarea name="cover_letter"></textarea>
  <input type="checkbox" name="question_7" value="1">
  <input name="disabled_one" disabled required>
  <button type="submit" name="go">Submit</button>
</form></body></html>`

func answers() []models.OutboxAnswer {
	return []models.OutboxAnswer{
		{Field: "first_name", Label: "First Name", Answer: "Ana", Source: "profile", Required: true},
		{Field: "email", Label: "Email", Answer: "ana@example.test", Source: "profile", Required: true},
		{Field: "question_9", Label: "Do you need sponsorship?", Answer: "No", Source: "profile", Type: "select"},
		{Field: "resume", Label: "Resume/CV", Answer: "(the approved CV is attached)", Source: "cv", Required: true},
		{Field: "cover_letter", Label: "Cover Letter", Answer: "(the composed cover letter is attached)", Source: "cover_letter"},
		{Field: "question_7", Label: "I confirm the wording is my own", Source: "declaration"},
	}
}

// employer serves formPage (or page) at /fakeco/jobs/1 and records each post.
type employer struct {
	mu       sync.Mutex
	page     string
	status   int
	reply    string
	location string
	posts    []*http.Request
	parts    map[string]string
	values   map[string][]string
	files    map[string]string
	agent    string
	server   *httptest.Server
}

func newEmployer(t *testing.T) *employer {
	e := &employer{page: formPage, status: http.StatusOK, reply: "<p>Thank you for applying.</p>"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fakeco/jobs/1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, e.page)
	})
	mux.HandleFunc("POST /fakeco/jobs/1/applications", func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.posts = append(e.posts, r)
		e.agent = r.UserAgent()
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		e.parts, e.files = map[string]string{}, map[string]string{}
		e.values = r.MultipartForm.Value
		for name, values := range r.MultipartForm.Value {
			e.parts[name] = values[0]
		}
		for name, headers := range r.MultipartForm.File {
			f, _ := headers[0].Open()
			data, _ := io.ReadAll(f)
			e.files[name] = headers[0].Filename + ":" + string(data)
		}
		if e.location != "" {
			w.Header().Set("Location", e.location)
		}
		w.WriteHeader(e.status)
		_, _ = io.WriteString(w, e.reply)
	})
	e.server = httptest.NewServer(mux)
	t.Cleanup(e.server.Close)
	return e
}

func (e *employer) posted() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.posts)
}

func submission(before *int) Submission {
	return Submission{
		Board: "fakeco", JobID: "1", Answers: answers(), CoverLetter: "Dear team,\nI would like to apply.",
		CV:         &File{Name: "ana-cv.pdf", ContentType: "application/pdf", Data: []byte("%PDF-1.4 ana")},
		BeforePost: func() error { *before++; return nil },
	}
}

func TestSubmitFillsTheFormAndPostsIt(t *testing.T) {
	e := newEmployer(t)
	before := 0
	if err := NewGreenhouse(e.server.URL).Submit(context.Background(), submission(&before)); err != nil {
		t.Fatalf("a plain form with every answer should send: %v", err)
	}
	if before != 1 || e.posted() != 1 {
		t.Fatalf("expected the attempt recorded once and one post, got %d and %d", before, e.posted())
	}
	want := map[string]string{
		"token": "t-123", "first_name": "Ana", "email": "ana@example.test",
		"question_9": "902", "cover_letter": "Dear team,\nI would like to apply.",
	}
	for name, value := range want {
		if e.parts[name] != value {
			t.Errorf("field %s: got %q, want %q", name, e.parts[name], value)
		}
	}
	if len(e.parts) != len(want) {
		t.Errorf("only the answers and the page's hidden values are sent, got %v", e.parts)
	}
	if e.files["resume"] != "ana-cv.pdf:%PDF-1.4 ana" {
		t.Errorf("the approved CV should be uploaded as the resume, got %q", e.files["resume"])
	}
	if !strings.HasPrefix(e.agent, "JobPilot") {
		t.Errorf("the sender must say what it is, got user agent %q", e.agent)
	}
}

func TestInterviewAnswersMatchSentForm(t *testing.T) {
	for _, tc := range []struct {
		name, source, value string
		required, review    bool
		want                bool
	}{
		{"profile", "profile", " Exact\n", false, false, true},
		{"bank", "bank", " Exact\n", false, false, true},
		{"human", "human", " Exact\n", false, false, true},
		{"AI draft", "ai", "Draft", false, true, false},
		{"template draft", "template", "Draft", false, true, false},
		{"required AI checked at approval", "ai", "Reviewed", true, true, true},
		{"required template checked at approval", "template", "Reviewed", true, true, true},
		{"reviewed AI", "ai", "Reviewed", false, false, true},
		{"reviewed template", "template", "Reviewed", false, false, true},
		{"declaration", "declaration", "Yes", true, false, false},
		{"personal", "personal", "Yes", true, false, false},
		{"upload", "upload", "File", true, false, false},
		{"blank", "human", " \n\t", false, false, false},
		{"empty", "profile", "", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEmployer(t)
			e.page = strings.Replace(formPage, `<textarea name="cover_letter">`, `<textarea name="value"></textarea><textarea name="cover_letter">`, 1)
			before := 0
			sub := submission(&before)
			sub.Answers = append(sub.Answers, models.OutboxAnswer{Field: "value", Source: tc.source, Answer: tc.value, Required: tc.required, NeedsReview: tc.review})
			if err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub); err != nil {
				t.Fatal(err)
			}
			pack, err := generator.PrepareInterview(models.Application{Status: "interview"}, models.Profile{}, models.JobWithMatch{}, &models.InterviewDocuments{Answers: sub.Answers})
			if err != nil {
				t.Fatal(err)
			}
			_, sent := e.parts["value"]
			included := false
			for _, answer := range pack.SentDocuments.Answers {
				if answer.Field == "value" {
					included = true
					if answer.Answer != e.parts["value"] {
						t.Fatalf("pack and form must preserve the same wording: %q vs %q", answer.Answer, e.parts["value"])
					}
				}
			}
			if sent != tc.want || included != sent {
				t.Fatalf("want sent=%t, form sent=%t, pack included=%t", tc.want, sent, included)
			}
		})
	}
}

// languagesPage adds a "select all that apply" languages question to formPage,
// as a multiple select or a group of checkboxes.
func languagesPage(open, close string) string {
	options := `<option value="501">English</option><option value="502">Romanian</option><option value="503">German</option>`
	if !strings.HasPrefix(open, "<select") {
		options = `<input type="checkbox" name="languages" value="English"><input type="checkbox" name="languages" value="Romanian"><input type="checkbox" name="languages" value="German">`
	}
	return strings.Replace(formPage, `<textarea name="cover_letter">`, open+options+close+`<textarea name="cover_letter">`, 1)
}

// withLanguage adds one more option, after German, to a multiple-select
// languagesPage.
func withLanguage(label string) string {
	page := languagesPage(`<select name="languages" multiple>`, `</select>`)
	return strings.Replace(page, `German</option>`, `German</option><option value="504">`+label+`</option>`, 1)
}

func languages(selections ...string) models.OutboxAnswer {
	return models.OutboxAnswer{Field: "languages", Label: "Which languages do you speak?", Type: "multiselect", Answer: strings.Join(selections, ", "), Selections: selections, Source: "profile"}
}

func TestSubmitSendsEachMultiSelectSelection(t *testing.T) {
	for _, c := range []struct {
		name, page   string
		answer, want []string
	}{
		{name: "a multiple select", page: languagesPage(`<select name="languages" multiple>`, `</select>`), answer: []string{"English", "Romanian"}, want: []string{"501", "502"}},
		{name: "a checkbox group", page: languagesPage(`<div>`, `</div>`), answer: []string{"English", "Romanian"}, want: []string{"English", "Romanian"}},
		{name: "a single selection", page: languagesPage(`<select name="languages" multiple>`, `</select>`), answer: []string{"German"}, want: []string{"503"}},
		{name: "an option with a comma in it", page: withLanguage("English, fluent"), answer: []string{"English, fluent"}, want: []string{"504"}},
		{name: "an option with a comma in it and another", page: withLanguage("English, fluent"), answer: []string{"German", "English, fluent"}, want: []string{"503", "504"}},
		{name: "one option that reads like two others", page: withLanguage("English, Romanian"), answer: []string{"English, Romanian"}, want: []string{"504"}},
		{name: "two options that read like another", page: withLanguage("English, Romanian"), answer: []string{"English", "Romanian"}, want: []string{"501", "502"}},
		{name: "a selection named twice", page: languagesPage(`<select name="languages" multiple>`, `</select>`), answer: []string{"English", "Romanian", "english"}, want: []string{"501", "502"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEmployer(t)
			e.page = c.page
			before := 0
			sub := submission(&before)
			sub.Answers = append(sub.Answers, languages(c.answer...))
			if err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub); err != nil {
				t.Fatalf("a multi-select answer the form offers should send: %v", err)
			}
			if got := e.values["languages"]; strings.Join(got, "|") != strings.Join(c.want, "|") {
				t.Fatalf("each selection is its own value under the field's name: got %q, want %q", got, c.want)
			}
		})
	}
}

// A selection that is one option's label and another option's value names two
// options: the entry is handed back and nothing reaches the employer.
func TestSubmitHandsBackALabelThatIsAnotherOptionsValue(t *testing.T) {
	e := newEmployer(t)
	e.page = withLanguage("501")
	before := 0
	sub := submission(&before)
	sub.Answers = append(sub.Answers, languages("German", "501"))
	err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub)
	var hand HandBack
	if !errors.As(err, &hand) || e.posted() != 0 {
		t.Fatalf("an ambiguous selection should be handed back unsent, got %v and %d posts", err, e.posted())
	}
}

// An answer kept only as text, as older entries hold it, is not split to find
// its selections: the entry is handed back.
func TestSubmitHandsBackAMultiSelectAnswerWithNoList(t *testing.T) {
	e := newEmployer(t)
	e.page = languagesPage(`<select name="languages" multiple>`, `</select>`)
	before := 0
	sub := submission(&before)
	old := languages("English", "Romanian")
	old.Selections = nil
	sub.Answers = append(sub.Answers, old)
	err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub)
	var hand HandBack
	if !errors.As(err, &hand) || e.posted() != 0 {
		t.Fatalf("got %v and %d posts, want it handed back unsent", err, e.posted())
	}
}

// A blank multi-select answer is not sent (models.SendsFormValue): an optional
// question is left empty, and one the form requires is handed back by the
// form's own required check.
func TestSubmitLeavesABlankMultiSelectAnswer(t *testing.T) {
	for _, answer := range []string{"", "  "} {
		e := newEmployer(t)
		e.page = languagesPage(`<select name="languages" multiple>`, `</select>`)
		before := 0
		sub := submission(&before)
		sub.Answers = append(sub.Answers, languages(answer))
		if err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub); err != nil {
			t.Fatalf("an optional blank multi-select answer %q should be skipped: %v", answer, err)
		}
		if got, sent := e.values["languages"]; sent {
			t.Fatalf("an optional blank multi-select answer %q should send nothing, got %q", answer, got)
		}

		e = newEmployer(t)
		e.page = languagesPage(`<select name="languages" multiple required>`, `</select>`)
		before = 0
		sub = submission(&before)
		required := languages(answer)
		required.Required = true
		sub.Answers = append(sub.Answers, required)
		err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub)
		var hand HandBack
		if !errors.As(err, &hand) || !strings.Contains(err.Error(), `"languages"`) || e.posted() != 0 {
			t.Fatalf("a required blank multi-select answer %q should be handed back unsent, got %v and %d posts", answer, err, e.posted())
		}
	}
}

// Answers that are not multi-selects post exactly the one value they did
// before: commas in free text are kept and a single select sends one id.
func TestSubmitSendsOtherAnswersWhole(t *testing.T) {
	e := newEmployer(t)
	e.page = strings.Replace(formPage, `<textarea name="cover_letter">`, `<input name="city"><textarea name="notes"></textarea><textarea name="cover_letter">`, 1)
	before := 0
	sub := submission(&before)
	sub.Answers = append(sub.Answers,
		models.OutboxAnswer{Field: "city", Label: "City", Type: "text", Answer: "Bucharest, Romania", Source: "profile"},
		models.OutboxAnswer{Field: "notes", Label: "Notes", Type: "textarea", Answer: "Go, SQL, and Kubernetes", Source: "profile"},
	)
	if err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub); err != nil {
		t.Fatalf("plain answers should send: %v", err)
	}
	for field, want := range map[string][]string{
		"city":       {"Bucharest, Romania"},
		"notes":      {"Go, SQL, and Kubernetes"},
		"question_9": {"902"},
	} {
		if got := e.values[field]; strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("field %s: got %q, want %q", field, got, want)
		}
	}
}

func TestSubmitHandsBackWhatItMayNotOrCannotFill(t *testing.T) {
	cases := []struct {
		name   string
		page   string
		edit   func(*Submission)
		wantIn string
	}{
		{name: "reCAPTCHA", page: strings.Replace(formPage, "</form>", `<script src="https://www.recaptcha.net/recaptcha/enterprise.js"></script></form>`, 1), wantIn: "CAPTCHA"},
		{name: "hCaptcha", page: strings.Replace(formPage, "</form>", `<div class="h-captcha" data-sitekey="x"></div></form>`, 1), wantIn: "CAPTCHA"},
		{name: "Turnstile", page: strings.Replace(formPage, "</form>", `<div class="cf-turnstile"></div></form>`, 1), wantIn: "CAPTCHA"},
		{name: "a script-built form", page: `<html><body><div id="app"></div><script src="/app.js"></script></body></html>`, wantIn: "not a plain web form"},
		{name: "a question the form no longer has", page: strings.Replace(formPage, `name="email"`, `name="email_address"`, 1), wantIn: `"Email"`},
		{name: "an answer the select does not offer", edit: func(s *Submission) { s.Answers[2].Answer = "Maybe" }, wantIn: "as a choice"},
		{name: "a multi-select answer with a selection the form does not offer", page: languagesPage(`<select name="languages" multiple>`, `</select>`), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English", "Klingon"))
		}, wantIn: "as a choice"},
		{name: "a multi-select answer the form's options read two ways", page: withLanguage("English, Romanian"), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English, Romanian"))
			s.Answers[len(s.Answers)-1].Selections = nil
		}, wantIn: "as a choice"},
		{name: "several selections for a radio group", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<input type="radio" name="languages" value="English"><input type="radio" name="languages" value="Romanian"><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English", "Romanian"))
		}, wantIn: "as a choice"},
		{name: "several selections in an answer that is not a multi-select", page: languagesPage(`<div>`, `</div>`), edit: func(s *Submission) {
			answer := languages("English, Romanian")
			answer.Type = "select"
			s.Answers = append(s.Answers, answer)
		}, wantIn: "as a choice"},
		{name: "several selections for a single-choice select", page: languagesPage(`<select name="languages">`, `</select>`), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English", "Romanian"))
		}, wantIn: "as a choice"},
		{name: "a selection that is now another option's value", page: languagesPage(`<select name="languages" multiple><option value="English">French</option>`, `</select>`), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("French", "501"))
		}, wantIn: "as a choice"},
		{name: "a selection another option is shown as", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="7">New York</option><option value="8" label="New  York">NYC</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("New  York"))
		}, wantIn: "as a choice"},
		{name: "a selection shown for another that posts other spaces", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="en US">English</option><option label="English">en&nbsp;US</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English"))
		}, wantIn: "as a choice"},
		{name: "a selection whose value another text posts", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="7">English</option><option value="7" label="English">German</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English"))
		}, wantIn: "as a choice"},
		{name: "a selection a browser shows without a word", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="7">Remote, <script type="text/plain">no </script>travel</option><option value="8">Remote</option><option value="9">No travel</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("Remote, no travel"))
		}, wantIn: "as a choice"},
		{name: "a selection a browser shows as a blank", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="7" label="&nbsp;">Remote, no travel</option><option value="8">Remote</option><option value="9">No travel</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("Remote, no travel"))
		}, wantIn: "as a choice"},
		{name: "a selection only a hidden value matches", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="English">German</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English"))
		}, wantIn: "as a choice"},
		{name: "a selection whose value another option posts too", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="7">English</option><option value="7">Romanian</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English"))
		}, wantIn: "as a choice"},
		{name: "the other selection whose value is shared", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="7">English</option><option value="7">Romanian</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("Romanian"))
		}, wantIn: "as a choice"},
		{name: "both selections that share a value", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="7">English</option><option value="7">Romanian</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English", "Romanian"))
		}, wantIn: "as a choice"},
		{name: "a selection only a template offers", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><template><option value="7" label="English"></option></template><option value="8">German</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English"))
		}, wantIn: "as a choice"},
		{name: "a single choice of a label attribute two options share a value under", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages"><option value="7" label="Romanian"></option><option value="7" label="English"></option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, models.OutboxAnswer{Field: "languages", Label: "Language", Type: "select", Answer: "English", Source: "profile"})
		}, wantIn: "as a choice"},
		{name: "a single choice whose option is disabled and is another's value", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages"><optgroup disabled><option value="901">No</option></optgroup><option value="No">Yes</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, models.OutboxAnswer{Field: "languages", Label: "Language", Type: "select", Answer: "No", Source: "profile"})
		}, wantIn: "as a choice"},
		{name: "checkboxes whose values are codes", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<label><input type="checkbox" name="languages" value="501">English</label><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English"))
		}, wantIn: "as a choice"},
		{name: "a selection of a hidden option", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option hidden value="7" label="English"></option><option value="8">German</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English"))
		}, wantIn: "as a choice"},
		{name: "two selections the form has one letter for", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="languages" multiple><option value="7">μ</option></select><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("\u00b5", "\u03bc"))
		}, wantIn: "as a choice"},
		{name: "a multi-select that is now a text box", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<textarea name="languages"></textarea><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English, fluent", "Romanian"))
		}, wantIn: "as a choice"},
		{name: "a multi-select that is now a line of text", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<input name="languages"><textarea name="cover_letter">`, 1), edit: func(s *Submission) {
			s.Answers = append(s.Answers, languages("English"))
		}, wantIn: "as a choice"},
		{name: "a required field the entry does not carry", page: strings.Replace(formPage, `<textarea name="cover_letter">`, `<input name="phone" required><textarea name="cover_letter">`, 1), wantIn: `"phone"`},
		{name: "a form posting to another site", page: strings.Replace(formPage, `action="/fakeco/jobs/1/applications"`, `action="https://elsewhere.example/collect"`, 1), wantIn: "another site"},
		{name: "no CV to attach", edit: func(s *Submission) { s.CV = nil }, wantIn: "CV"},
		{name: "the CV slot is not an upload", page: strings.Replace(formPage, `type="file" name="resume"`, `name="resume"`, 1), wantIn: "as a file"},
		{name: "no job named", edit: func(s *Submission) { s.JobID = "" }, wantIn: "which Greenhouse job"},
		{name: "a page too large to read in full", page: formPage + "<!--" + strings.Repeat("x", pageLimit) + " captcha -->", wantIn: "too large"},
		{name: "a page nested too deep to parse", page: tooDeep(formPage), wantIn: "could not be read"},
		{name: "the attempt cannot be recorded", edit: func(s *Submission) {
			s.BeforePost = func() error { return errors.New("the application is no longer being sent") }
		}, wantIn: "stopped before anything reached the employer"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEmployer(t)
			if c.page != "" {
				e.page = c.page
			}
			before := 0
			sub := submission(&before)
			if c.edit != nil {
				c.edit(&sub)
			}
			err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub)
			var handBack HandBack
			if !errors.As(err, &handBack) || !strings.Contains(err.Error(), c.wantIn) {
				t.Fatalf("expected a hand-back mentioning %q, got %v", c.wantIn, err)
			}
			if e.posted() != 0 || before != 0 {
				t.Fatalf("nothing may be posted, nor an attempt recorded, when the entry is handed back: %d posts, %d attempts", e.posted(), before)
			}
		})
	}
}

func TestSubmitReadsTheEmployersAnswer(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		reply    string
		location string
		sent     bool
		unknown  bool
	}{
		{name: "a confirmation", status: 200, reply: "<p>Thanks!</p>", sent: true},
		{name: "a redirect to a confirmation", status: 303, location: "/fakeco/jobs/1/confirmation", sent: true},
		{name: "a redirect with no destination", status: 303, unknown: true},
		{name: "a redirect back to the form", status: 302, location: "/fakeco/jobs/1?error=true", unknown: true},
		{name: "a redirect back to the post", status: 302, location: "/fakeco/jobs/1/applications/", unknown: true},
		{name: "a challenge in answer", status: 200, reply: `<div class="g-recaptcha"></div>`, unknown: true},
		{name: "an answer too large to read", status: 200, reply: strings.Repeat("x", pageLimit+1), unknown: true},
		{name: "the form again, with errors", status: 200, reply: formPage},
		{name: "an answer nested too deep to parse", status: 200, reply: tooDeep(formPage), unknown: true},
		{name: "a refusal", status: 422},
		{name: "rate limited", status: 429},
		{name: "a server error", status: 502, unknown: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEmployer(t)
			e.status, e.reply, e.location = c.status, c.reply, c.location
			before := 0
			err := NewGreenhouse(e.server.URL).Submit(context.Background(), submission(&before))
			var handBack HandBack
			var unknown Unknown
			switch {
			case c.sent && err != nil:
				t.Fatalf("expected sent, got %v", err)
			case c.unknown && !errors.As(err, &unknown):
				t.Fatalf("expected an unknown outcome, got %v", err)
			case !c.sent && !c.unknown && !errors.As(err, &handBack):
				t.Fatalf("expected a hand-back, got %v", err)
			}
			if e.posted() != 1 || before != 1 {
				t.Fatalf("expected one post after recording it, got %d posts and %d records", e.posted(), before)
			}
		})
	}
}

// A draft a model or the template wrote is sent only once the user approved
// it: approval checks the required ones, so an optional draft stays unsent.
func TestSubmitLeavesOptionalUnreviewedDraftsOut(t *testing.T) {
	e := newEmployer(t)
	e.page = strings.Replace(formPage, `<textarea name="cover_letter">`, `<textarea name="question_why"></textarea><textarea name="question_more"></textarea><textarea name="cover_letter">`, 1)
	before := 0
	sub := submission(&before)
	sub.Answers = append(sub.Answers,
		models.OutboxAnswer{Field: "question_why", Label: "Why us?", Answer: "A drafted reason.", Source: "ai", NeedsReview: true},
		models.OutboxAnswer{Field: "question_more", Label: "Anything else?", Answer: "Template wording.", Source: "template", NeedsReview: true},
		models.OutboxAnswer{Field: "question_9", Label: "Do you need sponsorship?", Answer: "No", Source: "ai", NeedsReview: true, Required: true},
	)
	sub.Answers = append(sub.Answers[:2], sub.Answers[3:]...) // the required AI answer replaces the profile one
	if err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.parts["question_why"]; ok {
		t.Error("an optional AI draft nobody approved must not be sent")
	}
	if _, ok := e.parts["question_more"]; ok {
		t.Error("optional template wording nobody approved must not be sent")
	}
	if e.parts["question_9"] != "902" {
		t.Errorf("a required AI answer passed approval's bank check and is sent, got %q", e.parts["question_9"])
	}
}

// A letter prepared as an upload is not put in a text box, which may ask
// something else now, whatever it was called.
func TestSubmitKeepsAnUploadedLetterOutOfATextBox(t *testing.T) {
	const upload, box, line = `<input type="file" name="cover_letter">`, `<textarea name="cover_letter"></textarea>`, `<input name="cover_letter">`
	const question = `<label>Why are you leaving your current employer? ` + box + `</label>`
	for _, c := range []struct {
		label, kind, control string
		sent                 bool
	}{
		{"Letter explaining why you leave your current employer", "file", box, false},
		{"Letter explaining why you leave your current employer", "file", line, false},
		{"Letter explaining why you leave your current employer", "file", upload, true},
		{"Cover Letter", "file", question, false},
		{"Cover Letter", "file", upload, true},
		{"Cover Letter", "textarea", box, true},
		{"Cover Letter", "textarea", upload, true},
	} {
		e := newEmployer(t)
		e.page = strings.Replace(formPage, box, c.control, 1)
		before := 0
		sub := submission(&before)
		sub.Answers[4].Label, sub.Answers[4].Type = c.label, c.kind
		err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub)
		var hand HandBack
		if c.sent && (err != nil || e.posted() != 1 || !strings.Contains(e.parts["cover_letter"]+e.files["cover_letter"], "Dear team")) {
			t.Errorf("%q as %s in %s: got %v and %d posts, want the letter sent", c.label, c.kind, c.control, err, e.posted())
		}
		if !c.sent && (!errors.As(err, &hand) || !strings.Contains(err.Error(), "has a text box there now") || e.posted() != 0 || before != 0) {
			t.Errorf("%q as %s in %s: got %v, %d attempts and %d posts, want it handed back unsent", c.label, c.kind, c.control, err, before, e.posted())
		}
	}
}

// The form may list a name with a comma in it as two companies by now.
func TestSubmitSendsAnEmployerNameAsOneOption(t *testing.T) {
	for _, c := range []struct{ options, want string }{
		{`<option value="1">Smith</option><option value="2">Jones</option>`, ""},
		{`<option value="1">Smith</option><option value="3">Smith, Jones</option>`, "3"},
		{`<option value="3"> SMITH,  Jones </option>`, "3"},
		// What an option posts is not the company it shows.
		{`<option value="Smith, Jones">Smith</option><option value="2">Jones</option>`, ""},
		{`<option value="Smith, Jones"></option>`, ""},
		// A browser shows the label attribute instead of the text.
		{`<option value="3" label="Contoso">Smith, Jones</option>`, ""},
		{`<option value="3" label=" smith,  jones ">Smith, Jones</option>`, "3"},
		{`<option value="3" label=" ">Smith, Jones</option>`, "3"},
		{`<option value="3">Smith, Jones</option><option value="3">Contoso</option>`, ""},
		{`<option value="3">Smith, Jones</option><option value="4">Smith, Jones</option>`, ""},
		{`<option value="3">Smith, Jones</option><option value="Smith, Jones">Contoso</option>`, ""},
	} {
		e := newEmployer(t)
		e.page = strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="employer" multiple>`+c.options+`</select><textarea name="cover_letter">`, 1)
		before := 0
		sub := submission(&before)
		sub.Answers = append(sub.Answers, models.OutboxAnswer{Field: "employer", Label: "Current employer", Type: "multiselect", Answer: "Smith, Jones", Source: "profile"})
		err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub)
		var hand HandBack
		if c.want == "" && (!errors.As(err, &hand) || e.posted() != 0 || before != 0) {
			t.Errorf("%s: got %v, %d attempts and %d posts, want it handed back unsent", c.options, err, before, e.posted())
		}
		if c.want != "" && (err != nil || strings.Join(e.values["employer"], "|") != c.want) {
			t.Errorf("%s: got %v and %q, want %q sent", c.options, err, e.values["employer"], c.want)
		}
	}
}

// A list of selections holds a name once and as it is, or nothing is sent. An
// application prepared earlier holds the name as text.
func TestSubmitTakesOneSelectionForAnEmployerName(t *testing.T) {
	for _, c := range []struct {
		kind       string
		selections []string
		sent       bool
	}{
		{"multiselect", []string{"Smith, Jones"}, true},
		{"multiselect", nil, true},
		{"multiselect", []string{"Smith", "Jones"}, false},
		{"multiselect", []string{"Smith"}, false},
		{"multiselect", []string{"Smith, Jones", "Smith"}, false},
		{"select", nil, true},
	} {
		e := newEmployer(t)
		e.page = strings.Replace(formPage, `<textarea name="cover_letter">`, `<select name="employer" multiple><option value="1">Smith</option><option value="2">Jones</option><option value="3">Smith, Jones</option></select><textarea name="cover_letter">`, 1)
		before := 0
		sub := submission(&before)
		sub.Answers = append(sub.Answers, models.OutboxAnswer{Field: "employer", Label: "Current employer", Type: c.kind, Answer: "Smith, Jones", Selections: c.selections, Source: "profile"})
		err := NewGreenhouse(e.server.URL).Submit(context.Background(), sub)
		var hand HandBack
		if c.sent && (err != nil || strings.Join(e.values["employer"], "|") != "3") {
			t.Errorf("%s %q: got %v and %q, want 3 sent", c.kind, c.selections, err, e.values["employer"])
		}
		if !c.sent && (!errors.As(err, &hand) || e.posted() != 0 || before != 0) {
			t.Errorf("%s %q: got %v, %d attempts and %d posts, want it handed back unsent", c.kind, c.selections, err, before, e.posted())
		}
	}
}

func TestSubmitTreatsADroppedConnectionAsUnknown(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fakeco/jobs/1", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, formPage) })
	mux.HandleFunc("POST /fakeco/jobs/1/applications", func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	before := 0
	err := NewGreenhouse(server.URL).Submit(context.Background(), submission(&before))
	var unknown Unknown
	if !errors.As(err, &unknown) {
		t.Fatalf("a post with no answer may have arrived and must read as unknown, got %v", err)
	}
}

func TestSubmitHandsBackAFormPageThatIsGoneOrMoved(t *testing.T) {
	for status, wantIn := range map[int]string{404: "is gone", 302: "moved", 503: "answered 503"} {
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Error("nothing may be posted")
			}
			if status == 302 {
				w.Header().Set("Location", "https://careers.example.test/apply")
			}
			w.WriteHeader(status)
		})
		server := httptest.NewServer(mux)
		before := 0
		err := NewGreenhouse(server.URL).Submit(context.Background(), submission(&before))
		server.Close()
		var handBack HandBack
		if !errors.As(err, &handBack) || !strings.Contains(err.Error(), wantIn) || before != 0 {
			t.Fatalf("%d: expected a hand-back mentioning %q before any record, got %v", status, wantIn, err)
		}
	}
}

func TestGreenhouseFormsLiveOnTheHostedBoard(t *testing.T) {
	for base, want := range map[string]string{
		"":                                 "https://job-boards.greenhouse.io",
		"https://boards-api.greenhouse.io": "https://job-boards.greenhouse.io",
		"http://localhost:18999/":          "http://localhost:18999",
	} {
		if got := NewGreenhouse(base).origin; got != want {
			t.Errorf("%q: got %q, want %q", base, got, want)
		}
	}
}

// tooDeep wraps a page in more nested elements than html.Parse accepts (512).
func tooDeep(page string) string {
	return strings.Repeat("<div>", 600) + page + strings.Repeat("</div>", 600)
}
