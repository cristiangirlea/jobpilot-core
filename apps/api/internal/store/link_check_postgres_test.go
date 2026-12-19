package store

import (
	"context"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

// A link check records where the posting applies and whether it has closed. A
// non-empty employer page replaces the stored one and an empty one keeps it;
// the job closes only when the check says so, keeps the first reason, and an
// open answer afterwards does not reopen it, also when checks of one job
// arrive together. This runs on a migrated database
// named by JOBPILOT_TEST_DATABASE_URL, and is skipped without one.
func TestRecordLinkCheckPostgres(t *testing.T) {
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
	st := New(pool)

	run := time.Now().Format("20060102150405.000000")
	company := "Link Check Test " + run
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM companies WHERE name=$1`, company); err != nil {
			t.Errorf("could not remove the test's company: %v", err)
		}
	})
	owner, err := st.CreateUser(ctx, "link-check-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, owner.ID); err != nil {
			t.Errorf("could not remove the test's account: %v", err)
		}
	})
	newJob := func(name string) string {
		t.Helper()
		job, err := st.CreateDiscoveredJob(ctx, owner.ID, "", "arbeitnow", "Arbeitnow", "", "link-check-"+name+"-"+run, models.JobInput{
			Title: "Backend Engineer", Company: company, Description: "Build services.", ApplyURL: "https://jobs.example.test/" + name + "-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		return job.ID
	}

	type state struct {
		employer, reason string
		closedAt         *time.Time
		checkedAt        *time.Time
	}
	read := func(id string) state {
		t.Helper()
		var s state
		if err := pool.QueryRow(ctx, `SELECT employer_url,closed_reason,closed_at,last_checked_at FROM jobs WHERE id=$1`, id).
			Scan(&s.employer, &s.reason, &s.closedAt, &s.checkedAt); err != nil {
			t.Fatal(err)
		}
		return s
	}
	record := func(id string, closed bool, reason, employer string) state {
		t.Helper()
		if err := st.RecordLinkCheck(ctx, id, closed, reason, employer); err != nil {
			t.Fatal(err)
		}
		return read(id)
	}
	const pageA, pageB, pageC = "https://careers.example.test/a", "https://careers.example.test/b", "https://careers.example.test/c"
	const notFound, gone = "its link now returns 404 Not Found", "its link now returns 410 Gone"

	job, bystander := newJob("main"), newJob("bystander")
	if s := read(job); s.employer != "" || s.closedAt != nil || s.checkedAt != nil {
		t.Fatalf("a new job has no employer page and was never checked: %+v", s)
	}

	// An open answer that found the employer's page records it.
	if s := record(job, false, "", pageA); s.employer != pageA || s.closedAt != nil || s.checkedAt == nil {
		t.Fatalf("the first check should record the page and the time, and leave the job open: %+v", s)
	}
	// An answer that found no page keeps the one known; the same twice.
	for range 2 {
		if s := record(job, false, "", ""); s.employer != pageA || s.closedAt != nil {
			t.Fatalf("an empty employer page must keep the stored one: %+v", s)
		}
	}
	// Another page replaces it.
	if s := record(job, false, "", pageB); s.employer != pageB {
		t.Fatalf("a new employer page must replace the stored one: %+v", s)
	}
	// A reason without a definite answer neither closes the job nor is kept.
	if s := record(job, false, notFound, ""); s.closedAt != nil || s.reason != "" {
		t.Fatalf("only a definite answer closes a job: %+v", s)
	}

	// A definite answer closes it with the reason, and keeps the page.
	closed := record(job, true, notFound, "")
	if closed.closedAt == nil || closed.reason != notFound || closed.employer != pageB {
		t.Fatalf("a definite answer closes the job and keeps its employer page: %+v", closed)
	}
	// Closed again for another reason: the first closure stands. A page
	// found by that check is still recorded.
	if s := record(job, true, gone, pageC); s.closedAt == nil || !s.closedAt.Equal(*closed.closedAt) || s.reason != notFound || s.employer != pageC {
		t.Fatalf("a second closure must keep the first time and reason: %+v, first %+v", s, closed)
	}
	// An open answer afterwards does not reopen it.
	if s := record(job, false, "", ""); s.closedAt == nil || s.reason != notFound || s.employer != pageC {
		t.Fatalf("an open answer must not reopen a closed job: %+v", s)
	}

	// None of it reached another job.
	if s := read(bystander); s.employer != "" || s.closedAt != nil || s.checkedAt != nil {
		t.Fatalf("another job must not change: %+v", s)
	}

	// Checks of one job at the same moment, half of them closing it and half
	// finding it open with no page: it ends closed, for a reason one of them
	// gave, and keeps the page it had.
	racer := newJob("racer")
	record(racer, false, "", pageA)
	reasons := []string{notFound, gone}
	start, failed := make(chan struct{}), make(chan error, 8)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if i%2 == 0 {
				failed <- st.RecordLinkCheck(ctx, racer, true, reasons[i/2%2], "")
				return
			}
			failed <- st.RecordLinkCheck(ctx, racer, false, "", "")
		}()
	}
	close(start)
	wg.Wait()
	close(failed)
	for err := range failed {
		if err != nil {
			t.Fatal(err)
		}
	}
	raced := read(racer)
	if raced.closedAt == nil || !slices.Contains(reasons, raced.reason) || raced.employer != pageA {
		t.Fatalf("checks at the same moment must leave the job closed with its page: %+v", raced)
	}
	if s := record(racer, false, "", ""); s.closedAt == nil || !s.closedAt.Equal(*raced.closedAt) || s.reason != raced.reason {
		t.Fatalf("the closure must stand afterwards: %+v, was %+v", s, raced)
	}
}
