package discovery

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// availabilityEnv is one account and a fake site: /<status>/<anything> answers
// with that status, /slow never does, /redirect/<path> leads to that path,
// /wall to a sign-in page, /titled answers with a page titled ?title=, /page/<x>
// with one of pages, /headless/<x> with one titled as the job and written
// without a head, and /cut with a page that never ends.
type availabilityEnv struct {
	*testing.T
	ctx          context.Context
	st           *store.Store
	svc          *Service
	user, run    string
	site, second *httptest.Server
}

var pages = map[string]string{
	"login":     `<form><label>Password <input name="p" type="password"></label><button>Continue</button></form>`,
	"challenge": `<p>Please verify that you are human to go on.</p>`,
	"robot":     `<p>Are you a robot?</p>`,
	"wall":      `<p>` + strings.Repeat("Read how we handle what you tell us. ", 80) + `</p><form><input type="password"></form>`,
	"posting":   `<dialog><input type=password></dialog><h1>Backend  Engineer</h1><p>Are you a human who likes Go?</p>`,
	"unnamed":   `<!-- <input type="password"> --><template><input type="password"></template><p>We build payment services.</p><script>'<input type="password">'</script>`,
	"long":      `<input type="password"><script>` + strings.Repeat("x", 100<<10) + `</script><h1>Backend Engineer</h1>`,
	"unclosed":  `<input type="password"><p>Continue</p><script>const title="Backend Engineer"`,
	"fallback":  `<noscript><img alt="Backend Engineer"></noscript><iframe>Backend Engineer</iframe><noembed>Backend Engineer</noembed><noframes>Backend Engineer</noframes><form><input type="password"></form>`,
	"nowall":    `<noscript><input type="password"><p>Verify that you are human.</p></noscript><p>We build payment services.</p>`,
	"spaced":    `<script>x</script ><style>y</style	><!-- z --!><form><input value=">" type="password"></form>`,
	"plain":     `<div id="app"></div><script>"verify that you are human"</script>`,
}

func newAvailabilityEnv(t *testing.T) *availabilityEnv {
	t.Helper()
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	e := &availabilityEnv{T: t, ctx: ctx, st: store.New(pool), run: fmt.Sprint(time.Now().UnixNano())}
	user, err := e.st.CreateUser(ctx, "availability-"+e.run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	e.user = user.ID
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE company=$1`, e.company()); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, e.user); err != nil {
			t.Error(err)
		}
	})
	answer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if first == "slow" {
			<-r.Context().Done()
			return
		}
		if first == "wall" {
			http.Redirect(w, r, "/users/login?next=/wall/a", http.StatusFound)
			return
		}
		if first == "headless" {
			fmt.Fprintf(w, "<!doctype html><title>Backend Engineer</title ><meta charset=utf-8>%s", pages[rest])
			return
		}
		if first == "page" {
			fmt.Fprintf(w, "<html><head><title>Example Careers</title><style>.x{}</style></head><body>%s</body></html>", pages[rest])
			return
		}
		if first == "cut" {
			fmt.Fprint(w, "<html><body>The start of a page")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if first == "titled" {
			fmt.Fprintf(w, "<html><head><title>\n %s</title></head><body></body></html>", r.URL.Query().Get("title"))
			return
		}
		if first == "redirect" {
			http.Redirect(w, r, "/"+rest, http.StatusFound)
			return
		}
		if status, err := strconv.Atoi(first); err == nil {
			w.WriteHeader(status)
		}
	})
	e.site, e.second = httptest.NewServer(answer), httptest.NewServer(answer)
	t.Cleanup(e.site.Close)
	t.Cleanup(e.second.Close)
	e.svc = NewService(e.st)
	e.svc.Links = NewLinkChecker(true)
	return e
}

func (e *availabilityEnv) company() string { return "Availability Test " + e.run }

func (e *availabilityEnv) job(name, provider, link, employer string) string {
	e.Helper()
	job, err := e.st.CreateDiscoveredJob(e.ctx, e.user, "", provider, "Example feed", name, "availability-"+name+e.run, models.JobInput{
		Title: "Backend Engineer", Company: e.company(), Description: "An invented posting.", ApplyURL: link,
	})
	if err != nil {
		e.Fatal(err)
	}
	if _, err := e.st.SaveJobMatch(e.ctx, e.user, job.ID, models.Evaluation{Breakdown: map[string]int{}}, ""); err != nil {
		e.Fatal(err)
	}
	e.exec(`UPDATE jobs SET employer_url=$2, employer_lookup_after=now()+interval '1 day' WHERE id=$1`, job.ID, employer)
	return job.ID
}

func (e *availabilityEnv) exec(sql string, args ...any) {
	e.Helper()
	if _, err := e.st.DB.Exec(e.ctx, sql, args...); err != nil {
		e.Fatal(err)
	}
}

func (e *availabilityEnv) check(id string) models.JobWithMatch {
	e.Helper()
	link, err := e.st.JobLinks(e.ctx, id)
	if err != nil {
		e.Fatal(err)
	}
	e.svc.CheckJob(e.ctx, link, 300*time.Millisecond)
	return e.read(id)
}

func (e *availabilityEnv) read(id string) models.JobWithMatch {
	e.Helper()
	job, err := e.st.Job(e.ctx, e.user, id)
	if err == nil {
		job.EarlierClosures, err = e.st.EarlierClosures(e.ctx, id)
	}
	if err != nil {
		e.Fatal(err)
	}
	return job
}

// Only an answer about the posting itself opens or closes it. A check without
// one leaves the posting, and the time it was last seen, as they were.
func TestWhatACheckSaysOfAPostingPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	before := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for name, c := range map[string]struct{ path, reason, problem string }{
		"active":                            {path: "/200/a"},
		"not found":                         {path: "/404/a", reason: ReasonNotFound},
		"gone":                              {path: "/410/a", reason: ReasonGone},
		"timeout":                           {path: "/slow", problem: "the site did not answer in time"},
		"forbidden":                         {path: "/403/a", problem: "the site refuses automated checks"},
		"too many":                          {path: "/429/a", problem: "the site limits how often it may be asked"},
		"server error":                      {path: "/500/a", problem: "the site had an error (500)"},
		"unauthorized":                      {path: "/401/a", problem: "the site asks to sign in"},
		"sent to sign in":                   {path: "/wall/a", problem: "the site asks to sign in"},
		"sent to sign in, as its link says": {path: "/wall/a?back=/users/login", problem: "the site asks to sign in"},
		"a sign-in page":                    {path: "/titled?title=Sign+in+%7C+Example", problem: "the site asks to sign in"},
		"a bot check":                       {path: "/titled?title=Just+a+moment...", problem: "the site refuses automated checks"},
		"a titled page":                     {path: "/titled?title=Security+Verification+Engineer"},
		"a login form":                      {path: "/page/login", problem: "the site asks to sign in"},
		"a check in the text":               {path: "/page/challenge", problem: "the site refuses automated checks"},
		"a question in the text":            {path: "/page/robot", problem: "the site refuses automated checks"},
		"a login among much text":           {path: "/page/wall", problem: "the site asks to sign in"},
		"a posting beside a login":          {path: "/page/posting"},
		"a login that is not shown":         {path: "/page/unnamed"},
		"a login after loosely ended tags":  {path: "/page/spaced", problem: "the site asks to sign in"},
		"a login named only in the title":   {path: "/headless/login", problem: "the site asks to sign in"},
		"a posting on a page without head":  {path: "/headless/posting"},
		"a page built by scripts":           {path: "/page/plain"},
		"a posting after a long script":     {path: "/page/long"},
		"a login beside unseen fallbacks":   {path: "/page/fallback", problem: "the site asks to sign in"},
		"a check only without scripts":      {path: "/page/nowall"},
		"a login before a cut-off script":   {path: "/page/unclosed", problem: "the site asks to sign in"},
		"a page that never ends":            {path: "/cut", problem: "the site did not answer in time"},
		"sent elsewhere":                    {path: "/redirect/200/moved"},
	} {
		t.Run(name, func(t *testing.T) {
			id := e.job(name, "", e.site.URL+c.path, "")
			e.exec(`UPDATE jobs SET last_checked_at=$2, verified_at=$2 WHERE id=$1`, id, before)
			job := e.check(id).Job
			if (job.ClosedAt != nil) != (c.reason != "") || job.ClosedReason != c.reason || job.CheckProblem != c.problem || job.ClosedByListing {
				t.Errorf("closed %v %q, problem %q", job.ClosedAt, job.ClosedReason, job.CheckProblem)
			}
			if job.LastCheckedAt == nil || !job.LastCheckedAt.After(before) {
				t.Errorf("the attempt is not recorded: %v", job.LastCheckedAt)
			}
			if job.VerifiedAt == nil || job.VerifiedAt.Equal(before) != (c.problem != "") {
				t.Errorf("last verified %v", job.VerifiedAt)
			}
		})
	}
	unreachable := e.job("no server", "", "http://127.0.0.1:1/a", "")
	if job := e.check(unreachable).Job; job.ClosedAt != nil || job.VerifiedAt != nil || job.CheckProblem != "the site could not be reached" {
		t.Errorf("a site that is not there: %v, %v, %q", job.ClosedAt, job.VerifiedAt, job.CheckProblem)
	}
	// An answer clears what the check before it could not say.
	recovered := e.job("recovered", "", e.site.URL+"/200/a", "")
	e.exec(`UPDATE jobs SET check_problem='the site had an error (500)' WHERE id=$1`, recovered)
	if job := e.check(recovered).Job; job.CheckProblem != "" || job.VerifiedAt == nil {
		t.Errorf("after an answer: %q, %v", job.CheckProblem, job.VerifiedAt)
	}
}

// The employer's page decides over the aggregator that listed the posting, also
// when it gives no answer. The aggregator closes it only while that page is not
// known, and that is told apart.
func TestTheEmployerDecidesOverTheAggregatorPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	for name, c := range map[string]struct {
		listing, employer string
		closed, byListing bool
		problem           string
	}{
		"both open":                                    {"/200/a", "/200/a", false, false, ""},
		"only the listing is gone":                     {"/404/a", "/200/a", false, false, ""},
		"only the employer's is gone":                  {"/200/a", "/404/a", true, false, ""},
		"both gone":                                    {"/404/a", "/410/a", true, false, ""},
		"listing gone, employer unknown":               {"/404/a", "", true, true, ""},
		"listing gone, a hidden login at the employer": {"/404/a", "/page/unnamed", false, false, ""},
		"listing gone, employer refuses":               {"/404/a", "/403/a", false, false, "it is no longer on the site that listed it, and at the employer's address the site refuses automated checks"},
		"listing gone, a posting beside a login":       {"/404/a", "/page/posting", false, false, ""},
		"listing open, employer refuses":               {"/200/a", "/403/a", false, false, "the site refuses automated checks"},
		"listing unreachable, employer still open":     {"/500/a", "/200/a", false, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			employer := c.employer
			if employer != "" {
				employer = e.second.URL + employer
			}
			id := e.job(name, "arbeitnow", e.site.URL+c.listing, employer)
			got := e.check(id).Job
			if (got.ClosedAt != nil) != c.closed || got.ClosedByListing != c.byListing || got.CheckProblem != c.problem {
				t.Errorf("closed %v by the listing %t (%s), problem %q", got.ClosedAt, got.ClosedByListing, got.ClosedReason, got.CheckProblem)
			}
		})
	}
	// One closed before the checks were kept is told apart the same way.
	for employer, want := range map[string]bool{"": true, e.second.URL + "/200/a": false} {
		id := e.job("closed before"+employer, "remotive", e.site.URL+"/404/a", employer)
		e.exec(`UPDATE jobs SET closed_at=now(), closed_reason=$2 WHERE id=$1`, id, ReasonNotFound)
		if got := e.read(id).Job; got.ClosedByListing != want {
			t.Errorf("employer %q: closed by the listing %t", employer, got.ClosedByListing)
		}
	}
	id := e.job("reported", "arbeitnow", e.site.URL+"/403/a", "")
	e.exec(`UPDATE jobs SET closed_at=now(), closed_reason=$2 WHERE id=$1`, id, ReasonReported)
	if e.read(id).Job.ClosedByListing {
		t.Error("reports are not the listing's word")
	}
	// A board's own posting is the employer's, whatever its address.
	if got := e.check(e.job("board", "greenhouse", e.site.URL+"/404/a", "")).Job; got.ClosedAt == nil || got.ClosedByListing {
		t.Errorf("a board's posting: closed %v, by the listing %t", got.ClosedAt, got.ClosedByListing)
	}
}

// A posting opens again only when its board lists it again, and keeps when and
// why it had closed.
func TestAReopenedPostingKeepsItsClosingsPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	id := e.job("reopened", "greenhouse", e.site.URL+"/200/a", "")
	for range 2 {
		e.exec(`UPDATE jobs SET closed_at=clock_timestamp(), closed_reason=$2 WHERE id=$1`, id, ReasonUnlisted)
		if got := e.read(id); got.Job.ClosedAt == nil {
			t.Fatal("it should be closed")
		}
		// A page that answers is not the board listing it again.
		if got := e.check(id); got.Job.ClosedAt == nil {
			t.Error("a check opened a closed posting")
		}
		if err := e.st.MarkSeen(e.ctx, id, ReasonUnlisted); err != nil {
			t.Fatal(err)
		}
	}
	got := e.read(id)
	if got.Job.ClosedAt != nil || len(got.EarlierClosures) != 2 {
		t.Fatalf("closed %v, earlier %+v", got.Job.ClosedAt, got.EarlierClosures)
	}
	for _, x := range got.EarlierClosures {
		if x.Reason != ReasonUnlisted || x.ReopenedAt.Before(x.ClosedAt) {
			t.Errorf("earlier closing %+v", x)
		}
	}
	if !got.EarlierClosures[0].ClosedAt.After(got.EarlierClosures[1].ClosedAt) {
		t.Error("the latest closing should come first")
	}
	// Its link gone is not undone by a listing, and is no earlier closing yet.
	if err := e.st.RecordLinkCheck(e.ctx, id, true, ReasonGone, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.st.MarkSeen(e.ctx, id, ReasonUnlisted); err != nil {
		t.Fatal(err)
	}
	if got = e.read(id); got.Job.ClosedAt == nil || len(got.EarlierClosures) != 2 {
		t.Errorf("after its link was gone: closed %v, earlier %d", got.Job.ClosedAt, len(got.EarlierClosures))
	}
}

// A repost has a link nobody checked yet, so nothing said of the old one stays.
func TestARepostStartsUncheckedPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	id := e.job("old", "greenhouse", e.site.URL+"/403/a", "")
	if job := e.check(id).Job; job.CheckProblem == "" {
		t.Fatal("the first link should give no answer")
	}
	posted := time.Now()
	if err := e.st.AttachRepost(e.ctx, id, "availability-new"+e.run, "new", models.JobInput{ApplyURL: e.site.URL + "/200/new", PostedAt: &posted}, nil); err != nil {
		t.Fatal(err)
	}
	if job := e.read(id).Job; job.CheckProblem != "" || job.LastCheckedAt != nil || job.VerifiedAt != nil {
		t.Errorf("after the repost: %q, %v, %v", job.CheckProblem, job.LastCheckedAt, job.VerifiedAt)
	}
}

// A batch asks one site for a bounded number of pages, and takes what matters
// to somebody now first.
func TestABatchIsFairToSitesPostgres(t *testing.T) {
	e := newAvailabilityEnv(t)
	old := time.Now().AddDate(0, -2, 0)
	stale := []string{}
	for i := range store.LinksPerSite + 3 {
		id := e.job(fmt.Sprint("stale", i), "greenhouse", fmt.Sprint(e.site.URL, "/200/", i), "")
		e.exec(`UPDATE jobs SET posted_at=$2, last_checked_at=$3 WHERE id=$1`, id, old, old.Add(time.Duration(i)*time.Hour))
		stale = append(stale, id)
	}
	fresh := e.job("fresh", "greenhouse", e.site.URL+"/200/fresh", "")
	e.exec(`UPDATE jobs SET posted_at=now(), last_checked_at=now()-interval '2 days' WHERE id=$1`, fresh)
	elsewhere := e.job("elsewhere", "greenhouse", e.second.URL+"/200/a", "")
	e.exec(`UPDATE jobs SET posted_at=$2, last_checked_at=now()-interval '2 days' WHERE id=$1`, elsewhere, old)
	prepared := stale[len(stale)-1]
	e.exec(`INSERT INTO application_outbox(user_id,job_id,status) VALUES($1,$2,'ready')`, e.user, prepared)

	links, err := e.st.LinksToCheck(e.ctx, linkCheckAgain, 1000000, redirecting())
	if err != nil {
		t.Fatal(err)
	}
	place := map[string]int{}
	site := 0
	for i, link := range links {
		place[link.ID] = i + 1
		if strings.HasPrefix(link.ApplyURL, e.site.URL) {
			site++
		}
	}
	if site != store.LinksPerSite {
		t.Errorf("%d links of one site, want %d", site, store.LinksPerSite)
	}
	if place[fresh] == 0 || place[prepared] == 0 || place[elsewhere] == 0 {
		t.Fatalf("left out: fresh %d, prepared %d, another site %d", place[fresh], place[prepared], place[elsewhere])
	}
	if place[stale[0]] < place[fresh] || place[stale[0]] < place[prepared] {
		t.Error("an old posting nobody prepared comes before a fresh or a prepared one")
	}
	if place[stale[0]] > place[stale[1]] || place[stale[len(stale)-2]] != 0 {
		t.Error("of the rest, the least recently checked come first")
	}
}
