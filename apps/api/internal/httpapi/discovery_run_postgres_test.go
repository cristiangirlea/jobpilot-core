package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
)

// runFixture is an account with fake boards whose postings the catalog already
// holds, so a run adds no job and scores for no other account, which tests of
// other packages on the same database may be using.
type runFixture struct {
	user, session string
	h             http.Handler
	jobs          map[string]string // job id by company
}

// during runs once, while the run waits for its first board.
func newRunFixture(t *testing.T, during func(f *runFixture), companies ...string) *runFixture {
	t.Helper()
	st := accountsStore(t)
	ctx := context.Background()
	const secret = "run-rules-secret"
	u, session := profileUser(t, st, "run-rules", secret)
	svc := discovery.NewService(st)
	f := &runFixture{user: u.ID, session: session, jobs: map[string]string{}}
	f.h = (&Server{Store: st, Discovery: svc, Secret: secret}).Handler()
	link := func(company string) string {
		return "https://example.test/" + strings.ReplaceAll(company, " ", "-")
	}
	var once sync.Once
	board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			if during != nil {
				during(f)
			}
		})
		company := strings.ReplaceAll(strings.Split(strings.Trim(r.URL.Path, "/"), "/")[0], "-", " ")
		fmt.Fprintf(w, `{"jobs":[{"id":1,"title":"Backend Engineer","absolute_url":%q,"content":"Build Go services."}]}`, link(company))
	}))
	t.Cleanup(board.Close)
	svc.Fetcher.GreenhouseBase = board.URL
	for _, company := range companies {
		if _, err := st.AddDiscoverySource(ctx, u.ID, models.DiscoverySource{Provider: "greenhouse", Name: company, Identifier: strings.ReplaceAll(company, " ", "-"), Active: true}); err != nil {
			t.Fatal(err)
		}
		input := models.JobInput{Title: "Backend Engineer", Company: company, Description: "Build Go services.", ApplyURL: link(company)}
		job, err := st.CreateDiscoveredJob(ctx, u.ID, "", "greenhouse", company, "1", discovery.Fingerprint(input), input)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.SaveJobMatch(ctx, u.ID, job.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, ""); err != nil {
			t.Fatal(err)
		}
		f.jobs[company] = job.ID
	}
	if _, err := st.SaveDiscoverySettings(ctx, u.ID, models.DiscoverySettings{IntervalMinutes: 1440, AutoPrepare: true, MaxJobsPerRun: 10}); err != nil {
		t.Fatal(err)
	}
	return f
}

// run starts a run and expects it to complete over the known postings.
func (f *runFixture) run(t *testing.T, prepared int) {
	t.Helper()
	w := call(t, f.h, "POST", "/api/discovery/run", f.session, "")
	var got models.DiscoveryRun
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || got.Status != "completed" ||
		got.JobsAdded != 0 || got.DuplicatesSkipped != len(f.jobs) || got.ApplicationsPrepared != prepared {
		t.Fatalf("run = %d %s, want %d known and %d prepared", w.Code, w.Body, len(f.jobs), prepared)
	}
}

func (f *runFixture) job(t *testing.T, company string) models.JobWithMatch {
	t.Helper()
	var got models.JobWithMatch
	w := call(t, f.h, "GET", "/api/jobs/"+f.jobs[company], f.session, "")
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
		t.Fatalf("job = %d %s", w.Code, w.Body)
	}
	return got
}

// A run takes minutes. What the user saves while it fetches counts for the jobs
// it has not scored yet, and it prepares nothing for a company excluded then.
func TestARunKeepsWhatTheUserSavedDuringItPostgres(t *testing.T) {
	company := "Run Rules " + time.Now().Format("20060102150405000000000")
	for i, tc := range []struct {
		name, path, body string
		rejected         bool
	}{
		{"exclusion", "/api/blacklist", `{"company_name":"%s"}`, true},
		{"employer", "/api/experiences", `{"company":"%s","title":"Engineer"}`, true},
		{"filter", "/api/filters", `{"name":"Not %s","active":true,"excluded_title_words":["backend"]}`, true},
		{"unrelated exclusion", "/api/blacklist", `{"company_name":"Not %s at all"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			company := fmt.Sprint(company, i, time.Now().UnixNano())
			f := newRunFixture(t, func(f *runFixture) {
				if w := call(t, f.h, "POST", tc.path, f.session, fmt.Sprintf(tc.body, company)); w.Code/100 != 2 {
					t.Errorf("save during the run = %d %s", w.Code, w.Body)
				}
			}, company)
			prepared := 1
			if tc.rejected {
				prepared = 0
			}
			f.run(t, prepared)
			if got := f.job(t, company); got.Match.Rejected != tc.rejected || (got.Job.ApplyURL == "") != tc.rejected {
				t.Fatalf("rejected = %v with apply link %q, want rejected = %v", got.Match.Rejected, got.Job.ApplyURL, tc.rejected)
			}
		})
	}
}

// An application a run prepares by itself says on its timeline who started the run.
func TestARunNamesWhoStartedItPostgres(t *testing.T) {
	for _, actor := range []string{"user", "agent"} {
		company := fmt.Sprint("Run Started by ", actor, " ", time.Now().UnixNano())
		f := newRunFixture(t, nil, company)
		browser := f.session
		if actor == "agent" {
			var made struct{ Token string }
			w := call(t, f.h, "POST", "/api/tokens", browser, `{"name":"starts runs","scopes":["read","write"]}`)
			if err := json.Unmarshal(w.Body.Bytes(), &made); err != nil || w.Code != 201 {
				t.Fatalf("token = %d, %v", w.Code, err)
			}
			f.session = made.Token
		}
		f.run(t, 1)
		var applications []models.Application
		w := call(t, f.h, "GET", "/api/applications", browser, "")
		if err := json.Unmarshal(w.Body.Bytes(), &applications); err != nil || len(applications) != 1 {
			t.Fatalf("applications = %d %s", w.Code, w.Body)
		}
		var timeline models.Timeline
		w = call(t, f.h, "GET", "/api/applications/"+applications[0].ID+"/timeline", browser, "")
		if err := json.Unmarshal(w.Body.Bytes(), &timeline); err != nil {
			t.Fatalf("timeline = %d %s", w.Code, w.Body)
		}
		did := []string{}
		for _, x := range timeline.Events {
			did = append(did, x.Kind+" by "+x.Actor)
		}
		if got, want := strings.Join(did, ", "), fmt.Sprintf("created by %[1]s, status_changed by %[1]s", actor); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}

// Scoring accepts a job the application history still blocks. Its preparation
// is refused, and the run goes on to the next job instead of failing.
func TestARunGoesOnWhenAPreparationIsRefusedPostgres(t *testing.T) {
	run := fmt.Sprint(time.Now().UnixNano())
	blocked, open := "Run Blocked "+run, "Run Open "+run
	f := newRunFixture(t, nil, blocked, open)
	st := accountsStore(t)
	ctx := context.Background()
	earlier, err := st.CreateDiscoveredJob(ctx, f.user, "", "", "", "", "earlier-"+run, models.JobInput{Title: "Platform Lead", Company: blocked, Description: "Lead.", ApplyURL: "https://example.test/earlier/" + run})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.SaveJobMatch(ctx, f.user, earlier.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, ""); err != nil {
		t.Fatal(err)
	}
	application, err := st.CreateApplication(ctx, f.user, earlier.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.UpdateApplication(ctx, f.user, application.ID, "applied", nil); err != nil {
		t.Fatal(err)
	}
	if w := call(t, f.h, "POST", "/api/filters", f.session, `{"name":"Once per company","active":true,"history_mode":"company"}`); w.Code/100 != 2 {
		t.Fatalf("filter = %d %s", w.Code, w.Body)
	}
	f.run(t, 1)
	if !f.job(t, blocked).Match.Rejected || f.job(t, open).Match.Rejected {
		t.Fatal("only the company applied to before must be blocked")
	}
	var applications int
	if err := st.DB.QueryRow(ctx, `SELECT count(*) FROM applications WHERE user_id=$1 AND job_id=$2`, f.user, f.jobs[blocked]).Scan(&applications); err != nil || applications != 0 {
		t.Fatalf("a refused preparation left %d applications, %v", applications, err)
	}
}

// A posting applied to through another listing is not prepared by a run either.
func TestARunPreparesNoSecondApplicationPostgres(t *testing.T) {
	run := fmt.Sprint(time.Now().UnixNano())
	applied, open := "Run Applied "+run, "Run Open "+run
	f := newRunFixture(t, nil, applied, open)
	st := accountsStore(t)
	ctx := context.Background()
	posting := func(id int) string { return fmt.Sprintf("https://boards.greenhouse.io/run%s/jobs/%d", run, id) }
	for i, company := range []string{applied, open} {
		if _, err := st.DB.Exec(ctx, `UPDATE jobs SET employer_url=$2 WHERE id=$1`, f.jobs[company], posting(i+1)); err != nil {
			t.Fatal(err)
		}
	}
	elsewhere, err := st.CreateDiscoveredJob(ctx, f.user, "", "", "", "", "elsewhere-"+run, models.JobInput{Title: "Backend Engineer", Company: applied, Description: "Build.", ApplyURL: posting(1)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.SaveJobMatch(ctx, f.user, elsewhere.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, ""); err != nil {
		t.Fatal(err)
	}
	application, err := st.CreateApplication(ctx, f.user, elsewhere.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.UpdateApplication(ctx, f.user, application.ID, "applied", nil); err != nil {
		t.Fatal(err)
	}
	f.run(t, 1)
	var other int
	if err := st.DB.QueryRow(ctx, `SELECT count(*) FROM applications WHERE user_id=$1 AND job_id=$2`, f.user, f.jobs[applied]).Scan(&other); err != nil || other != 0 {
		t.Fatalf("the posting applied to elsewhere has %d applications of its own, %v", other, err)
	}
	if earlier := f.job(t, applied).EarlierApplication; earlier == "" {
		t.Error("the job does not say why it was not prepared")
	}
}
