package discovery

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/db/dbtest"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// ownStore is a migrated database of the test's own: a run scores its postings
// for every account, those of other packages' tests in the shared one included.
func ownStore(t *testing.T) (context.Context, *store.Store) {
	t.Helper()
	ctx := context.Background()
	pool, err := database.Open(ctx, dbtest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return ctx, store.New(pool)
}

// fanOutBoard is a board Ana discovers, which lists one more invented posting
// at every read, so every run adds one. Bea only has the shared jobs scored.
type fanOutBoard struct {
	t        *testing.T
	ctx      context.Context
	st       *store.Store
	svc      *Service
	company  string
	ana, bea string
}

func newFanOutBoard(t *testing.T) *fanOutBoard {
	t.Helper()
	ctx, st := ownStore(t)
	run := fmt.Sprint(time.Now().UnixNano())
	b := &fanOutBoard{t: t, ctx: ctx, st: st, svc: NewService(st), company: "Fan Out Test " + run}
	user := func(name string) string {
		t.Helper()
		u, err := st.CreateUser(ctx, "fan-out-"+name+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	b.ana, b.bea = user("ana"), user("bea")
	if _, err := st.AddDiscoverySource(ctx, b.ana, models.DiscoverySource{Provider: "greenhouse", Name: b.company, Identifier: "fan-out-" + run, Active: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveDiscoverySettings(ctx, b.ana, models.DiscoverySettings{Enabled: true, IntervalMinutes: 1440, MaxJobsPerRun: 10}); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	board := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listed, count := []string{}, reads.Add(1)
		for i := int32(1); i <= count; i++ {
			listed = append(listed, fmt.Sprintf(`{"id":%d,"title":"Engineer %d","absolute_url":"https://example.test/%s/%d","content":"An invented posting."}`, i, i, run, i))
		}
		fmt.Fprintf(w, `{"jobs":[%s]}`, strings.Join(listed, ","))
	}))
	t.Cleanup(board.Close)
	b.svc.Fetcher.GreenhouseBase = board.URL
	b.svc.onlyUser = b.ana
	return b
}

// matches is how many of the board's jobs a user sees.
func (b *fanOutBoard) matches(user string) (n int) {
	b.t.Helper()
	jobs, _, err := b.st.Jobs(b.ctx, user, store.JobQuery{})
	if err != nil {
		b.t.Fatal(err)
	}
	for _, x := range jobs {
		if x.Job.Company == b.company {
			n++
		}
	}
	return n
}

func (b *fanOutBoard) within(what string, done func() bool) {
	b.t.Helper()
	for deadline := time.Now().Add(time.Minute); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			b.t.Fatalf("%s did not happen within a minute", what)
		}
	}
}

// startRun starts Ana's run by hand and waits until it is stored. The channel
// receives the answer to who started it.
func (b *fanOutBoard) startRun(ctx context.Context) <-chan error {
	b.t.Helper()
	answer := make(chan error, 1)
	go func() { _, err := b.svc.RunUser(ctx, b.ana); answer <- err }()
	b.within("the run itself", func() bool {
		settings, err := b.st.DiscoverySettings(b.ctx, b.ana)
		if err != nil {
			b.t.Fatal(err)
		}
		return settings.LastRunAt != nil
	})
	if n := b.matches(b.ana); n != 1 {
		b.t.Fatalf("the run left %d matches for its own account, want 1", n)
	}
	return answer
}

// Another account's matching pass holds back that account's own scoring and
// the answer to who started a run. The scoring goes on when they go away.
func TestAManualRunAnswersAfterScoringForOthersPostgres(t *testing.T) {
	b := newFanOutBoard(t)
	unlock := b.svc.LockMatching(b.bea)
	defer unlock()
	started, goAway := context.WithCancel(b.ctx)
	defer goAway()
	answer := b.startRun(started)
	goAway()
	select {
	case err := <-answer:
		t.Fatalf("the run answered before the scoring was done: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if n := b.matches(b.bea); n != 0 {
		t.Fatalf("%d jobs were scored for an account whose lock is held", n)
	}
	unlock()
	if err := <-answer; err != nil {
		t.Fatal(err)
	}
	if n := b.matches(b.bea); n != 1 {
		t.Fatalf("the other account has %d matches, want 1", n)
	}
}

// While a run's scoring waits for another account, the next run starts and ends.
func TestTheNextRunDoesNotWaitForScoringPostgres(t *testing.T) {
	b := newFanOutBoard(t)
	unlock := b.svc.LockMatching(b.bea)
	defer unlock()
	answer := b.startRun(b.ctx)
	b.runDue()
	if own, other := b.matches(b.ana), b.matches(b.bea); own != 2 || other != 0 {
		t.Fatalf("after the scheduled run: %d matches of its own and %d of the other account, want 2 and 0", own, other)
	}
	unlock()
	if err := <-answer; err != nil {
		t.Fatal(err)
	}
}

func TestAScheduledRunScoresForOthersPostgres(t *testing.T) {
	b := newFanOutBoard(t)
	unlock := b.svc.LockMatching(b.bea)
	defer unlock()
	b.runDue()
	if own, other := b.matches(b.ana), b.matches(b.bea); own != 1 || other != 0 {
		t.Fatalf("after the run: %d matches of its own and %d of the other account, want 1 and 0", own, other)
	}
	unlock()
	b.within("scoring for the other account", func() bool { return b.matches(b.bea) == 1 })
}

// runDue runs Ana's schedule as the scheduler does, which must not wait for Bea.
func (b *fanOutBoard) runDue() {
	b.t.Helper()
	if _, err := b.st.DB.Exec(b.ctx, `UPDATE discovery_settings SET next_run_at=now()-interval '1 minute' WHERE user_id=$1`, b.ana); err != nil {
		b.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { b.svc.runDue(b.ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Minute):
		b.t.Fatal("the scheduler waited for another account's matching pass")
	}
}

// Out of time, the pass ends though a lock is held, and visits no account after it.
func TestScoringForEveryoneEndsWithItsTimePostgres(t *testing.T) {
	b := newFanOutBoard(t)
	b.runDue()
	b.within("scoring for the other account", func() bool { return b.matches(b.bea) == 1 })
	if _, err := b.st.CreateUser(b.ctx, "later@example.test", "not a real hash"); err != nil {
		t.Fatal(err)
	}
	defer b.svc.LockMatching(b.bea)()
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(before)
	short, cancel := context.WithTimeout(b.ctx, 2*time.Second)
	defer cancel()
	ended := make(chan struct{})
	go func() { b.svc.scoreCatalogForEveryone(short, nil); close(ended) }()
	select {
	case <-ended:
	case <-time.After(30 * time.Second):
		t.Fatal("the pass outlived its time")
	}
	if short.Err() == nil {
		t.Fatal("the pass did not wait for the held account")
	}
	// Each account visited says so when it is not scored: only Bea was.
	if n := strings.Count(log.String(), "score the catalog for an account"); n != 1 || !strings.Contains(log.String(), "accounts_left=1") {
		t.Errorf("%d accounts were visited in vain, want 1:\n%s", n, log.String())
	}
}

// The scoring after a run leaves alone what a later run adds, which that run
// may still change, and which it has scored once it is over.
func TestScoringAfterARunLeavesTheNextRunsJobsPostgres(t *testing.T) {
	b := newFanOutBoard(t)
	exclude := `INSERT INTO filter_presets(user_id,name,active,excluded_technologies) VALUES($1,'No Java',true,'{Java}')`
	if _, err := b.st.DB.Exec(b.ctx, exclude, b.bea); err != nil {
		t.Fatal(err)
	}
	first, err := b.svc.run(b.ctx, b.ana)
	if err != nil || first.JobsAdded != 1 {
		t.Fatalf("the first run added %d, %v", first.JobsAdded, err)
	}
	second, err := b.svc.run(b.ctx, b.ana)
	if err != nil || second.JobsAdded != 1 {
		t.Fatalf("the second run added %d, %v", second.JobsAdded, err)
	}
	// A run whose end was not stored cannot tell its jobs from a later run's.
	b.svc.scoreAfter(b.ctx, models.DiscoveryRun{JobsAdded: 1})
	if n := b.matches(b.bea); n != 0 {
		t.Fatalf("after a run without an end Bea has %d jobs, want none", n)
	}
	// As if the second run were still going: its job may yet change.
	b.svc.scoreAfter(b.ctx, first)
	if n := b.matches(b.bea); n != 1 {
		t.Fatalf("after the first run's scoring Bea has %d jobs, want 1", n)
	}
	if tag, err := b.st.DB.Exec(b.ctx, `UPDATE jobs SET description='An invented posting that needs Java.' WHERE company=$1 AND title='Engineer 2'`, b.company); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("change the second job: %d, %v", tag.RowsAffected(), err)
	}
	b.svc.scoreAfter(b.ctx, second)
	jobs, _, err := b.st.Jobs(b.ctx, b.bea, store.JobQuery{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, x := range jobs {
		seen[x.Job.Title] = x.Match.Rejected
	}
	if len(seen) != 2 || seen["Engineer 1"] || !seen["Engineer 2"] {
		t.Errorf("rejected for Bea: %v, want only the job that needs Java", seen)
	}
}
