package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

// A job already applied to is not prepared again, its page says why, and the
// employer's form is not read for it.
func TestAJobAppliedToIsNotPreparedAgainPostgres(t *testing.T) {
	var board hits
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		board.add(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"title":"Backend Engineer","company_name":"Example","questions":[
			{"label":"First Name","required":true,"fields":[{"name":"first_name","type":"input_text"}]}]}`)
	}))
	t.Cleanup(site.Close)
	e := newComposeEnv(t, "earlier", func(s *Server) { s.ATS = ats.NewReader().WithGreenhouseBase(site.URL) })
	ana := e.applicant("earlier")
	posting := "https://boards.greenhouse.io/earlier" + strings.Fields(e.run)[1] + "/jobs/1"
	job, twin := ana.job("direct", "", posting), ana.job("twin", "", posting+"?source=example")

	says := func(what, jobID, want string) {
		t.Helper()
		w := call(t, e.h, http.MethodGet, "/api/jobs/"+jobID, ana.session, "")
		var got models.JobWithMatch
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: the job answered %d: %v", what, w.Code, err)
		}
		if (want == "") != (got.EarlierApplication == "") || !strings.Contains(got.EarlierApplication, want) {
			t.Errorf("%s: earlier_application is %q, want %q", what, got.EarlierApplication, want)
		}
	}
	mark := func(status string) {
		t.Helper()
		application, err := e.st.CreateApplication(e.ctx, ana.user.ID, job)
		if err != nil {
			t.Fatal(err)
		}
		if w := call(t, e.h, http.MethodPatch, "/api/applications/"+application.ID, ana.session, `{"status":"`+status+`"}`); w.Code != http.StatusOK {
			t.Fatalf("marking it %s answered %d: %s", status, w.Code, w.Body)
		}
	}

	says("before", job, "")
	code, entry := ana.compose(job)
	if code != http.StatusCreated {
		t.Fatalf("composing answered %d: %+v", code, entry)
	}
	reads := board.total()
	mark("applied")
	for id, want := range map[string]string{job: "You already applied to this job", twin: "You already applied to this same posting"} {
		says("after applying", id, want)
		if code, entry := ana.compose(id); code != http.StatusConflict || !strings.Contains(entry.Error, want) {
			t.Errorf("composing answered %d %q, want 409 saying %q", code, entry.Error, want)
		}
	}
	if board.total() != reads {
		t.Errorf("the employer's form was read %d more times", board.total()-reads)
	}
	w := call(t, e.h, http.MethodPost, "/api/outbox/"+entry.ID+"/approve", ana.session, `{"version":1}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "You already applied to this job") {
		t.Errorf("approving answered %d: %s", w.Code, w.Body)
	}

	mark("draft")
	says("marked by mistake and moved back", job, "")
	says("the other listing then", twin, "")
	if code, _ := ana.compose(job); code != http.StatusCreated {
		t.Errorf("composing after moving it back answered %d", code)
	}
}

// The posting may be named only by the employer's page or form, read while
// preparing: the refusal then leaves nothing behind.
func TestAPostingKnownOnlyWhilePreparingLeavesNothingPostgres(t *testing.T) {
	var name string
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/apply"):
			http.Redirect(w, r, "https://boards.greenhouse.io/"+name+"/jobs/1001", http.StatusFound)
		case r.URL.Path == "/embed/job_app":
			http.Redirect(w, r, "https://boards.greenhouse.io/embed/job_app?for="+name+"&token=1001", http.StatusMovedPermanently)
		case strings.Contains(r.URL.Path, "/v1/boards/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"title":"Backend Engineer","company_name":"Example","questions":[
				{"label":"First Name","required":true,"fields":[{"name":"first_name","type":"input_text"}]}]}`)
		}
	}))
	t.Cleanup(site.Close)
	e := newComposeEnv(t, "late", func(s *Server) {
		s.Discovery = &discovery.Service{Store: s.Store, Links: discovery.NewLinkChecker(true)}
		s.ATS = ats.NewReader().WithGreenhouseBase(site.URL).WithGreenhouseLegacyBase(site.URL)
	})
	name = "late" + strings.Fields(e.run)[1]
	ana := e.applicant("late")
	direct := ana.job("direct", "", "https://boards.greenhouse.io/"+name+"/jobs/1001")
	application, err := e.st.CreateApplication(e.ctx, ana.user.ID, direct)
	if err != nil {
		t.Fatal(err)
	}
	if w := call(t, e.h, http.MethodPatch, "/api/applications/"+application.ID, ana.session, `{"status":"applied"}`); w.Code != http.StatusOK {
		t.Fatalf("marking it applied answered %d: %s", w.Code, w.Body)
	}
	for what, id := range map[string]string{
		"an aggregator's listing":     ana.job("aggregated", "arbeitnow", site.URL+"/posting"),
		"the employer's careers site": ana.job("careers", "", "https://careers.example.test/?gh_jid=1001"),
	} {
		if code, entry := ana.compose(id); code != http.StatusConflict || !strings.Contains(entry.Error, "You already applied to this same posting") {
			t.Errorf("%s: composing answered %d %q", what, code, entry.Error)
		}
		ana.noEntry(what, id)
	}
	var applications, documents int
	if err := e.st.DB.QueryRow(e.ctx, `SELECT (SELECT count(*) FROM applications WHERE user_id=$1), (SELECT count(*) FROM cv_documents WHERE user_id=$1)`, ana.user.ID).Scan(&applications, &documents); err != nil {
		t.Fatal(err)
	}
	if applications != 1 || documents != 0 {
		t.Errorf("the refusals left %d applications and %d documents, want the one made and none", applications, documents)
	}
}

// writingAI answers nothing usable and runs during the first call.
type writingAI struct {
	during func()
	once   sync.Once
}

func (*writingAI) Name() string  { return "fake" }
func (*writingAI) Model() string { return "test" }
func (a *writingAI) Complete(context.Context, llm.Request) (string, error) {
	a.once.Do(a.during)
	return "", errors.New("no draft")
}

// An application recorded while the letter is being written stops the
// preparation before it makes an application of its own.
func TestAnApplicationRecordedWhilePreparingMakesNoOtherPostgres(t *testing.T) {
	ai := &writingAI{}
	e := newComposeEnv(t, "during", func(s *Server) { s.LLM = llm.New(ai, nil, 0, 0) })
	ana := e.applicant("during")
	e.s.AdminEmails = []string{ana.user.Email}
	address := "https://boards.greenhouse.io/during" + strings.Fields(e.run)[1] + "/jobs/1001"
	direct := ana.job("direct", "", address)
	listed := ana.job("listed", "", "https://aggregator.example.test/j/1")
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE jobs SET employer_url=$2 WHERE id=$1`, listed, address); err != nil {
		t.Fatal(err)
	}
	called := false
	ai.during = func() {
		called = true
		a, err := e.st.CreateApplication(e.ctx, ana.user.ID, direct)
		if err == nil {
			_, err = e.st.UpdateApplication(e.ctx, ana.user.ID, a.ID, "applied", nil)
		}
		if err != nil {
			t.Error(err)
		}
	}
	e.s.ATS = ats.NewReader().WithGreenhouseBase("http://127.0.0.1:1")
	if code, entry := ana.compose(listed); code != http.StatusConflict || !strings.Contains(entry.Error, "You already applied to this same posting") {
		t.Errorf("composing answered %d %q", code, entry.Error)
	}
	if !called {
		t.Fatal("the letter was not written by the fake")
	}
	ana.noEntry("the other listing", listed)
	applications, err := e.st.Applications(e.ctx, ana.user.ID)
	if err != nil || len(applications) != 1 || applications[0].JobID != direct {
		t.Errorf("applications: %+v, %v", applications, err)
	}
}

func TestAJobNamesItsOtherListingsPostgres(t *testing.T) {
	e := newComposeEnv(t, "listings", nil)
	ana := e.applicant("listings")
	address := "https://boards.greenhouse.io/listings" + strings.Fields(e.run)[1] + "/jobs/1001"
	direct, listed := ana.job("direct", "", address), ana.job("listed", "arbeitnow", "https://aggregator.example.test/j/2")
	read := func(id string) models.JobWithMatch {
		t.Helper()
		var got models.JobWithMatch
		if w := call(t, e.h, http.MethodGet, "/api/jobs/"+id, ana.session, ""); w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("reading the job answered %d: %s", w.Code, w.Body)
		}
		return got
	}
	if got := read(direct).OtherListings; len(got) != 0 {
		t.Errorf("other listings before the employer's page is known: %+v", got)
	}
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE jobs SET employer_url=$2 WHERE id=$1`, listed, address); err != nil {
		t.Fatal(err)
	}
	if got := read(direct).OtherListings; len(got) != 1 || got[0].ID != listed || got[0].SourceName != "arbeitnow" || got[0].Title != "Backend Engineer" {
		t.Errorf("other listings: %+v", got)
	}
}
