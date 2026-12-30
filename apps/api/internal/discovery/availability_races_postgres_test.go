package discovery

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/db/dbtest"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// A job without a link cannot be checked, and is not said to have been.
func TestAJobWithoutALinkIsNotCheckedPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	if job := e.check(e.job("no link", "", "", "")).Job; job.LastCheckedAt != nil || job.VerifiedAt != nil || job.ClosedAt != nil {
		t.Errorf("checked %v, verified %v, closed %v", job.LastCheckedAt, job.VerifiedAt, job.ClosedAt)
	}
}

// Checks of one posting can end in any order. One without an answer, or that
// finds it open, does not change that it closed, nor why.
func TestWhyAPostingClosedStandsPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	missing := store.LinkAnswer{Closed: true, Reason: ReasonNotFound}
	gone := store.LinkAnswer{Closed: true, Reason: ReasonGone}
	none := store.LinkAnswer{Problem: "the site had an error (500)"}
	for name, c := range map[string]struct {
		answers []store.LinkAnswer
		reason  string
	}{
		"missing, then none": {[]store.LinkAnswer{missing, none}, ReasonNotFound},
		"none, then missing": {[]store.LinkAnswer{none, missing}, ReasonNotFound},
		"missing, then open": {[]store.LinkAnswer{missing, {}}, ReasonNotFound},
		"gone, then missing": {[]store.LinkAnswer{gone, missing}, ReasonGone},
	} {
		t.Run(name, func(t *testing.T) {
			id := e.job(name, "arbeitnow", e.site.URL+"/200/a", "")
			link, err := e.st.JobLinks(e.ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			for _, answer := range c.answers {
				if current, err := e.st.RecordLinkResult(e.ctx, link, answer, "", nil); err != nil || !current {
					t.Fatal(current, err)
				}
			}
			var closures int
			if err := e.st.DB.QueryRow(e.ctx, `SELECT count(*) FROM job_closures WHERE job_id=$1 AND reopened_at IS NULL`, id).Scan(&closures); err != nil {
				t.Fatal(err)
			}
			if job := e.read(id).Job; job.ClosedAt == nil || job.ClosedReason != c.reason || !job.ClosedByListing || closures != 1 {
				t.Errorf("closed %v %q, by the listing %t, %d closings", job.ClosedAt, job.ClosedReason, job.ClosedByListing, closures)
			}
		})
	}
}

// A check that got the aggregator's 404 and no answer from the employer ends
// after one that found the posting open there.
func TestAnOlderCheckDoesNotCloseAnOpenPostingPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	id := e.job("older", "arbeitnow", e.site.URL+"/404/a", e.second.URL+"/500/a")
	link, err := e.st.JobLinks(e.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if current, err := e.st.RecordLinkResult(e.ctx, link, store.LinkAnswer{}, "", nil); err != nil || !current {
		t.Fatal(current, err)
	}
	verified := e.read(id).Job.VerifiedAt
	if got := e.svc.CheckJob(e.ctx, link, time.Second); got.Closed || got.Stale {
		t.Errorf("the older check: %+v", got)
	}
	if job := e.read(id).Job; job.ClosedAt != nil || verified == nil || !job.VerifiedAt.Equal(*verified) {
		t.Errorf("closed %v, verified %v", job.ClosedAt, job.VerifiedAt)
	}
}

// The aggregator's 404 ends after another check found the employer's page: the
// posting is open there.
func TestAnAggregatorsLateAnswerDoesNotCountPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	id := e.job("late", "arbeitnow", e.site.URL+"/404/a", "")
	before, err := e.st.JobLinks(e.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	page := e.second.URL + "/200/a"
	found := before
	found.EmployerURL = page
	const failed = "the employer's application form could not be read"
	for _, x := range []struct {
		link     store.LinkToCheck
		answer   store.LinkAnswer
		employer string
		current  bool
	}{
		{before, store.LinkAnswer{}, page, true},
		{found, store.LinkAnswer{Problem: failed}, "", true},
		// Another check found the same page, but asked only the aggregator.
		{before, store.LinkAnswer{}, page, false},
	} {
		if current, err := e.st.RecordLinkResult(e.ctx, x.link, x.answer, x.employer, nil); err != nil || current != x.current {
			t.Fatalf("%+v: %t, %v", x, current, err)
		}
	}
	verified := e.read(id).Job.VerifiedAt
	if got := e.svc.CheckJob(e.ctx, before, time.Second); got.Closed || !got.Stale {
		t.Errorf("the late answer was used: %+v", got)
	}
	if job := e.read(id).Job; job.ClosedAt != nil || job.EmployerURL != page || job.CheckProblem != failed || !job.VerifiedAt.Equal(*verified) {
		t.Errorf("closed %v, employer %q, %q, verified %v", job.ClosedAt, job.EmployerURL, job.CheckProblem, job.VerifiedAt)
	}
}

// While a check asks the aggregator where a posting applies, another finds it
// gone there: the posting closed on the aggregator's word alone, and the page
// found too late does not make it the employer's.
func TestAPageFoundTooLateIsNotWhoClosedAPostingPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	asked, answer := make(chan struct{}, 1), make(chan struct{})
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/apply") {
			select {
			case asked <- struct{}{}:
			default:
			}
			<-answer
			http.Redirect(w, r, "https://careers.example.test/7", http.StatusFound)
		}
	}))
	t.Cleanup(site.Close)
	// Also where the test ends early: closing the site waits for its answers.
	release := sync.OnceFunc(func() { close(answer) })
	t.Cleanup(release)
	id := e.job("too late", "arbeitnow", site.URL+"/a", "")
	e.exec(`UPDATE jobs SET employer_lookup_after=NULL WHERE id=$1`, id)
	link, err := e.st.JobLinks(e.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	slow := make(chan LinkResult, 1)
	go func() { slow <- e.svc.CheckJob(e.ctx, link, 10*time.Second) }()
	select {
	case <-asked:
	case got := <-slow:
		t.Fatalf("the check ended without asking where the posting applies: %+v", got)
	}
	if current, err := e.st.RecordLinkResult(e.ctx, link, store.LinkAnswer{Closed: true, Reason: ReasonNotFound}, "", nil); err != nil || !current {
		t.Fatal(current, err)
	}
	release()
	if got := <-slow; !got.Stale {
		t.Errorf("the slow check counted: %+v", got)
	}
	if job := e.read(id).Job; job.ClosedAt == nil || !job.ClosedByListing || job.EmployerURL != "" {
		t.Errorf("closed %v, by the listing %t, employer %q", job.ClosedAt, job.ClosedByListing, job.EmployerURL)
	}
}

// A run that reads the whole board closes what it no longer lists, and opens
// it again when it is back.
func TestABoardsRunsKeepAPostingsClosingsPostgres(t *testing.T) {
	ctx := context.Background()
	pool, err := database.Open(ctx, dbtest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	st := store.New(pool)
	ana, err := st.CreateUser(ctx, "board-runs@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddDiscoverySource(ctx, ana.ID, models.DiscoverySource{Provider: "greenhouse", Name: "Example Works", Identifier: "board-runs", Active: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveDiscoverySettings(ctx, ana.ID, models.DiscoverySettings{IntervalMinutes: 1440, MaxJobsPerRun: 10}); err != nil {
		t.Fatal(err)
	}
	var listed atomic.Value
	board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		jobs := []string{}
		for id := range strings.SplitSeq(listed.Load().(string), ",") {
			jobs = append(jobs, fmt.Sprintf(`{"id":%s,"title":"Engineer %s","absolute_url":"https://example.test/%s","content":"An invented posting."}`, id, id, id))
		}
		fmt.Fprintf(w, `{"jobs":[%s]}`, strings.Join(jobs, ","))
	}))
	t.Cleanup(board.Close)
	svc := NewService(st)
	svc.Fetcher.GreenhouseBase = board.URL
	for i, want := range []struct {
		listed  string
		closed  bool
		earlier int
	}{{"1,2", false, 0}, {"2", true, 0}, {"1,2", false, 1}, {"2", true, 1}} {
		listed.Store(want.listed)
		if _, err := svc.RunUser(ctx, ana.ID); err != nil {
			t.Fatal(err)
		}
		var id string
		var closed bool
		if err := pool.QueryRow(ctx, `SELECT id, closed_at IS NOT NULL FROM jobs WHERE title='Engineer 1'`).Scan(&id, &closed); err != nil {
			t.Fatal(err)
		}
		earlier, err := st.EarlierClosures(ctx, id)
		if err != nil || closed != want.closed || len(earlier) != want.earlier {
			t.Fatalf("run %d: closed %t, earlier %+v, %v", i+1, closed, earlier, err)
		}
		reason := ""
		if want.closed {
			reason = ReasonUnlisted
		}
		if job, err := st.Job(ctx, ana.ID, id); err != nil || (job.Job.ClosedAt != nil) != want.closed || job.Job.ClosedReason != reason || job.Job.ClosedByListing {
			t.Errorf("run %d: the user reads closed %v %q, by the listing %t, %v", i+1, job.Job.ClosedAt, job.Job.ClosedReason, job.Job.ClosedByListing, err)
		}
		if len(earlier) > 0 && earlier[0].Reason != ReasonUnlisted {
			t.Errorf("run %d: %+v", i+1, earlier)
		}
	}
}

// Postings one site answers for share its places in a batch, whatever they
// have in common with it: their link, the employer's page, or neither by name.
func TestABatchIsFairToEverySitePostgres(t *testing.T) {
	ctx := context.Background()
	pool, err := database.Open(ctx, dbtest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	st := store.New(pool)
	user, err := st.CreateUser(ctx, "batch@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	for i := range store.LinksPerSite + 3 {
		host := []string{"jobs.example.test", "JOBS.example.test", "jobs.example.test.", "jobs.example.test:443"}[i%4]
		for name, links := range map[string][2]string{
			"listed":   {fmt.Sprint("https://aggregator.example.test/", i), fmt.Sprintf("https://employer%d.example.test/a", i)},
			"embedded": {fmt.Sprintf("https://careers%d.example.test/a?gh_jid=40%05d", i, i), ""},
			"spelled":  {fmt.Sprintf("https://feed%d.example.test/a", i), fmt.Sprintf("https://%s/%d", host, i)},
		} {
			job, err := st.CreateDiscoveredJob(ctx, user.ID, "", "", "Example feed", name, fmt.Sprint(name, i), models.JobInput{
				Title: "Backend Engineer", Company: "Example Works", Description: "An invented posting.", ApplyURL: links[0]})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = st.SaveJobMatch(ctx, user.ID, job.ID, models.Evaluation{Breakdown: map[string]int{}}, ""); err != nil {
				t.Fatal(err)
			}
			if _, err = st.DB.Exec(ctx, `UPDATE jobs SET employer_url=$2 WHERE id=$1`, job.ID, links[1]); err != nil {
				t.Fatal(err)
			}
		}
	}
	links, err := st.LinksToCheck(ctx, linkCheckAgain, 1000, redirecting())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, link := range links {
		switch {
		case strings.Contains(link.ApplyURL, "aggregator"):
			got["listed"]++
		case strings.Contains(link.ApplyURL, "gh_jid"):
			got["embedded"]++
		default:
			got["spelled"]++
		}
	}
	for _, name := range []string{"listed", "embedded", "spelled"} {
		if got[name] != store.LinksPerSite {
			t.Errorf("%s: %d places, want %d", name, got[name], store.LinksPerSite)
		}
	}
}
