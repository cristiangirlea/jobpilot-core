package discovery

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// An aggregator that names no employer page is asked once and then left alone
// for a while; one that did not answer is asked again with the next check, and
// a page found later is still recorded.
func TestEmployerLookupsAreNotRepeatedPostgres(t *testing.T) {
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
	st := store.New(pool)
	run := fmt.Sprint(time.Now().UnixNano())
	company := "Employer Lookup Test " + run
	user, err := st.CreateUser(ctx, "employer-lookup-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM jobs WHERE company=$1`, company); err != nil {
			t.Error(err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, user.ID); err != nil {
			t.Error(err)
		}
	})

	const noAnswer = 0
	var status, asked atomic.Int32
	status.Store(http.StatusOK)
	var meanwhile atomic.Pointer[func()]
	aggregator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/apply") {
			return
		}
		asked.Add(1)
		if do := meanwhile.Swap(nil); do != nil {
			(*do)()
		}
		if status.Load() == noAnswer {
			<-r.Context().Done()
			return
		}
		if status.Load() == http.StatusFound {
			w.Header().Set("Location", "https://careers.example.test"+r.URL.Path)
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer aggregator.Close()
	svc := NewService(st)
	svc.Links = NewLinkChecker(true)
	newJob := func(name string, checked bool) models.Job {
		t.Helper()
		job, err := st.CreateDiscoveredJob(ctx, user.ID, "", "arbeitnow", "Arbeitnow", name, "employer-lookup-"+name+run, models.JobInput{
			Title: "Backend Engineer", Company: company, Description: "An invented posting.", ApplyURL: aggregator.URL + "/" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.SaveJobMatch(ctx, user.ID, job.ID, models.Evaluation{Breakdown: map[string]int{}}, ""); err != nil {
			t.Fatal(err)
		}
		if checked {
			if err := st.RecordLinkCheck(ctx, job.ID, false, "", ""); err != nil {
				t.Fatal(err)
			}
		}
		return job
	}
	check := func(id string, answers, want int) string {
		t.Helper()
		status.Store(int32(answers))
		asked.Store(0)
		link, err := st.JobLinks(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		svc.CheckJob(ctx, link, time.Second)
		if got := int(asked.Load()); got != want {
			t.Errorf("answering %d the aggregator was asked %d times, want %d", answers, got, want)
		}
		if link, err = st.JobLinks(ctx, id); err != nil {
			t.Fatal(err)
		}
		return link.EmployerURL
	}
	due := func(ids ...string) []string {
		t.Helper()
		links, err := st.LinksToCheck(ctx, linkCheckAgain, 1000000, redirecting())
		if err != nil {
			t.Fatal(err)
		}
		found := []string{}
		for _, link := range links {
			if slices.Contains(ids, link.ID) {
				found = append(found, link.ID)
			}
		}
		return found
	}

	fresh, seen := newJob("fresh", false), newJob("seen", true)
	other := newJob("other", false)
	if _, err := pool.Exec(ctx, `UPDATE jobs SET source_provider='greenhouse' WHERE id=$1`, other.ID); err != nil {
		t.Fatal(err)
	}
	if got := due(fresh.ID, seen.ID, other.ID); !slices.Equal(got, []string{fresh.ID, seen.ID, other.ID}) {
		t.Errorf("due %v, want the two never asked first, also the one checked today", got)
	}

	check(seen.ID, http.StatusServiceUnavailable, 1)
	if got := due(seen.ID); len(got) != 0 {
		t.Error("a failed lookup is due again before the next check")
	}
	check(seen.ID, http.StatusForbidden, 1)
	check(seen.ID, noAnswer, 1)
	check(seen.ID, http.StatusOK, 1)
	check(seen.ID, http.StatusFound, 0)
	var days float64
	if err := pool.QueryRow(ctx, `SELECT extract(epoch FROM employer_lookup_after-now())/86400 FROM jobs WHERE id=$1`, seen.ID).Scan(&days); err != nil || days < 29.9 || days > 30 {
		t.Errorf("asked again after %g days, %v", days, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE jobs SET employer_lookup_after=now() WHERE id=$1`, seen.ID); err != nil {
		t.Fatal(err)
	}
	if got := check(seen.ID, http.StatusFound, 1); got != "https://careers.example.test/seen/apply" {
		t.Errorf("a later answer recorded %q", got)
	}
	check(seen.ID, http.StatusFound, 0)

	// A repost has a link of its own, which nobody asked about yet.
	check(fresh.ID, http.StatusNotFound, 1)
	posted := time.Now()
	in := models.JobInput{ApplyURL: aggregator.URL + "/fresh", PostedAt: &posted}
	if err := st.AttachRepost(ctx, fresh.ID, "employer-lookup-same"+run, "fresh", in, nil); err != nil {
		t.Fatal(err)
	}
	check(fresh.ID, http.StatusFound, 0)
	repost := func(name string) {
		posted, in.ApplyURL = posted.Add(time.Hour), aggregator.URL+"/"+name
		if err := st.AttachRepost(ctx, fresh.ID, "employer-lookup-"+name+run, name, in, nil); err != nil {
			t.Error(err)
		}
	}
	isDue := func(what string) {
		t.Helper()
		if got := due(fresh.ID); len(got) != 1 {
			t.Errorf("%s is not due", what)
		}
	}
	repost("reposted")
	isDue("a repost under a new link")
	if got := check(fresh.ID, http.StatusFound, 1); got != "https://careers.example.test/reposted/apply" {
		t.Errorf("the repost's employer page is %q", got)
	}
	// The page found for one posting is not the next one's.
	repost("again")
	isDue("a repost of a posting with a known page")
	if got := check(fresh.ID, http.StatusFound, 1); got != "https://careers.example.test/again/apply" {
		t.Errorf("the second repost's employer page is %q", got)
	}
	// An answer about a link that was replaced meanwhile is not kept.
	for name, answer := range map[string]int{"during-no": http.StatusOK, "during-yes": http.StatusFound} {
		repost("before-" + name)
		replaced := make(chan struct{})
		replace := func() { repost(name); close(replaced) }
		meanwhile.Store(&replace)
		if got := check(fresh.ID, answer, 1); got != "" {
			t.Errorf("%s: the replaced posting's page %q is kept", name, got)
		}
		if meanwhile.Load() == nil {
			<-replaced
		}
		isDue(name)
	}
	gone, err := st.JobLinks(ctx, fresh.ID)
	if err != nil {
		t.Fatal(err)
	}
	gone.ApplyURL += "/replaced"
	if current, err := st.RecordLinkResult(ctx, gone, store.LinkAnswer{Closed: true, Reason: "gone"}, "", nil); err != nil || current {
		t.Errorf("a check of a replaced link was stored: %t, %v", current, err)
	}
	if job, err := st.CatalogJob(ctx, fresh.ID); err != nil || job.ClosedAt != nil {
		t.Errorf("a check of a replaced link closed the job: %v", err)
	}
}
