package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

type outcomeEnv struct {
	*testing.T
	ctx      context.Context
	st       *Store
	ana, bob string
	run      string
}

var outcomeKey = []byte("outcome-store-test-key")

func newOutcomeEnv(t *testing.T) *outcomeEnv {
	t.Helper()
	dsn := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	e := &outcomeEnv{T: t, ctx: ctx, st: New(pool), run: fmt.Sprint(time.Now().UnixNano())}
	for name, id := range map[string]*string{"ana": &e.ana, "bob": &e.bob} {
		u, err := e.st.CreateUser(ctx, "outcome-"+name+"-"+e.run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		*id = u.ID
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1 OR id=$2`, e.ana, e.bob); err != nil {
			t.Error(err)
		}
	})
	return e
}

func (e *outcomeEnv) imported(user, key, status, kind, appliedAt string) string {
	e.Helper()
	in := models.HistoryImport{Mode: "preview", Record: models.ExternalApplicationInput{ExternalKey: key, Employer: "Outcome " + key + e.run, Title: "Backend Engineer",
		Status: status, AppliedAt: appliedAt, Source: "synthetic archive", EvidenceRef: "archive:receipt-" + key, EvidenceKind: kind, CVVersion: "cv-one"}}
	p, err := e.st.ImportExternalHistory(e.ctx, user, in, outcomeKey)
	if err != nil {
		e.Fatal(err)
	}
	in.Mode, in.PreviewToken = "commit", p.PreviewToken
	if p, err = e.st.ImportExternalHistory(e.ctx, user, in, outcomeKey); err != nil {
		e.Fatal(err)
	}
	return p.Record.ID
}

func (e *outcomeEnv) preview(user, id string, x models.ExternalOutcomeInput) models.OutcomePreview {
	e.Helper()
	p, err := e.st.AddExternalOutcome(e.ctx, user, id, models.OutcomeImport{Outcome: x, Mode: "preview"}, outcomeKey)
	if err != nil {
		e.Fatal(err)
	}
	return p
}

func (e *outcomeEnv) commit(user, id string, x models.ExternalOutcomeInput, token string, reviewed bool) (models.OutcomePreview, error) {
	return e.st.AddExternalOutcome(e.ctx, user, id, models.OutcomeImport{Outcome: x, Mode: "commit", PreviewToken: token, Reviewed: reviewed}, outcomeKey)
}

func (e *outcomeEnv) record(id string, x models.ExternalOutcomeInput) models.ExternalApplication {
	e.Helper()
	p, err := e.commit(e.ana, id, x, e.preview(e.ana, id, x).PreviewToken, true)
	if err != nil {
		e.Fatalf("%+v: %v (%v)", x, err, p.Reasons)
	}
	return p.Application
}

func (e *outcomeEnv) read(user, id string) models.ExternalApplication {
	e.Helper()
	page, err := e.st.ExternalHistory(e.ctx, user, "", 100)
	if err != nil {
		e.Fatal(err)
	}
	for _, x := range page.Items {
		if x.ID == id {
			return x
		}
	}
	return models.ExternalApplication{}
}

func TestLaterOutcomesAreAddedPostgres(t *testing.T) {
	e := newOutcomeEnv(t)
	id := e.imported(e.ana, "one", "applied", "application_receipt", "2026-01-05")
	before := e.read(e.ana, id)
	if before.LatestStatus != "applied" || len(before.Outcomes) != 0 {
		t.Fatalf("after the import: %+v", before)
	}

	interview := outcome("interview", "interview", "2026-02-01")
	p := e.preview(e.ana, id, interview)
	if p.Action != "create" || len(p.Reasons) != 0 || p.LatestStatus != "interview" || p.LatestOutcomeAt != "2026-02-01" || p.Application.LatestStatus != "applied" {
		t.Fatalf("preview %+v", p)
	}
	if got := e.read(e.ana, id); len(got.Outcomes) != 0 || got.LatestStatus != "applied" {
		t.Fatal("a preview wrote something")
	}
	if _, err := e.commit(e.ana, id, interview, "", false); !errors.Is(err, ErrOutcomeConflict) {
		t.Errorf("a commit without its preview: %v", err)
	}
	if _, err := e.commit(e.ana, id, outcome("interview", "interview", "2026-02-02"), p.PreviewToken, false); !errors.Is(err, ErrOutcomeConflict) {
		t.Errorf("a commit of other facts than previewed: %v", err)
	}
	done, err := e.commit(e.ana, id, interview, p.PreviewToken, false)
	if err != nil || done.Application.LatestStatus != "interview" || len(done.Application.Outcomes) != 1 {
		t.Fatalf("commit %+v, %v", done, err)
	}

	// A retry changes nothing, with the used token or without one.
	for _, token := range []string{p.PreviewToken, ""} {
		again, err := e.commit(e.ana, id, interview, token, false)
		if err != nil || again.Action != "unchanged" || len(again.Application.Outcomes) != 1 {
			t.Errorf("retry %+v, %v", again, err)
		}
	}
	// The same key with other facts, or for another application, is a conflict.
	other := e.imported(e.ana, "two", "applied", "application_receipt", "")
	changed := interview
	changed.OccurredAt = "2026-02-09"
	for _, c := range []struct {
		id string
		x  models.ExternalOutcomeInput
	}{{id, changed}, {other, interview}} {
		p := e.preview(e.ana, c.id, c.x)
		if p.Action != "conflict" || len(p.Reasons) == 0 {
			t.Errorf("preview of a used key: %+v", p)
		}
		if _, err := e.commit(e.ana, c.id, c.x, p.PreviewToken, true); !errors.Is(err, ErrOutcomeConflict) {
			t.Errorf("a used key was committed: %v", err)
		}
	}

	// Another outcome recorded after a preview makes that preview stale.
	rejection := outcome("rejection", "rejected", "2026-03-01")
	stale := e.preview(e.ana, id, rejection)
	e.record(id, outcome("second", "interview", "2026-02-10"))
	if _, err := e.commit(e.ana, id, rejection, stale.PreviewToken, false); !errors.Is(err, ErrOutcomeConflict) {
		t.Errorf("a stale preview was committed: %v", err)
	}
	e.record(id, rejection)
	// Also when what was recorded meanwhile leaves the latest as it was.
	offer := outcome("offer", "offer", "2026-03-09")
	stale = e.preview(e.ana, id, offer)
	// Learned last, but of an earlier day.
	got := e.record(id, outcome("late news", "interview", "2026-01-20"))
	if got.LatestStatus != "rejected" || got.LatestOutcomeAt != "2026-03-01" || got.OutcomeUnclear {
		t.Errorf("after an older interview: %s on %q, unclear %t", got.LatestStatus, got.LatestOutcomeAt, got.OutcomeUnclear)
	}

	if _, err := e.commit(e.ana, id, offer, stale.PreviewToken, true); !errors.Is(err, ErrOutcomeConflict) {
		t.Errorf("a preview from before the older interview was committed: %v", err)
	}

	// The import stands as it was, and every outcome with what was stated.
	got = e.read(e.ana, id)
	if got.ExternalApplicationInput != before.ExternalApplicationInput || !got.ImportedAt.Equal(before.ImportedAt) {
		t.Errorf("the import changed: %+v, was %+v", got, before)
	}
	stated := []models.ExternalOutcomeInput{interview, outcome("second", "interview", "2026-02-10"), rejection, outcome("late news", "interview", "2026-01-20")}
	if len(got.Outcomes) != len(stated) {
		t.Fatalf("outcomes %+v", got.Outcomes)
	}
	for i, x := range got.Outcomes {
		if x.ExternalOutcomeInput != stated[i] {
			t.Errorf("outcome %d is %+v, want %+v", i, x.ExternalOutcomeInput, stated[i])
		}
		if x.RecordedAt.Before(before.ImportedAt) {
			t.Errorf("%s recorded at %v", x.EventKey, x.RecordedAt)
		}
	}
	// Importing the same record again still finds it unchanged.
	again, err := e.st.ImportExternalHistory(e.ctx, e.ana, models.HistoryImport{Mode: "commit", Record: before.ExternalApplicationInput}, outcomeKey)
	if err != nil || again.Action != "unchanged" {
		t.Errorf("import again: %s, %v", again.Action, err)
	}
}

// An application keeps a bounded number of outcomes, and a retry of one it has
// still succeeds then. Pages of many large ones stay readable.
func TestOutcomesAreBoundedPostgres(t *testing.T) {
	e := newOutcomeEnv(t)
	wide := func(n int) models.ExternalOutcomeInput {
		x := outcome(fmt.Sprint(n, strings.Repeat("&", 1900)), "interview", "")
		x.EvidenceRef, x.Source = fmt.Sprint(n, strings.Repeat("<", 1990)), strings.Repeat("&", 2000)
		return x
	}
	const documented = 50
	ids := map[string]bool{}
	for i := range 20 {
		ids[e.imported(e.ana, fmt.Sprint("a", i), "applied", "application_receipt", "")] = true
	}
	var full string
	for id := range ids {
		full = id
	}
	for i := range documented {
		e.record(full, wide(i))
	}
	over := e.preview(e.ana, full, wide(documented))
	if over.Action != "conflict" || !strings.Contains(strings.Join(over.Reasons, " "), "as many outcomes") {
		t.Errorf("one too many: %s %v", over.Action, over.Reasons)
	}
	if _, err := e.commit(e.ana, full, wide(documented), over.PreviewToken, true); !errors.Is(err, ErrOutcomeConflict) {
		t.Errorf("one too many was recorded: %v", err)
	}
	if again, err := e.commit(e.ana, full, wide(3), "", false); err != nil || again.Action != "unchanged" {
		t.Errorf("a retry at the limit: %s, %v", again.Action, err)
	}
	if _, err := e.st.DB.Exec(e.ctx, `INSERT INTO external_application_outcomes(user_id,history_id,event_key,event)
		SELECT o.user_id, h.id, h.id::text||o.event_key, jsonb_set(o.event,'{event_key}',to_jsonb(h.id::text||o.event_key)) FROM external_application_outcomes o JOIN external_application_history h ON h.user_id=o.user_id AND h.id<>o.history_id WHERE o.history_id=$1`, full); err != nil {
		t.Fatal(err)
	}
	pages, after := 0, ""
	for {
		page, err := e.st.ExternalHistory(e.ctx, e.ana, after, 100)
		if err != nil || len(page.Items) == 0 {
			t.Fatal(len(page.Items), err)
		}
		raw, _ := json.Marshal(page)
		if len(raw) > 4<<20+1000 {
			t.Errorf("a page of %d bytes", len(raw))
		}
		for _, x := range page.Items {
			if !ids[x.ID] || len(x.Outcomes) != documented {
				t.Errorf("%s with %d outcomes, or twice", x.ID, len(x.Outcomes))
			}
			delete(ids, x.ID)
		}
		pages++
		if after = page.Next; after == "" {
			break
		}
	}
	if len(ids) != 0 || pages < 2 {
		t.Errorf("%d pages left out %v", pages, ids)
	}
}

// A list or a preview read while an outcome is committed shows the account
// before it or after it, never half of each.
func TestReadsSeeOneStatePostgres(t *testing.T) {
	e := newOutcomeEnv(t)
	id := e.imported(e.ana, "one", "applied", "application_receipt", "")
	stop, failed := make(chan struct{}), make(chan string, 2)
	var reads sync.WaitGroup
	settled := func(x models.ExternalApplication) bool {
		// Each is recorded a day after the one before.
		if len(x.Outcomes) == 0 {
			return x.LatestStatus == "applied"
		}
		last := x.Outcomes[len(x.Outcomes)-1]
		return x.LatestStatus == last.Status && x.LatestOutcomeAt == last.OccurredAt
	}
	recorded := func(i int) models.ExternalOutcomeInput {
		return outcome(fmt.Sprint("o", i), []string{"interview", "rejected"}[i%2], time.Date(2026, 2, 1+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly))
	}
	for _, read := range []func() (models.ExternalApplication, error){
		func() (models.ExternalApplication, error) {
			page, err := e.st.ExternalHistory(e.ctx, e.ana, "", 10)
			if err != nil || len(page.Items) != 1 {
				return models.ExternalApplication{}, err
			}
			return page.Items[0], nil
		},
		func() (models.ExternalApplication, error) {
			p, err := e.st.AddExternalOutcome(e.ctx, e.ana, id, models.OutcomeImport{Outcome: recorded(20), Mode: "preview"}, outcomeKey)
			if there := slices.ContainsFunc(p.Application.Outcomes, func(o models.ExternalOutcome) bool { return o.EventKey == "o20" }); err == nil && there != (p.Action == "unchanged") {
				err = fmt.Errorf("%s with the outcome there: %t", p.Action, there)
			}
			return p.Application, err
		},
	} {
		reads.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				if x, err := read(); err != nil || !settled(x) {
					failed <- fmt.Sprintf("%s on %q with %d outcomes, %v", x.LatestStatus, x.LatestOutcomeAt, len(x.Outcomes), err)
					return
				}
			}
		})
	}
	for i := range 40 {
		e.record(id, recorded(i))
	}
	close(stop)
	reads.Wait()
	close(failed)
	for x := range failed {
		t.Error(x)
	}
}

func TestOutcomesThatNeedAReviewPostgres(t *testing.T) {
	e := newOutcomeEnv(t)
	id := e.imported(e.ana, "one", "applied", "application_receipt", "2026-01-05")
	e.record(id, outcome("no", "rejected", "2026-03-01"))
	generic := e.imported(e.ana, "maybe", "unknown", "generic_receipt", "")
	same := outcome("same evidence", "rejected", "2026-03-02")
	same.EvidenceRef = "archive:no"
	for name, c := range map[string]struct {
		id     string
		x      models.ExternalOutcomeInput
		reason string
	}{
		"an undated decision": {id, outcome("yes", "offer", ""), "does not settle"},
		"evidence used twice": {id, same, "same evidence"},
		"a record of nothing": {generic, outcome("generic no", "rejected", ""), "does not prove"},
	} {
		t.Run(name, func(t *testing.T) {
			p := e.preview(e.ana, c.id, c.x)
			if p.Action != "review" || !strings.Contains(strings.Join(p.Reasons, " "), c.reason) {
				t.Fatalf("preview %s %v", p.Action, p.Reasons)
			}
			if _, err := e.commit(e.ana, c.id, c.x, p.PreviewToken, false); !errors.Is(err, ErrOutcomeConflict) {
				t.Errorf("committed without the review: %v", err)
			}
		})
	}
	// Contradicting evidence is kept beside what stood, and said to be unclear.
	got := e.record(id, outcome("yes", "offer", ""))
	if got.LatestStatus != "rejected" || !got.OutcomeUnclear || len(got.Outcomes) != 2 {
		t.Errorf("after contradicting evidence: %s, unclear %t, %d outcomes", got.LatestStatus, got.OutcomeUnclear, len(got.Outcomes))
	}
	// A later dated one leaves the undated one open.
	if got = e.record(id, outcome("settled", "withdrawn", "2026-04-01")); got.LatestStatus != "withdrawn" || !got.OutcomeUnclear {
		t.Errorf("an undated offer beside a dated withdrawal: %s, unclear %t", got.LatestStatus, got.OutcomeUnclear)
	}
	var invalid ErrOutcomeInvalid
	if _, err := e.st.AddExternalOutcome(e.ctx, e.ana, id, models.OutcomeImport{Mode: "preview", Outcome: outcome("early", "rejected", "2025-12-01")}, outcomeKey); !errors.As(err, &invalid) {
		t.Errorf("an outcome before the application: %v", err)
	}
	if _, err := e.st.AddExternalOutcome(e.ctx, e.ana, id, models.OutcomeImport{Mode: "preview", Outcome: outcome("a", "rejected", "")}, nil); err == nil {
		t.Error("previewed without a key to sign with")
	}
}

// Nobody reaches another account's application or its evidence.
func TestOutcomesArePerAccountPostgres(t *testing.T) {
	e := newOutcomeEnv(t)
	id := e.imported(e.ana, "one", "applied", "application_receipt", "")
	bobs := e.imported(e.bob, "one", "applied", "application_receipt", "")
	no := outcome("no", "rejected", "2026-03-01")
	e.record(id, no)
	for _, mode := range []string{"preview", "commit"} {
		for _, target := range []string{id, "not-an-id", "00000000-0000-0000-0000-000000000000"} {
			p, err := e.st.AddExternalOutcome(e.ctx, e.bob, target, models.OutcomeImport{Outcome: no, Mode: mode, Reviewed: true}, outcomeKey)
			if !errors.Is(err, pgx.ErrNoRows) || p.Application.ID != "" {
				t.Errorf("%s on %s: %+v, %v", mode, target, p, err)
			}
		}
	}
	// The same key is free in another account, and its token worthless there.
	anas := e.preview(e.ana, e.imported(e.ana, "two", "applied", "application_receipt", ""), outcome("x", "rejected", ""))
	if _, err := e.commit(e.bob, bobs, outcome("x", "rejected", ""), anas.PreviewToken, true); !errors.Is(err, ErrOutcomeConflict) {
		t.Errorf("another account's token: %v", err)
	}
	if p := e.preview(e.bob, bobs, no); p.Action != "create" {
		t.Errorf("a key another account uses: %+v", p)
	}
	if got := e.read(e.bob, bobs); len(got.Outcomes) != 0 || got.LatestStatus != "applied" {
		t.Errorf("Bob sees %+v", got)
	}
}

// Two commits of one preview at the same moment record one outcome.
func TestOneOutcomeOfTwoCommitsPostgres(t *testing.T) {
	e := newOutcomeEnv(t)
	id := e.imported(e.ana, "one", "applied", "application_receipt", "")
	x := outcome("no", "rejected", "2026-03-01")
	token := e.preview(e.ana, id, x).PreviewToken
	var wait sync.WaitGroup
	for range 6 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := e.commit(e.ana, id, x, token, false); err != nil {
				t.Error(err)
			}
		}()
	}
	wait.Wait()
	if got := e.read(e.ana, id); len(got.Outcomes) != 1 {
		t.Errorf("%d outcomes", len(got.Outcomes))
	}
}

// What a job shows of its company's history is the latest outcome, and adding
// one creates no job, application or outbox entry.
func TestAJobShowsTheLatestOutcomePostgres(t *testing.T) {
	e := newOutcomeEnv(t)
	id := e.imported(e.ana, "one", "applied", "application_receipt", "2026-01-05")
	generic := e.imported(e.ana, "maybe", "unknown", "generic_receipt", "")
	mixed := e.imported(e.ana, "mixed", "unknown", "generic_receipt", "")
	jobs := map[string]string{}
	for _, key := range []string{"one", "maybe", "mixed"} {
		job, err := e.st.CreateDiscoveredJob(e.ctx, e.ana, "", "greenhouse", "Example board", key, "outcome-"+key+e.run, models.JobInput{
			Title: "Backend Engineer", Company: "Outcome " + key + e.run, Description: "An invented posting.", ApplyURL: "https://example.test/" + key + e.run})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.st.SaveJobMatch(e.ctx, e.ana, job.ID, models.Evaluation{Breakdown: map[string]int{}}, ""); err != nil {
			t.Fatal(err)
		}
		jobs[key] = job.ID
		t.Cleanup(func() { _, _ = e.st.DB.Exec(e.ctx, `DELETE FROM jobs WHERE id=$1`, job.ID) })
	}
	counts := func() (n string) {
		t.Helper()
		if err := e.st.DB.QueryRow(e.ctx, `SELECT concat((SELECT count(*) FROM job_matches WHERE user_id=$1),' ',(SELECT count(*) FROM applications WHERE user_id=$1),' ',
			(SELECT count(*) FROM application_outbox WHERE user_id=$1),' ',(SELECT count(*) FROM outbound_clicks WHERE user_id=$1))`, e.ana).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	entry := func(key string) *models.HistoryEntry {
		t.Helper()
		x, err := e.st.Job(e.ctx, e.ana, jobs[key])
		if err != nil {
			t.Fatal(err)
		}
		if x.Job.ApplicationHistory == nil {
			return nil
		}
		return &x.Job.ApplicationHistory.Entries[0]
	}
	// An application of the account's own, to the same company, and the whole catalog of it.
	if _, err := e.st.DB.Exec(e.ctx, `INSERT INTO applications(user_id,job_id,status,notes) VALUES($1,$2,'draft','By hand')`, e.ana, jobs["one"]); err != nil {
		t.Fatal(err)
	}
	native := func() (all string) {
		t.Helper()
		if err := e.st.DB.QueryRow(e.ctx, `SELECT concat((SELECT jsonb_agg(to_jsonb(a) ORDER BY a.id) FROM applications a WHERE a.user_id=$1),
			(SELECT jsonb_agg(to_jsonb(j) ORDER BY j.id) FROM jobs j WHERE j.company LIKE '%'||$2))`, e.ana, e.run).Scan(&all); err != nil {
			t.Fatal(err)
		}
		return all
	}
	untouched, before := native(), counts()
	if got := entry("one"); got == nil || got.Status != "applied" || got.EvidenceRef != "archive:receipt-one" {
		t.Fatalf("before: %+v", got)
	}
	if got := entry("maybe"); got != nil {
		t.Fatalf("a generic receipt counts as history: %+v", got)
	}
	e.record(id, outcome("no", "rejected", "2026-03-01"))
	if got := entry("one"); got.Status != "rejected" || got.OutcomeAt != "2026-03-01" || got.AppliedAt != "2026-01-05" || got.EvidenceKind != "rejection" ||
		got.EvidenceRef != "archive:no" || got.CVLabel != "cv-one" || got.OutcomeUnclear {
		t.Errorf("after a rejection: %+v", got)
	}
	e.record(id, outcome("yes", "offer", ""))
	if got := entry("one"); got.Status != "rejected" || !got.OutcomeUnclear {
		t.Errorf("after contradicting evidence: %+v", got)
	}
	e.record(generic, outcome("generic no", "rejected", ""))
	if got := entry("maybe"); got == nil || got.Status != "rejected" || !got.DateUnknown || got.OutcomeAt != "" {
		t.Errorf("a rejection proves the application it answers: %+v", got)
	}
	// Days and times that overlap still leave one the latest.
	for _, x := range []models.ExternalOutcomeInput{outcome("a", "offer", "2026-03-01"), outcome("b", "interview", "2026-03-02"),
		outcome("c", "rejected", "2026-03-01T12:00:00Z"), outcome("d", "interview", "2026-03-01T13:00:00Z")} {
		e.record(mixed, x)
	}
	if got := entry("mixed"); got == nil || got.Status != "interview" || got.OutcomeAt != "2026-03-02" || got.OutcomeUnclear {
		t.Errorf("after overlapping dates: %+v", got)
	}
	// It is history like any other then: a filter that leaves out companies
	// applied to before rejects the job and withholds its links.
	if _, err := e.st.DB.Exec(e.ctx, `INSERT INTO filter_presets (user_id, name, active, history_mode) VALUES ($1, 'Test', true, 'company')`, e.ana); err != nil {
		t.Fatal(err)
	}
	if x, err := e.st.Job(e.ctx, e.ana, jobs["maybe"]); err != nil || !x.Match.Rejected || x.Job.ApplyURL != "" {
		t.Errorf("a company known by its rejection: rejected %t, %q, %v", x.Match.Rejected, x.Job.ApplyURL, err)
	}
	if after := native(); after != untouched {
		t.Errorf("the account's own application or the catalog changed from %s to %s", untouched, after)
	}
	if after := counts(); after != before {
		t.Errorf("rows of the account went from %s to %s", before, after)
	}
}
