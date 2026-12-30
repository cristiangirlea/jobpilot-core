package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/models"
)

func (a applicant) postOutbox(token, path, body string) (int, models.OutboxEntry, map[string]string) {
	a.t.Helper()
	w := call(a.t, a.h, http.MethodPost, "/api/outbox/"+path, token, body)
	var entry models.OutboxEntry
	refusal := map[string]string{}
	if w.Code < 300 {
		_ = json.Unmarshal(w.Body.Bytes(), &entry)
	} else {
		_ = json.Unmarshal(w.Body.Bytes(), &refusal)
	}
	return w.Code, entry, refusal
}

// An agent proposes, the user accepts in the browser, and the wording stays
// when the application is prepared again, until the form asks something else
// or the profile is corrected. Nothing of it asks the employer anything.
func TestCorrectingAnApplicationPostgres(t *testing.T) {
	var board hits
	question := "Which tools do you use daily?"
	boardSite := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		board.add(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"title":"Backend Engineer","company_name":"Example","questions":[
			{"label":%q,"required":true,"fields":[{"name":"question_1","type":"input_text"}]}]}`, question)
	}))
	t.Cleanup(boardSite.Close)
	e := newComposeEnv(t, "corrections", func(s *Server) { s.ATS = ats.NewReader().WithGreenhouseBase(boardSite.URL) })
	ana := e.applicant("corrections-ana")
	agent, _, err := e.st.CreateAgentToken(e.ctx, ana.user.ID, "corrections", []string{auth.ScopeRead, auth.ScopeWrite}, nil)
	if err != nil {
		t.Fatal(err)
	}
	reader, _, err := e.st.CreateAgentToken(e.ctx, ana.user.ID, "reader", []string{auth.ScopeRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	job := ana.job("corrected", "greenhouse", "https://boards.greenhouse.io/example"+fmt.Sprint(time.Now().UnixNano())+"/jobs/1")
	code, entry := ana.compose(job)
	if code != http.StatusCreated || len(entry.Answers) != 1 || entry.CoverLetter == "" {
		t.Fatalf("composing: %d %+v", code, entry)
	}
	asked := board.total()

	propose := func(token string, version int64, rest string) (int, models.OutboxEntry, map[string]string) {
		t.Helper()
		return ana.postOutbox(token, entry.ID+"/corrections", fmt.Sprintf(`{"version":%d,"basis":"The stored profile.",%s}`, version, rest))
	}
	if code, _, _ = propose(reader, entry.Version, `"cover_letter":"Hello."`); code != http.StatusForbidden {
		t.Errorf("a read-only token proposed: %d", code)
	}
	if code, _, _ = propose(agent, entry.Version, `"cover_letter":"Hello.","approved":true`); code != http.StatusBadRequest {
		t.Errorf("an unknown field: %d", code)
	}
	if code, _, no := propose(agent, entry.Version, `"field":"nothing","answer":"Hello."`); code != http.StatusUnprocessableEntity || no["error"] == "" {
		t.Errorf("an unknown question: %d %v", code, no)
	}
	if code, _, no := propose(agent, entry.Version+1, `"cover_letter":"Hello."`); code != http.StatusConflict || no["code"] != OutboxChangedCode {
		t.Errorf("another version: %d %v", code, no)
	}
	code, proposed, no := propose(agent, entry.Version, `"cover_letter":"Dear team, I build payment services."`)
	if code != http.StatusCreated || len(proposed.Corrections) != 1 || proposed.CoverLetter != entry.CoverLetter {
		t.Fatalf("proposing: %d %+v %v", code, proposed, no)
	}
	letter := proposed.Corrections[0]
	if letter.ProposedBy != "agent" || letter.Status != "pending" {
		t.Errorf("the proposal: %+v", letter)
	}
	// An agent that signed in as the user says so itself, and nobody else can be named.
	for by, want := range map[string]string{`"agent"`: "agent", `""`: "user"} {
		code, mine, no := propose(ana.session, entry.Version, fmt.Sprintf(`"cover_letter":"Dear team, by %s.","replaces":%q,"proposed_by":%s`, want, letter.ID, by))
		if code != http.StatusCreated {
			t.Fatalf("proposing in a session: %d %v", code, no)
		}
		for _, x := range mine.Corrections {
			if x.Status == "pending" {
				letter = x
			}
		}
		if letter.ProposedBy != want {
			t.Errorf("proposed by %s in a session: %+v", by, letter)
		}
	}
	if code, _, _ = propose(agent, entry.Version, fmt.Sprintf(`"cover_letter":"Dear team.","replaces":%q,"proposed_by":"user"`, letter.ID)); code != http.StatusUnprocessableEntity {
		t.Errorf("an agent proposed in the user's name: %d", code)
	}
	if code, proposed, no = propose(agent, entry.Version, `"field":"question_1","answer":"Go and PostgreSQL."`); code != http.StatusCreated {
		t.Fatalf("proposing an answer: %d %v", code, no)
	}
	answer := proposed.Corrections[0]
	if answer.Field != "question_1" {
		answer = proposed.Corrections[1]
	}

	decide := func(token, id, verb string, version int64) (int, models.OutboxEntry, map[string]string) {
		t.Helper()
		return ana.postOutbox(token, entry.ID+"/corrections/"+id+"/"+verb, fmt.Sprintf(`{"version":%d}`, version))
	}
	for _, verb := range []string{"accept", "decline"} {
		if code, _, no := decide(agent, letter.ID, verb, entry.Version); code != http.StatusForbidden || no["error"] != CorrectionNeedsSession {
			t.Errorf("an agent may %s: %d %v", verb, code, no)
		}
	}
	bob := e.applicant("corrections-bob")
	if code, _, _ = bob.postOutbox(bob.session, entry.ID+"/corrections/"+letter.ID+"/accept", fmt.Sprintf(`{"version":%d}`, entry.Version)); code != http.StatusNotFound {
		t.Errorf("another account accepted: %d", code)
	}
	code, now, no := decide(ana.session, letter.ID, "accept", entry.Version)
	if code != http.StatusOK || now.CoverLetter != letter.Text || now.CoverLetterSource != "correction" {
		t.Fatalf("accepting: %d %+v %v", code, now, no)
	}
	if code, _, no = decide(ana.session, answer.ID, "accept", entry.Version); code != http.StatusConflict || no["code"] != OutboxChangedCode {
		t.Errorf("a decision on the version before: %d %v", code, no)
	}
	if code, now, no = decide(ana.session, answer.ID, "accept", now.Version); code != http.StatusOK || now.Answers[0].Answer != "Go and PostgreSQL." || blockedBy(now, question) {
		t.Fatalf("accepting the answer: %d %+v %v", code, now, no)
	}
	if got := board.total(); got != asked {
		t.Errorf("correcting asked the employer's board %d times", got-asked)
	}

	if code, now = ana.compose(job); code != http.StatusCreated || now.CoverLetter != letter.Text || now.Answers[0].Answer != "Go and PostgreSQL." || now.Answers[0].Source != "correction" || blockedBy(now, question) {
		t.Fatalf("preparing again: %d %+v", code, now)
	}
	question = "Which city do you live in?"
	if code, now = ana.compose(job); code != http.StatusCreated || now.CoverLetter != letter.Text || now.Answers[0].Source == "correction" || !noticed(now, `The corrected answer to "Which tools do you use daily?" was not kept`) {
		t.Fatalf("another question in the same field: %d %+v", code, now)
	}
	ana.correct("Backend engineer for payment services.")
	if code, now = ana.compose(job); code != http.StatusCreated || now.CoverLetter == letter.Text || now.CoverLetterSource == "correction" || !noticed(now, "The corrected cover letter was not kept") {
		t.Fatalf("after the profile was corrected: %d %+v", code, now)
	}
}

// A profile read wrongly from a CV would put a section heading where the
// applicant's name or title belongs, so no letter is written from it.
func TestNoLetterIsWrittenFromAHeadingPostgres(t *testing.T) {
	e := newComposeEnv(t, "headings", nil)
	ana := e.applicant("headings-ana")
	profile, err := e.st.Profile(e.ctx, ana.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	profile.CurrentTitle = "SKILLS"
	if err = e.st.SaveProfile(e.ctx, ana.user.ID, profile); err != nil {
		t.Fatal(err)
	}
	job := ana.posting("Platform Engineer")
	generate := func() int { return call(t, ana.h, http.MethodPost, "/api/jobs/"+job+"/generate", ana.session, "").Code }
	if w := call(t, ana.h, http.MethodPost, "/api/jobs/"+job+"/generate", ana.session, ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "current title in your profile") {
		t.Errorf("generating from a heading: %d %s", w.Code, w.Body)
	}
	// The question whose template answer is the letter itself.
	w := call(t, ana.h, http.MethodPost, "/api/jobs/"+job+"/answers", ana.session, `{"questions":[{"text":"Additional information"},{"text":"Tell us about yourself"}]}`)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "SKILLS") {
		t.Errorf("answering from a heading: %d %s", w.Code, w.Body)
	}
	code, entry := ana.compose(job)
	if code != http.StatusCreated || entry.CoverLetter != "" || entry.Status != models.OutboxNeedsReview || !blockedBy(entry, `"SKILLS"`) {
		t.Fatalf("from a heading: %d %+v", code, entry)
	}
	profile.CurrentTitle = "Platform Engineer"
	if err = e.st.SaveProfile(e.ctx, ana.user.ID, profile); err != nil {
		t.Fatal(err)
	}
	if code, entry = ana.compose(job); code != http.StatusCreated || entry.CoverLetter == "" || strings.Contains(entry.CoverLetter, "SKILLS") || blockedBy(entry, "cover letter was written") {
		t.Fatalf("once corrected: %d %+v", code, entry)
	}
	if code := generate(); code != http.StatusOK {
		t.Errorf("generating once corrected: %d", code)
	}
}
