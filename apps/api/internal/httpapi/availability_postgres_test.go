package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// Wherever a job is read its last check is there, for the user who has it, and
// a closed job keeps its address unless the match is rejected.
func TestTheLastCheckIsReadPostgres(t *testing.T) {
	e := newComposeEnv(t, "last check", nil)
	ana, bob := e.applicant("check-ana"), e.applicant("check-bob")
	jobID := ana.posting("Backend Engineer")
	code, entry := ana.compose(jobID)
	if code != http.StatusCreated {
		t.Fatal(code, entry)
	}
	const employerPage = "https://careers.example.test/7"
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE jobs SET employer_url=$2, source_provider='arbeitnow' WHERE id=$1`, jobID, employerPage); err != nil {
		t.Fatal(err)
	}
	link, err := e.st.JobLinks(e.ctx, jobID)
	if err != nil {
		t.Fatal(err)
	}
	read := func(path, token string, want ...string) {
		t.Helper()
		w := call(t, e.h, http.MethodGet, path, token, "")
		for _, part := range want {
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), part) {
				t.Errorf("%s lacks %s: %d %s", path, part, w.Code, w.Body)
			}
		}
	}
	paths := []string{"/api/jobs/" + jobID, "/api/applications/" + entry.ApplicationID, "/api/outbox/" + entry.ID, "/api/outbox", "/api/applications"}
	for _, answer := range []store.LinkAnswer{{}, {Problem: "the site had an error (500)"}, {Closed: true, Reason: discovery.ReasonNotFound}} {
		if _, err := e.st.RecordLinkResult(e.ctx, link, answer, "", nil); err != nil {
			t.Fatal(err)
		}
		want := []string{`"last_checked_at":"`, `"verified_at":"`, link.ApplyURL, employerPage}
		if answer.Problem != "" {
			want = append(want, `"check_problem":"`+answer.Problem+`"`)
		}
		if answer.Closed {
			want = append(want, `"closed_reason":"`+answer.Reason+`"`)
		}
		for _, path := range paths {
			read(path, ana.session, want...)
		}
	}
	// Had the employer's page not been known, only the listing would say so.
	setEmployer := func(page string) {
		t.Helper()
		if _, err := e.st.DB.Exec(e.ctx, `UPDATE jobs SET employer_url=$2 WHERE id=$1`, jobID, page); err != nil {
			t.Fatal(err)
		}
	}
	setEmployer("")
	for _, path := range paths {
		read(path, ana.session, `"closed_by_listing":true`)
	}
	setEmployer(employerPage)
	if w := call(t, e.h, http.MethodGet, "/api/jobs/"+jobID, bob.session, ""); w.Code != http.StatusNotFound {
		t.Errorf("Bob, who does not have the job: %d %s", w.Code, w.Body)
	}
	// Opened again and closed, the earlier closing is told too.
	for _, sql := range []string{`UPDATE jobs SET closed_at=NULL, closed_reason='' WHERE id=$1`, `UPDATE job_matches SET rejected=true WHERE job_id=$1`} {
		if _, err := e.st.DB.Exec(e.ctx, sql, jobID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.st.RecordLinkResult(e.ctx, link, store.LinkAnswer{Closed: true, Reason: discovery.ReasonGone}, "", nil); err != nil {
		t.Fatal(err)
	}
	read("/api/jobs/"+jobID, ana.session, `"earlier_closures":[{`, discovery.ReasonNotFound, discovery.ReasonGone, `"last_checked_at":"`)
	for _, path := range paths {
		w := call(t, e.h, http.MethodGet, path, ana.session, "")
		if body := w.Body.String(); w.Code != http.StatusOK || strings.Contains(body, `"apply_url":"`+link.ApplyURL) || strings.Contains(body, employerPage) {
			t.Errorf("%s gives an address of a rejected job: %d %s", path, w.Code, body)
		}
	}
}

// The employer's page shows the posting beside a login. Preparing an
// application does not take it for a login wall, whatever the aggregator says.
func TestPreparingFromAPostingBesideALoginPostgres(t *testing.T) {
	e := newComposeEnv(t, "beside a login", func(s *Server) {
		s.Discovery = &discovery.Service{Store: s.Store, Links: discovery.NewLinkChecker(true)}
	})
	ana := e.applicant("beside-a-login")
	var named atomic.Bool
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/careers/7" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if named.Load() {
			_, _ = io.WriteString(w, `<h1>Backend Engineer</h1>`)
		}
		_, _ = io.WriteString(w, `<form><input type="password"></form>`)
	}))
	t.Cleanup(site.Close)
	jobID := ana.job("beside", "arbeitnow", site.URL+"/listing/7")
	if _, err := e.st.DB.Exec(e.ctx, `UPDATE jobs SET title='Backend Engineer', employer_url=$2 WHERE id=$1`, jobID, site.URL+"/careers/7"); err != nil {
		t.Fatal(err)
	}
	for problem, shown := range map[string]bool{"": true, "it is no longer on the site that listed it, and at the employer's address the site asks to sign in": false} {
		named.Store(shown)
		if code, entry := ana.compose(jobID); code != http.StatusCreated {
			t.Fatal(code, entry)
		}
		if job, err := e.st.CatalogJob(e.ctx, jobID); err != nil || job.ClosedAt != nil || job.CheckProblem != problem {
			t.Errorf("named %t: closed %v, problem %q, %v", shown, job.ClosedAt, job.CheckProblem, err)
		}
	}
}

// A posting found closed, and one known to be, are refused with one code.
func TestAClosedPostingIsRefusedWithItsCodePostgres(t *testing.T) {
	e := newComposeEnv(t, "closed code", func(s *Server) {
		s.Discovery = &discovery.Service{Store: s.Store, Links: discovery.NewLinkChecker(true)}
	})
	ana := e.applicant("closed-ana")
	var asked atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(site.Close)
	jobID := ana.job("closed", "arbeitnow", site.URL+"/listing/9")
	for _, what := range []string{"found closed", "closed before"} {
		var refused struct{ Error, Code string }
		w := call(t, e.h, http.MethodPost, "/api/jobs/"+jobID+"/compose", ana.session, "")
		if err := json.Unmarshal(w.Body.Bytes(), &refused); err != nil || w.Code != http.StatusConflict || refused.Code != "job_closed" || !strings.Contains(refused.Error, "has closed") {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
		if n := asked.Load(); n != 1 {
			t.Errorf("%s: the link was asked for %d times", what, n)
		}
	}
}

// Reporting a job without a link checks nothing, and does not say it did.
func TestReportingAJobWithoutALinkChecksNothingPostgres(t *testing.T) {
	e := newComposeEnv(t, "no link", func(s *Server) {
		s.Discovery = &discovery.Service{Store: s.Store, Links: discovery.NewLinkChecker(true)}
	})
	ana := e.applicant("no-link")
	jobID := ana.job("nolink", "", "")
	if w := call(t, e.h, http.MethodPost, "/api/jobs/"+jobID+"/report", ana.session, ""); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if w := call(t, e.h, http.MethodGet, "/api/jobs/"+jobID, ana.session, ""); !strings.Contains(w.Body.String(), `"reported":true`) {
		t.Errorf("the report is not kept: %s", w.Body)
	}
	if job, err := e.st.CatalogJob(e.ctx, jobID); err != nil || job.LastCheckedAt != nil || job.VerifiedAt != nil || job.ClosedAt != nil {
		t.Errorf("checked %v, verified %v, closed %v, %v", job.LastCheckedAt, job.VerifiedAt, job.ClosedAt, err)
	}
}

// While one request waits for an answer, another prepares the application from
// what it found. The first replaces nothing, whichever check it waits for.
func TestALateAnswerReplacesNoApplicationPostgres(t *testing.T) {
	board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"title":"Backend Engineer","company_name":"Example","questions":[{"label":"First Name","required":true,"fields":[{"name":"first_name","type":"input_text"}]}]}`)
	}))
	t.Cleanup(board.Close)
	e := newComposeEnv(t, "late", func(s *Server) {
		s.Discovery = &discovery.Service{Store: s.Store, Links: discovery.NewLinkChecker(true)}
		s.ATS = ats.NewReader().WithGreenhouseBase(board.URL)
	})
	ana := e.applicant("late")
	type prepared struct {
		code  int
		entry models.OutboxEntry
	}
	for name, c := range map[string]struct {
		provider string
		status   int
	}{
		"the aggregator lost it":                 {"arbeitnow", http.StatusNotFound},
		"the aggregator has it":                  {"arbeitnow", http.StatusOK},
		"a link whose employer is not asked for": {"", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			waiting, answer := make(chan struct{}), make(chan struct{})
			employer := "https://boards.greenhouse.io/example" + strings.ReplaceAll(ana.run, " ", "") + "/jobs/4000001"
			aggregator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/apply") {
					http.Redirect(w, r, employer, http.StatusFound)
					return
				}
				if asked.Add(1) == 1 {
					close(waiting)
					<-answer
					w.WriteHeader(c.status)
				}
			}))
			defer aggregator.Close()
			jobID := ana.job(name, c.provider, aggregator.URL+"/late")
			compose := func() (out prepared, err error) {
				r := httptest.NewRequest(http.MethodPost, "/api/jobs/"+jobID+"/compose", nil)
				r.Header.Set("Authorization", "Bearer "+ana.session)
				w := httptest.NewRecorder()
				e.h.ServeHTTP(w, r)
				out.code = w.Code
				return out, json.Unmarshal(w.Body.Bytes(), &out.entry)
			}
			late, lateErr := make(chan prepared, 1), make(chan error, 1)
			go func() {
				got, err := compose()
				late <- got
				lateErr <- err
			}()
			select {
			case <-waiting:
			case got := <-late:
				t.Fatalf("the first request ended without asking the aggregator: %+v, %v", got, <-lateErr)
			}
			if c.provider == "" {
				// Nothing asks this link for the employer's page; it was found elsewhere meanwhile.
				if _, err := e.st.DB.Exec(e.ctx, `UPDATE jobs SET employer_url=$2 WHERE id=$1`, jobID, employer); err != nil {
					t.Error(err)
				}
			}
			first, err := compose()
			close(answer)
			got := <-late
			if err := errors.Join(err, <-lateErr); err != nil {
				t.Fatal(err)
			}
			if first.entry.Channel != models.ChannelATSForm {
				t.Fatalf("the first application: %+v", first)
			}
			if got.code != http.StatusConflict || !strings.Contains(got.entry.Error, "Prepare the application again") {
				t.Errorf("the late request got %+v", got)
			}
			now := ana.read(first.entry.ID)
			if now.Channel != first.entry.Channel || now.Version != first.entry.Version || len(now.Answers) != 1 || e.link(jobID).closedAt != nil {
				t.Errorf("the application is now %+v", now)
			}
		})
	}
}
