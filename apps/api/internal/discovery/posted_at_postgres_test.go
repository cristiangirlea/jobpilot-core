package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"jobpilot/core/api/internal/extraction"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// datedBoard is a Greenhouse board of invented postings, discovered by Ana. Bea
// rejects what is older than 30 days.
type datedBoard struct {
	t        *testing.T
	ctx      context.Context
	st       *store.Store
	svc      *Service
	run      string
	company  string
	ana, bea string
	postings atomic.Value // []datedPosting
}

type datedPosting struct {
	ID    int64
	Title string
	First string // first_published, or "" for a posting that does not say
	Text  string
}

func newDatedBoard(t *testing.T) *datedBoard {
	t.Helper()
	ctx, st := ownStore(t)
	run := fmt.Sprint(time.Now().UnixNano())
	b := &datedBoard{t: t, ctx: ctx, st: st, svc: NewService(st), run: run, company: "Posted At Test " + run}
	b.ana, b.bea = b.user("ana"), b.user("bea")
	b.exec(`INSERT INTO filter_presets(user_id,name,active,max_age_days) VALUES($1,'Recent',true,30)`, b.bea)
	if _, err := st.AddDiscoverySource(ctx, b.ana, models.DiscoverySource{Provider: "greenhouse", Name: b.company, Identifier: "posted-at-" + run, Active: true}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jobs := []map[string]any{}
		for _, p := range b.postings.Load().([]datedPosting) {
			job := map[string]any{"id": p.ID, "title": p.Title, "absolute_url": b.link(p.ID), "content": "An invented posting." + p.Text, "updated_at": "2026-12-20T00:00:00Z"}
			if p.First != "" {
				job["first_published"] = p.First + "T00:00:00Z"
			}
			jobs = append(jobs, job)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jobs": jobs})
	}))
	t.Cleanup(server.Close)
	b.svc.Fetcher.GreenhouseBase = server.URL
	return b
}

func (b *datedBoard) exec(sql string, args ...any) {
	b.t.Helper()
	if _, err := b.st.DB.Exec(b.ctx, sql, args...); err != nil {
		b.t.Fatal(err)
	}
}

func (b *datedBoard) user(name string) string {
	b.t.Helper()
	u, err := b.st.CreateUser(b.ctx, "posted-at-"+name+b.run+"@example.test", "not a real hash")
	if err != nil {
		b.t.Fatal(err)
	}
	return u.ID
}

func (b *datedBoard) link(id int64) string {
	return fmt.Sprintf("https://example.test/%s/%d", b.run, id)
}

// lists has the board list the first count postings, each dated first.
func (b *datedBoard) lists(count int, first string) {
	var list []datedPosting
	for i := 1; i <= count; i++ {
		list = append(list, datedPosting{int64(i), fmt.Sprintf("Engineer %d", i), first, ""})
	}
	b.postings.Store(list)
}

func (b *datedBoard) discover(budget int) models.DiscoveryRun {
	b.t.Helper()
	if _, err := b.st.SaveDiscoverySettings(b.ctx, b.ana, models.DiscoverySettings{IntervalMinutes: 1440, MaxJobsPerRun: budget}); err != nil {
		b.t.Fatal(err)
	}
	done, err := b.svc.RunUser(b.ctx, b.ana)
	if err != nil {
		b.t.Fatal(err)
	}
	return done
}

// seen are the board's jobs as Bea reads them, by title.
func (b *datedBoard) seen() map[string]models.JobWithMatch {
	b.t.Helper()
	jobs, _, err := b.st.Jobs(b.ctx, b.bea, store.JobQuery{})
	if err != nil {
		b.t.Fatal(err)
	}
	found := map[string]models.JobWithMatch{}
	for _, x := range jobs {
		if x.Job.Company == b.company {
			found[x.Job.Title] = x
		}
	}
	return found
}

// are checks the days of the board's jobs in order, and how many are too old for Bea.
func (b *datedBoard) are(what, want string, tooOld int) {
	b.t.Helper()
	found, days, rejected := b.seen(), []string{}, 0
	for i := 1; i <= len(found); i++ {
		x, day := found[fmt.Sprintf("Engineer %d", i)], "none"
		if x.Job.PostedAt != nil {
			day = x.Job.PostedAt.UTC().Format("2006-01-02")
		}
		if x.Match.Rejected {
			rejected++
		}
		days = append(days, day)
	}
	if got := strings.Join(days, " "); got != want || rejected != tooOld {
		b.t.Errorf("%s: %s and %d too old, want %s and %d", what, got, rejected, want, tooOld)
	}
}

// withheld checks that Bea cannot apply to any of the board's jobs.
func (b *datedBoard) withheld() {
	b.t.Helper()
	b.exec(`UPDATE jobs SET employer_url=apply_url||'/employer' WHERE company=$1`, b.company)
	for title, x := range b.seen() {
		if one, err := b.st.Job(b.ctx, b.bea, x.Job.ID); err != nil || one.Job.ApplyURL != "" || one.Job.EmployerURL != "" || x.Job.ApplyURL != "" || x.Job.EmployerURL != "" {
			b.t.Errorf("%s is too old and still has a link: %q %q %q %q, %v", title, x.Job.ApplyURL, x.Job.EmployerURL, one.Job.ApplyURL, one.Job.EmployerURL, err)
		}
	}
}

func daysAgo(days int) string { return time.Now().UTC().AddDate(0, 0, -days).Format("2006-01-02") }

// Every posting a board lists takes the day it first appeared, also those a
// run has no room for; a later day, which is a refresh, does not replace it.
// A date that makes a posting too old rejects it for everyone who has it.
func TestStoredPostingsTakeTheDayTheyFirstAppearedPostgres(t *testing.T) {
	b := newDatedBoard(t)
	const postings = 5
	all := func(day string) string { return strings.TrimSpace(strings.Repeat(day+" ", postings)) }
	recent, later, old := daysAgo(20), daysAgo(10), daysAgo(90)

	b.lists(postings, "")
	b.discover(100)
	b.are("undated", all("none"), 0)

	b.lists(postings, recent)
	if done := b.discover(2); done.JobsSeen != 2 {
		t.Errorf("a run with room for 2 postings took %d", done.JobsSeen)
	}
	b.are("dated, with room for 2 in the run", all(recent), 0)
	b.lists(postings, later)
	b.discover(2)
	b.are("refreshed", all(recent), 0)
	b.lists(postings, "")
	b.discover(2)
	b.are("no longer dated", all(recent), 0)

	// The same id at another provider is another posting, and a title the
	// source no longer takes is still a stored job.
	b.exec(`UPDATE jobs SET source_provider='lever' WHERE company=$1 AND title='Engineer 5'`, b.company)
	b.exec(`UPDATE discovery_sources SET search_query='engineer 2' WHERE user_id=$1`, b.ana)
	b.lists(postings, old)
	if done := b.discover(100); done.JobsSeen != 1 {
		t.Errorf("a source that takes one title took %d", done.JobsSeen)
	}
	b.are("found to be old", strings.TrimSpace(strings.Repeat(old+" ", postings-1))+" "+recent, postings-1)
}

// A match that could not be scored again after its job's date changed is
// scored by the next run, which finds the date as it is.
func TestAFailedRescoreIsRepeatedByTheNextRunPostgres(t *testing.T) {
	b := newDatedBoard(t)
	b.lists(2, "")
	b.discover(100)
	old := daysAgo(90)
	b.lists(2, old)
	// Bea's matches cannot be written during this run.
	b.exec(`CREATE FUNCTION posted_at_test_refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused for the test'; END $$`)
	b.exec(`CREATE TRIGGER refuse BEFORE INSERT OR UPDATE ON job_matches FOR EACH ROW WHEN (NEW.user_id='` + b.bea + `') EXECUTE FUNCTION posted_at_test_refuse()`)
	b.discover(100)
	b.are("while the matches cannot be written", old+" "+old, 0)
	b.exec(`DROP TRIGGER refuse ON job_matches`)
	if done := b.discover(100); done.JobsAdded != 0 {
		t.Errorf("the next run added %d jobs", done.JobsAdded)
	}
	b.are("after the next run", old+" "+old, 2)
	b.withheld()
}

// An account scored for the first time with the date from before a correction
// is scored again, also when its match is saved after the correction.
func TestAFirstMatchWithAnEarlierDateIsScoredAgainPostgres(t *testing.T) {
	b := newDatedBoard(t)
	b.lists(1, "")
	b.discover(100)
	b.exec(`DELETE FROM job_matches WHERE user_id=$1`, b.bea)
	old := daysAgo(90)
	b.lists(1, old)

	var once sync.Once
	config := b.st.DB.Config()
	config.ConnConfig.Tracer = &onBatch{do: func() { once.Do(func() { b.discover(100) }) }}
	pool, err := pgxpool.NewWithConfig(b.ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	// Another service, as its own lock would keep the run from ending in between.
	if n, err := NewService(store.New(pool)).ScoreCatalog(b.ctx, b.bea); err != nil || n != 1 {
		t.Fatalf("%d jobs scored, want the one, once: %v", n, err)
	}
	b.are("saved after the correction", old, 1)
	b.discover(100)
	b.are("after the next run", old, 1)
	b.withheld()
}

// A repost's text is stored with its date, so a match never holds the new date
// with the old text; and with no date to tell them apart, the text does.
func TestARepostIsScoredWithItsOwnTextPostgres(t *testing.T) {
	recent := daysAgo(3)
	for name, day := range map[string]string{"dated": recent, "without a date": ""} {
		t.Run(name, func(t *testing.T) {
			b := newDatedBoard(t)
			b.exec(`UPDATE filter_presets SET excluded_technologies='{Java}' WHERE user_id=$1`, b.bea)
			text := " Build payment services with Go and Kafka for shops, warehouses and their suppliers."
			b.postings.Store([]datedPosting{{7, "Engineer 7", "", ""}, {1, "Developer", "", text}})
			b.discover(100)
			before := b.seen()["Developer"]
			if before.Match.Rejected {
				t.Fatalf("rejected before the repost: %v", before.Match.RejectionReasons)
			}
			in := models.JobInput{Description: before.Job.Description + " Java.", ApplyURL: b.link(2)}
			if day != "" {
				at, err := time.Parse("2006-01-02", day)
				if err != nil {
					t.Fatal(err)
				}
				in.PostedAt = &at
			}
			// The repost is stored, and an earlier run's scoring comes before anything else of this one.
			b.exec(`UPDATE jobs SET closed_at=now(),closed_reason=$2 WHERE id=$1`, before.Job.ID, ReasonGone)
			if err := b.st.AttachRepost(b.ctx, before.Job.ID, "repost-text-"+b.run, "2", in, goneReasons); err != nil {
				t.Fatal(err)
			}
			if _, err := b.svc.ScoreCatalog(b.ctx, b.bea); err != nil {
				t.Fatal(err)
			}
			if x := b.seen()["Developer"]; !x.Match.Rejected || x.Job.Description != in.Description {
				t.Errorf("scored with the text from before: rejected %t, %q", x.Match.Rejected, x.Job.Description)
			}
			b.postings.Store([]datedPosting{{7, "Engineer 7", "", ""}, {2, "Developer", day, text}})
			b.discover(100)
			if x := b.seen()["Developer"]; x.Match.Rejected {
				t.Errorf("the text without Java is still rejected: %v", x.Match.RejectionReasons)
			}
			if again, err := b.st.HasOutdatedMatches(b.ctx); err != nil || again {
				t.Errorf("matches are still outdated: %t, %v", again, err)
			}
		})
	}
}

// A run ends also when whoever started it is gone, so what it added is scored
// for the others.
func TestARunEndsWithoutItsStarterPostgres(t *testing.T) {
	b := newDatedBoard(t)
	started, err := b.st.StartDiscoveryRun(b.ctx, b.ana)
	if err != nil {
		t.Fatal(err)
	}
	gone, leave := context.WithCancel(b.ctx)
	leave()
	if done, err := b.svc.finish(gone, b.ana, started, context.Canceled); err != nil || done.CompletedAt == nil || done.Status != "failed" {
		t.Errorf("the run is %q, ended %v: %v", done.Status, done.CompletedAt, err)
	}
}

// onBatch runs do before a batch of matches is sent.
type onBatch struct{ do func() }

func (o *onBatch) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}
func (o *onBatch) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (o *onBatch) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	o.do()
	return ctx
}
func (o *onBatch) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (o *onBatch) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

// Of an opening's postings, its job leads to the newest one seen, and to the
// one left once its own is gone, dated or not.
func TestAJobFollowsItsRepostsPostgres(t *testing.T) {
	old, recent, newest := daysAgo(90), daysAgo(3), daysAgo(1)
	for name, gone := range map[string]string{"unlisted": "", "link known gone": ReasonNotFound} {
		t.Run(name, func(t *testing.T) {
			b := newDatedBoard(t)
			b.t = t
			step := func(what string, id int64, day string, rejected bool, listed ...datedPosting) {
				t.Helper()
				b.postings.Store(append([]datedPosting{{7, "Engineer 7", "", ""}}, listed...))
				b.discover(100)
				x, posted := b.seen()["Developer"], ""
				if x.Job.PostedAt != nil {
					posted = x.Job.PostedAt.UTC().Format("2006-01-02")
				}
				if x.Job.ExternalID != fmt.Sprint(id) || posted != day || x.Match.Rejected != rejected || !rejected && (x.Job.ApplyURL != b.link(id) || x.Job.EmployerURL != "") || x.Job.ClosedAt != nil {
					t.Errorf("%s: posting %s of %q at %q, rejected %t, closed %v; want %d of %q, %t", what, x.Job.ExternalID, posted, x.Job.ApplyURL, x.Match.Rejected, x.Job.ClosedAt, id, day, rejected)
				}
				if n := len(b.seen()); n != 2 {
					t.Errorf("%s: %d jobs, want one for each opening", what, n)
				}
			}
			posting := func(id int64, first string) datedPosting { return datedPosting{id, "Developer", first, ""} }
			step("the first posting", 1, old, true, posting(1, old))
			step("a repost without a date beside it", 1, old, true, posting(1, old), posting(2, ""))
			if gone != "" {
				b.exec(`UPDATE jobs SET closed_at=now(),closed_reason=$1 WHERE title='Developer'`, gone)
			}
			b.exec(`UPDATE jobs SET employer_url='https://careers.example.test/1',employer_lookup_after=now()+interval '9 days' WHERE title='Developer'`)
			step("only the repost left", 2, "", false, posting(2, ""))
			if link, err := b.st.JobLinks(b.ctx, b.seen()["Developer"].Job.ID); err != nil || link.EmployerURL != "" || link.EmployerAsked {
				t.Errorf("the repost has the first posting's employer page: %+v, %v", link, err)
			}
			step("the repost dated", 2, recent, false, posting(2, recent))
			step("both listed", 2, recent, false, posting(1, old), posting(2, recent))
			b.exec(`UPDATE jobs SET last_checked_at=now(),verified_at=now(),check_problem='the site asks to sign in' WHERE title='Developer'`)
			step("a newer repost", 3, newest, false, posting(1, old), posting(2, recent), posting(3, newest))
			if job := b.seen()["Developer"].Job; job.LastCheckedAt != nil || job.VerifiedAt != nil || job.CheckProblem != "" {
				t.Errorf("the newer repost has the check of the one before: %v, %v, %q", job.LastCheckedAt, job.VerifiedAt, job.CheckProblem)
			}
			step("only the first left", 1, old, true, posting(1, old))
		})
	}
}

// Two openings whose addresses differ only in their query share a fingerprint;
// one never takes over the other's job.
func TestAnotherOpeningDoesNotReplaceOnePostgres(t *testing.T) {
	b := newDatedBoard(t)
	b.run += "?gh_jid="
	first := datedPosting{1, "Developer", daysAgo(3), " Build payment services with Go and Kafka for shops."}
	second := datedPosting{2, "Developer", daysAgo(1), " Lead mobile design systems, animation and accessibility research."}
	for _, listed := range [][]datedPosting{{first}, {first, second}, {second}} {
		b.postings.Store(listed)
		b.discover(100)
		gone := listed[0].ID == second.ID
		if job := b.seen()["Developer"].Job; job.ExternalID != "1" || !strings.Contains(job.Description, "Kafka") || (job.ClosedAt != nil) != gone {
			t.Errorf("with %d listed the job is posting %s, closed %v: %s", len(listed), job.ExternalID, job.ClosedAt, job.Description)
		}
	}
}

// A posting that moves to another address and keeps its id is known there too,
// so it does not take the room of a new one at every run, and is no younger.
func TestAPostingUnderANewAddressIsKnownPostgres(t *testing.T) {
	b := newDatedBoard(t)
	old := daysAgo(90)
	b.lists(1, old)
	b.discover(1)
	b.run += "-moved"
	b.lists(1, daysAgo(3))
	b.discover(1)
	b.are("moved", old, 1)
	var link string
	if err := b.st.DB.QueryRow(b.ctx, `SELECT apply_url FROM jobs`).Scan(&link); err != nil || link != b.link(1) {
		t.Errorf("the moved posting is still at %q, %v", link, err)
	}
	b.lists(2, old)
	if done := b.discover(1); done.JobsAdded != 1 {
		t.Errorf("the new posting was not taken: %+v", done)
	}
}

// With the extraction's score shown, a corrected date counts in it as well.
func TestACorrectedDateCountsWithExtractionPostgres(t *testing.T) {
	b := newDatedBoard(t)
	b.lists(1, "")
	b.discover(100)
	job := b.seen()["Engineer 1"].Job
	model := "posted-at-" + b.run
	saveFixtureAnswer(t, b.ctx, b.st, models.JobExtraction{JobID: job.ID, Model: model, PromptVersion: extraction.PromptVersion,
		TextHash: extraction.Hash(job.Title, job.Description), Status: "ok",
		Extraction: &models.Extraction{Required: []models.ExtractedSkills{}, Seniority: models.ExtractedSeniority{Level: "unspecified"}}})
	b.svc.ExtractionModel, b.svc.ShadowScoring, b.svc.UseExtraction = model, true, true
	old := daysAgo(90)
	b.lists(1, old)
	b.discover(100)
	b.are("with extraction", old, 1)
	row, err := readShadowMatch(b.ctx, b.st, b.bea, job.ID)
	var shadow models.ShadowEvaluation
	if err != nil || json.Unmarshal([]byte(row.shadow), &shadow) != nil || !shadow.Evaluation.Rejected || !shadow.Shown {
		t.Errorf("the extraction's own evaluation: %s, %v", row.shadow, err)
	}
	if shown, err := b.st.ShownExtraction(b.ctx, b.bea, job.ID); err != nil || shown == nil || shown.ExtractionID == "" {
		t.Errorf("the extraction's answer is not the one shown: %+v, %v", shown, err)
	}
}

// The migration clears Greenhouse's dates, which were edits, and no other's.
// The next run then takes what counted on such a date out of the match, also
// when the board still does not say when the posting first appeared.
func TestGreenhouseDatesAreClearedPostgres(t *testing.T) {
	b := newDatedBoard(t)
	recent := daysAgo(3)
	b.lists(3, recent)
	b.discover(100)
	b.exec(`UPDATE jobs SET source_provider='lever' WHERE title='Engineer 2'`)
	b.exec(`UPDATE jobs SET source_provider='' WHERE title='Engineer 3'`)
	b.exec(`UPDATE job_matches SET posted_at=NULL`) // as before the migration
	before := b.seen()["Engineer 1"].Match
	migration, err := os.ReadFile("../../../../migrations/054_greenhouse_posting_dates.sql")
	if err != nil {
		t.Fatal(err)
	}
	b.exec(string(migration))
	b.are("migrated", "none "+recent+" "+recent, 0)
	b.lists(1, "")
	b.discover(100)
	b.are("discovered again, undated", "none "+recent+" "+recent, 0)
	after := b.seen()["Engineer 1"].Match
	if before.Breakdown["freshness"] != 5 || after.Breakdown["freshness"] != 2 || !strings.Contains(strings.Join(after.RedFlags, " "), "date") {
		t.Errorf("freshness %d before and %d after, want 5 and 2; %q", before.Breakdown["freshness"], after.Breakdown["freshness"], after.RedFlags)
	}
}
