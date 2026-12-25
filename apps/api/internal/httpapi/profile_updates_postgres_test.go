package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// An agent proposes corrections, the user applies the ones they accept in the
// browser, and what was written from the old facts and not sent waits.
func TestProfileUpdateIsAcceptedFieldByFieldPostgres(t *testing.T) {
	e := newComposeEnv(t, "facts", nil)
	ana, bea := e.applicant("facts"), e.applicant("facts-other")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(e.st.SaveProfile(e.ctx, ana.user.ID, models.Profile{Name: "Alex Example", Email: "alex@example.test", Phone: "555-0100", Summary: "The first summary."}))
	role, err := e.st.AddExperience(e.ctx, ana.user.ID, models.WorkExperience{Company: "Example Works", Title: "Engineer", StartDate: "2019", Current: true, Description: "Built an invented service."})
	must(err)
	project, err := e.st.AddProject(e.ctx, ana.user.ID, models.Project{Name: "Example tool", Description: "A tool.", URL: "https://example.test/tool", Skills: []string{"Go"}})
	must(err)
	agent, _, err := e.st.CreateAgentToken(e.ctx, ana.user.ID, "agent", []string{auth.ScopeRead, auth.ScopeWrite}, nil)
	must(err)

	const path = "/api/profile/repairs"
	propose := func(token, body string) (int, store.ProfileRepair) {
		t.Helper()
		w := call(t, e.h, http.MethodPost, path, token, body)
		var r store.ProfileRepair
		must(json.Unmarshal(w.Body.Bytes(), &r))
		return w.Code, r
	}
	decide := func(token string, r store.ProfileRepair, decision, fingerprint, more string) (int, string) {
		t.Helper()
		w := call(t, e.h, http.MethodPost, path+"/"+r.ID+"/decision", token, fmt.Sprintf(`{"decision":%q,"expected_fingerprint":%q%s}`, decision, fingerprint, more))
		return w.Code, w.Body.String()
	}
	profile := func() models.Profile {
		t.Helper()
		p, err := e.st.Profile(e.ctx, ana.user.ID)
		must(err)
		return p
	}

	// One application in each state; the last belongs to somebody else.
	entries := map[string]models.OutboxEntry{}
	prepare := func(a applicant, name string) {
		t.Helper()
		code, entry := a.compose(a.job(name, "", "https://jobs.example.test/facts/"+name+fmt.Sprint(time.Now().UnixNano())))
		if code != http.StatusCreated || slices.Contains(entry.Blockers, store.FactsBlocker) {
			t.Fatalf("%s: %d, blockers %q", name, code, entry.Blockers)
		}
		entries[name] = entry
	}
	for _, name := range []string{"needs_review", "ready", "approved", "sent", "cancelled"} {
		prepare(ana, name)
		_, err := e.st.SetCVApproval(e.ctx, ana.user.ID, entries[name].CVDocumentID, true)
		must(err)
		_, err = e.st.DB.Exec(e.ctx, `UPDATE application_outbox SET status=$2, approved_at=CASE WHEN $2 IN ('approved','sent') THEN now() END, blockers=CASE WHEN $2='needs_review' THEN blockers ELSE '{}' END WHERE id=$1`, entries[name].ID, name)
		must(err)
	}
	prepare(bea, "hers")
	entry := func(name string) models.OutboxEntry {
		t.Helper()
		user := ana.user.ID
		if name == "hers" {
			user = bea.user.ID
		}
		x, err := e.st.OutboxEntry(e.ctx, user, entries[name].ID)
		must(err)
		return x
	}
	held := func(what string, want ...string) {
		t.Helper()
		for name := range entries {
			x := entry(name)
			if got := slices.Contains(x.Blockers, store.FactsBlocker); got != slices.Contains(want, name) {
				t.Errorf("%s: the %s application is held back: %t", what, name, got)
			} else if got && (x.Status != "needs_review" || x.ApprovedAt != nil) {
				t.Errorf("%s: the %s application is held back and still %s, approved %v", what, name, x.Status, x.ApprovedAt)
			}
		}
	}

	for _, bad := range []string{`{}`, `{"changes":null}`, `{"changes":{}}`, `{"changes":{"user_id":"x"}}`, `{"changes":{"email":"nobody"}}`, `{"changes":{"years_experience":-1}}`,
		`{"changes":{"summary":null}}`, `{"changes":{"languages":["English",null]}}`, `{"changes":{"skills":null}}`, `{"changes":{"skills":[{"name":"Go","years":null}]}}`, `{"changes":{"skills":[null]}}`, `{"changes":{"projects":[{"name":"New","description":"x","skills":null}]}}`, `{"changes":{"summary":"The first summary."}}`, `{"changes":{"summary":"x"},"source_cv_id":"00000000-0000-0000-0000-000000000000"}`, `{"changes":{"summary":"x"},"note":"y"}`} {
		if code, _ := propose(agent, bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	for _, bad := range []string{`{"id":%q,"skills":null}`, `{"id":%q,"skills":["Go",null]}`, `{"id":%q,"url":null}`, `{"id":%q,"remove":null}`} {
		if code, _ := propose(agent, `{"changes":{"projects":[`+fmt.Sprintf(bad, project.ID)+`]}}`); code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, _ := propose(bea.session, fmt.Sprintf(`{"changes":{"experiences":[{"id":%q,"title":"Mine"}]}}`, role.ID)); code != http.StatusBadRequest {
		t.Errorf("somebody else's row: %d", code)
	}

	// An addition replaces nothing an application says.
	code, added := propose(agent, `{"changes":{"projects":[{"name":"Second tool","description":"Another."}],"github":"https://github.com/alex-example"}}`)
	if code != http.StatusOK || added.ProposedBy != store.RepairByAgent || added.Source.ID != "" {
		t.Fatalf("the proposal: %d %+v", code, added)
	}
	if p := profile(); p.GitHub != "" || len(p.Projects) != 1 {
		t.Error("a proposal changed the profile")
	}
	if code, _ := decide(agent, added, "apply", added.BeforeFingerprint, `,"fields":["github"]`); code != http.StatusForbidden {
		t.Errorf("an agent decided: %d", code)
	}
	if code, _ := decide(bea.session, added, "apply", added.BeforeFingerprint, ""); code != http.StatusNotFound {
		t.Errorf("somebody else decided: %d", code)
	}
	if code, body := decide(ana.session, added, "apply", added.BeforeFingerprint, ""); code != http.StatusOK {
		t.Fatalf("applying the additions: %d %s", code, body)
	}
	if p := profile(); p.GitHub == "" || len(p.Projects) != 2 || !slices.ContainsFunc(p.Projects, func(x models.Project) bool { return x.ID == project.ID }) {
		t.Errorf("the additions: %q %+v", p.GitHub, p.Projects)
	}
	held("after an addition")

	// Three changes proposed, two accepted.
	code, fix := propose(agent, fmt.Sprintf(`{"changes":{"summary":"The corrected summary.","phone":"555-0199","experiences":[{"id":%q,"start_date":"2020"}]}}`, role.ID))
	if code != http.StatusOK || len(fix.Changes) != 3 {
		t.Fatalf("the correction: %d %+v", code, fix.Changes)
	}
	for _, fields := range []string{`null`, `[]`, `"summary"`, `["name"]`, `["summary","unknown"]`} {
		if code, _ := decide(ana.session, fix, "apply", fix.BeforeFingerprint, `,"fields":`+fields); code != http.StatusBadRequest {
			t.Errorf("fields %s: %d", fields, code)
		}
	}
	if code, _ := decide(ana.session, fix, "reject", fix.BeforeFingerprint, `,"fields":["summary"]`); code != http.StatusBadRequest {
		t.Errorf("rejecting some fields: %d", code)
	}
	held("after refusals")
	code, body := decide(ana.session, fix, "apply", fix.BeforeFingerprint, `,"fields":["summary","experiences"]`)
	if code != http.StatusOK {
		t.Fatalf("applying two of three: %d %s", code, body)
	}
	must(json.Unmarshal([]byte(body), &fix))
	p := profile()
	if p.Summary != "The corrected summary." || p.Phone != "555-0100" || len(p.Experiences) != 1 || p.Experiences[0].StartDate != "2020" || p.Experiences[0].Description != role.Description || p.Experiences[0].ID != role.ID {
		t.Errorf("after two of three: %q %q %+v", p.Summary, p.Phone, p.Experiences)
	}
	if !slices.Equal(fix.AppliedFields, []string{"summary", "experiences"}) {
		t.Errorf("the record says %q were applied", fix.AppliedFields)
	}
	held("after the correction", "needs_review", "ready", "approved")
	if notices := strings.Join(entry("approved").Notices, "\n"); !strings.Contains(notices, "summary, work experience.") && !strings.Contains(notices, "work experience, summary.") || strings.Contains(notices, "phone") || !strings.Contains(notices, "withdrew that approval") {
		t.Errorf("the approved application says %q", notices)
	}
	if x := entry("sent"); x.Status != "sent" || x.ApprovedAt == nil {
		t.Errorf("a sent application changed: %+v", x)
	}
	if w := call(t, e.h, http.MethodPost, "/api/outbox/"+entries["ready"].ID+"/approve", ana.session, fmt.Sprintf(`{"version":%d}`, entry("ready").Version)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "corrected") || entry("ready").ApprovedAt != nil {
		t.Errorf("a held back application was approved: %d %s", w.Code, w.Body.String())
	}

	// Prepared again it uses the corrected facts and waits no longer.
	if code, again := ana.compose(entries["ready"].JobID); code != http.StatusCreated || slices.Contains(again.Blockers, store.FactsBlocker) {
		t.Errorf("prepared again: %d %q", code, again.Blockers)
	}
	held("after preparing one again", "needs_review", "approved")

	// Undoing the correction replaces facts too.
	if code, body = decide(ana.session, fix, "restore", fix.AppliedFingerprint, ""); code != http.StatusOK {
		t.Fatalf("restoring: %d %s", code, body)
	}
	if p := profile(); p.Summary != "The first summary." || p.Experiences[0].StartDate != "2019" || len(p.Projects) != 2 {
		t.Errorf("after restoring: %+v", p)
	}
	held("after restoring", "needs_review", "ready", "approved")
}

// Projects are changed, removed and added row by row, and undoing it brings
// back each as it was.
func TestProjectsAreCorrectedAndRestoredPostgres(t *testing.T) {
	e := newComposeEnv(t, "projects", nil)
	ana := e.applicant("projects")
	for _, x := range []models.Project{{Name: "A", Description: "First.", URL: "https://example.test/a", Skills: []string{"Go", "SQL"}}, {Name: "B", Description: "Second.", Skills: []string{}}} {
		if _, err := e.st.AddProject(e.ctx, ana.user.ID, x); err != nil {
			t.Fatal(err)
		}
	}
	projects := func() []models.Project {
		t.Helper()
		p, err := e.st.Profile(e.ctx, ana.user.ID)
		if err != nil {
			t.Fatal(err)
		}
		return p.Projects
	}
	was := projects()
	post := func(path, body string) (r store.ProfileRepair) {
		t.Helper()
		w := call(t, e.h, http.MethodPost, path, ana.session, body)
		if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		return r
	}
	r := post("/api/profile/repairs", fmt.Sprintf(`{"changes":{"projects":[{"id":%q,"skills":["Go","SQL","Kafka"]},{"id":%q,"remove":true},{"name":"C","description":"Third."}]}}`, was[0].ID, was[1].ID))
	r = post("/api/profile/repairs/"+r.ID+"/decision", fmt.Sprintf(`{"decision":"apply","expected_fingerprint":%q}`, r.BeforeFingerprint))
	now := projects()
	if len(now) != 2 || now[1].Name != "C" || now[1].ID == "" || now[1].Skills == nil {
		t.Fatalf("after the correction: %+v", now)
	}
	want := was[0]
	want.Skills = []string{"Go", "SQL", "Kafka"}
	if !reflect.DeepEqual(now[0], want) {
		t.Errorf("the changed project: %+v, want %+v", now[0], want)
	}
	post("/api/profile/repairs/"+r.ID+"/decision", fmt.Sprintf(`{"decision":"restore","expected_fingerprint":%q}`, r.AppliedFingerprint))
	if back := projects(); !reflect.DeepEqual(back, was) {
		t.Errorf("after undoing it: %+v, want %+v", back, was)
	}
}

// A correction stops an application on its way to the employer until its post
// begins; one that may have arrived keeps its record and is not sent again.
func TestACorrectionWhileSendingPostgres(t *testing.T) {
	e := newComposeEnv(t, "sending", nil)
	for _, posted := range []bool{false, true} {
		ana := e.applicant("sending")
		_, entry := ana.compose(ana.job(fmt.Sprint("sending-", posted), "", "https://jobs.example.test/sending/"+fmt.Sprint(time.Now().UnixNano())))
		if _, err := e.st.SetCVApproval(e.ctx, ana.user.ID, entry.CVDocumentID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.DB.Exec(e.ctx, `UPDATE application_outbox SET status='approved', approved_at=now(), blockers='{}', channel='ats_form' WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		claim, ok, err := e.st.ClaimOutboxEntry(e.ctx, 0, false, ana.user.ID)
		if err != nil || !ok || claim.Refused != "" {
			t.Fatalf("the claim: %+v, %t, %v", claim, ok, err)
		}
		if posted {
			if err := e.st.RecordSubmitAttempt(e.ctx, claim, nil); err != nil {
				t.Fatal(err)
			}
		}
		ana.correct("A corrected summary.")
		now, err := e.st.OutboxEntry(e.ctx, ana.user.ID, entry.ID)
		if err != nil {
			t.Fatal(err)
		}
		if held := slices.Contains(now.Blockers, store.FactsBlocker); held == posted {
			t.Errorf("posted %t: held back %t", posted, held)
		}
		if !posted {
			if err := e.st.RecordSubmitAttempt(e.ctx, claim, nil); !errors.Is(err, store.ErrSendStopped) {
				t.Errorf("the post of a corrected application: %v", err)
			}
			continue
		}
		if err := e.st.FinishOutboxSend(e.ctx, claim, true, ""); err != nil {
			t.Fatal(err)
		}
		if now, err = e.st.OutboxEntry(e.ctx, ana.user.ID, entry.ID); err != nil || now.Status != models.OutboxSent {
			t.Errorf("after the employer's answer: %s, %v", now.Status, err)
		}
		if _, ok, err := e.st.ClaimOutboxEntry(e.ctx, 0, false, ana.user.ID); err != nil || ok {
			t.Errorf("taken for sending again: %t, %v", ok, err)
		}
	}
}

// A tailored CV states the facts of its day: one from before a correction is
// not attached by itself, and one the user chose says so.
func TestATailoredCVFromBeforeACorrectionPostgres(t *testing.T) {
	e := newComposeEnv(t, "old facts", nil)
	ana := e.applicant("old-facts")
	jobID := ana.job("old-facts", "", "https://jobs.example.test/old-facts/"+fmt.Sprint(time.Now().UnixNano()))
	_, first := ana.compose(jobID)
	if first.CVDecision != decisionGenerated {
		t.Fatalf("the first CV is %s", first.CVDecision)
	}
	approve := func(id string) {
		t.Helper()
		if _, err := e.st.SetCVApproval(e.ctx, ana.user.ID, id, true); err != nil {
			t.Fatal(err)
		}
	}
	ana.correct("A summary to start from.")
	_, first = ana.compose(jobID)
	approve(first.CVDocumentID)
	if _, again := ana.compose(jobID); again.CVDocumentID != first.CVDocumentID {
		t.Fatalf("an approved CV is kept while the facts stand: %s", again.CVDecision)
	}
	if list, err := e.st.ApprovedTailoredCVs(e.ctx, ana.user.ID, "", 10); err != nil || len(list) != 1 {
		t.Fatalf("%d approved CVs, %v", len(list), err)
	}

	ana.correct("A corrected summary.")
	if list, err := e.st.ApprovedTailoredCVs(e.ctx, ana.user.ID, "", 10); err != nil || len(list) != 0 {
		t.Errorf("%d CVs from before the correction can be reused, %v", len(list), err)
	}
	_, fresh := ana.compose(jobID)
	if fresh.CVDocumentID == first.CVDocumentID || fresh.CVDecision != decisionGenerated {
		t.Errorf("the CV from before the correction was attached: %s", fresh.CVDecision)
	}

	// One the user chooses says so at once, and no longer once another is chosen.
	choose := func(id string, says bool) {
		t.Helper()
		w := call(t, e.h, http.MethodPost, "/api/outbox/"+fresh.ID+"/cv", ana.session, fmt.Sprintf(`{"cv_document_id":%q,"version":%d}`, id, fresh.Version))
		if err := json.Unmarshal(w.Body.Bytes(), &fresh); err != nil || w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		if slices.Contains(fresh.Notices, store.CVOldFactsNotice) != says {
			t.Errorf("after choosing a CV the application says %q", fresh.Notices)
		}
	}
	current := fresh.CVDocumentID
	choose(first.CVDocumentID, true)
	choose(first.CVDocumentID, true)
	choose(current, false)
	choose(first.CVDocumentID, true)
	if _, chosen := ana.compose(jobID); chosen.CVDocumentID != first.CVDocumentID || !slices.Contains(chosen.Notices, store.CVOldFactsNotice) {
		t.Errorf("the CV the user chose: %s %q", chosen.CVDecision, chosen.Notices)
	}
	if !strings.Contains(store.CVOldFactsNotice, "before your profile was corrected") {
		t.Errorf("the notice does not say what is wrong with the CV: %q", store.CVOldFactsNotice)
	}
}

// A correction waits while the user's choice of a CV is saved, so the
// application says that the CV is older, or was chosen after the correction.
func TestACorrectionWaitsForTheChoiceOfACVPostgres(t *testing.T) {
	e := newComposeEnv(t, "choice", nil)
	ana := e.applicant("choice")
	_, entry := ana.compose(ana.job("choice", "", "https://jobs.example.test/choice/"+fmt.Sprint(time.Now().UnixNano())))
	corrected, proposal := make(chan struct{}), ana.propose("A corrected summary.")
	racing := poolStore(t, e.st, func(c *pgxpool.Config) {
		c.ConnConfig.Tracer = &beforeQuery{sql: "UPDATE application_outbox SET\n\t\t\tcv_document_id", do: func() {
			go func() { defer close(corrected); ana.accept(proposal) }()
			e.waitsForProfile(ana.user.ID)
		}}
	})
	if _, err := racing.ChooseOutboxCV(e.ctx, ana.user.ID, entry.ID, entry.CVDocumentID, entry.Version); err != nil {
		t.Fatal(err)
	}
	<-corrected
	now, err := e.st.OutboxEntry(e.ctx, ana.user.ID, entry.ID)
	if err != nil || !slices.Contains(now.Blockers, store.FactsBlocker) {
		t.Fatalf("after the correction: %q, %v", now.Blockers, err)
	}
	if now, err = e.st.ChooseOutboxCV(e.ctx, ana.user.ID, entry.ID, entry.CVDocumentID, now.Version); err != nil || !slices.Contains(now.Notices, store.CVOldFactsNotice) {
		t.Errorf("choosing it after the correction: %q, %v", now.Notices, err)
	}
}

// waitsForProfile returns once a correction of the user's profile waits for the lock.
func (e *composeEnv) waitsForProfile(userID string) {
	e.t.Helper()
	for range 200 {
		var waiting bool
		if err := e.st.DB.QueryRow(e.ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks, hashtextextended('profile:'||$1::text,0) k
			WHERE locktype='advisory' AND NOT granted AND ((classid::bigint<<32)|objid::bigint)=k)`, userID).Scan(&waiting); err != nil {
			e.t.Error(err)
			return
		}
		if waiting {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Error("the correction did not wait")
}

// A correction made while an application is prepared holds that one back,
// wherever in the preparation it comes, and none that was read after it.
func TestACorrectionDuringPreparationPostgres(t *testing.T) {
	e := newComposeEnv(t, "race", nil)
	for name, at := range map[string]string{"before its CV is written": "INSERT INTO cv_documents", "before it is stored": "INSERT INTO applications(", "while it is stored": "INSERT INTO application_outbox"} {
		t.Run(name, func(t *testing.T) {
			ana := e.applicant("race")
			jobs := []string{}
			for i := range 2 {
				jobs = append(jobs, ana.job(fmt.Sprint("race-", i, name), "", fmt.Sprintf("https://jobs.example.test/race/%d/%d", i, time.Now().UnixNano())))
			}
			corrected, waits := make(chan struct{}), at == "INSERT INTO application_outbox"
			proposal := ana.propose("A corrected summary.")
			var second models.OutboxEntry
			racing := poolStore(t, e.st, func(c *pgxpool.Config) {
				c.ConnConfig.Tracer = &beforeQuery{sql: at, do: func() {
					correct := func() { defer close(corrected); ana.accept(proposal) }
					if waits {
						go correct()
						e.waitsForProfile(ana.user.ID)
						return
					}
					correct()
					// Read after the correction and stored before the first.
					_, second = ana.compose(jobs[1])
				}}
			})
			w := call(t, (&Server{Store: racing, Secret: e.secret, ATS: e.s.ATS}).Handler(), http.MethodPost, "/api/jobs/"+jobs[0]+"/compose", ana.session, "")
			var first models.OutboxEntry
			if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil || w.Code != http.StatusCreated {
				t.Fatal(w.Code, w.Body.String())
			}
			<-corrected
			if waits {
				_, second = ana.compose(jobs[1])
			}
			first, err := e.st.OutboxEntry(e.ctx, ana.user.ID, first.ID)
			if err != nil || first.Status != "needs_review" || !slices.Contains(first.Blockers, store.FactsBlocker) {
				t.Errorf("the application written from the old facts: %s %q, %v", first.Status, first.Blockers, err)
			}
			second, err = e.st.OutboxEntry(e.ctx, ana.user.ID, second.ID)
			if err != nil || slices.Contains(second.Blockers, store.FactsBlocker) {
				t.Errorf("the application written from the corrected facts: %q, %v", second.Blockers, err)
			}
			for _, x := range []models.OutboxEntry{first, second} {
				if _, err := e.st.SetCVApproval(e.ctx, ana.user.ID, x.CVDocumentID, true); err != nil {
					t.Fatal(err)
				}
			}
			if list, err := e.st.ApprovedTailoredCVs(e.ctx, ana.user.ID, "", 10); err != nil || len(list) != 1 || list[0].ID != second.CVDocumentID {
				t.Errorf("%d CVs can be reused, want the corrected one: %v", len(list), err)
			}
		})
	}
}

// correct has a proposal for the summary accepted.
func (a applicant) correct(summary string) { a.accept(a.propose(summary)) }

func (a applicant) propose(summary string) (r store.ProfileRepair) {
	a.t.Helper()
	w := call(a.t, a.h, http.MethodPost, "/api/profile/repairs", a.session, fmt.Sprintf(`{"changes":{"summary":%q}}`, summary))
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || w.Code != http.StatusOK {
		a.t.Error(w.Code, w.Body.String())
	}
	return r
}

func (a applicant) accept(r store.ProfileRepair) {
	a.t.Helper()
	if w := call(a.t, a.h, http.MethodPost, "/api/profile/repairs/"+r.ID+"/decision", a.session, fmt.Sprintf(`{"decision":"apply","expected_fingerprint":%q}`, r.BeforeFingerprint)); w.Code != http.StatusOK {
		a.t.Error(w.Code, w.Body.String())
	}
}
