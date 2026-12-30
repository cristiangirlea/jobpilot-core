package store

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/company"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

// earlierEnv makes accounts and listings that are removed when the test ends.
type earlierEnv struct {
	*testing.T
	ctx context.Context
	st  *Store
	run string
	n   int
}

func newEarlierEnv(t *testing.T) *earlierEnv {
	t.Helper()
	dsn := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated throwaway database")
	}
	pool, err := database.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return earlierEnvOn(t, New(pool))
}

func earlierEnvOn(t *testing.T, st *Store) *earlierEnv {
	return &earlierEnv{T: t, ctx: context.Background(), st: st, run: fmt.Sprint(time.Now().UnixNano())}
}

func (e *earlierEnv) exec(sql string, args ...any) {
	e.Helper()
	if _, err := e.st.DB.Exec(e.ctx, sql, args...); err != nil {
		e.Fatal(err)
	}
}

func (e *earlierEnv) user() string {
	e.Helper()
	e.n++
	u, err := e.st.CreateUser(e.ctx, fmt.Sprintf("earlier-%s-%d@example.test", e.run, e.n), "not a real hash")
	if err != nil {
		e.Fatal(err)
	}
	e.Cleanup(func() { e.exec(`DELETE FROM users WHERE id=$1`, u.ID) })
	return u.ID
}

// posting is an address on a known employer board, one per name and run.
func (e *earlierEnv) posting(name string) string {
	return "https://boards.greenhouse.io/" + name + e.run + "/jobs/1001"
}

// job is a listing the user matches: found at apply, applied to at employer when known.
func (e *earlierEnv) job(u, employerName, apply, employer string) string {
	e.Helper()
	e.n++
	key := fmt.Sprintf("earlier-%s-%d", e.run, e.n)
	var id string
	if err := e.st.DB.QueryRow(e.ctx, `INSERT INTO jobs(user_id,title,company,company_normalized,description,apply_url,employer_url,fingerprint,slug)
		VALUES($1,'Backend Engineer',$2,$3,'Build services.',$4,$5,$6,$6) RETURNING id`, u, employerName, company.Normalize(employerName), apply, employer, key).Scan(&id); err != nil {
		e.Fatal(err)
	}
	e.Cleanup(func() { e.exec(`DELETE FROM jobs WHERE id=$1`, id) })
	e.matches(u, id)
	return id
}

func (e *earlierEnv) matches(u, job string) {
	e.Helper()
	e.exec(`INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,80)`, u, job)
}

// moves takes the user's application to the job through statuses.
func (e *earlierEnv) moves(u, job string, statuses ...string) string {
	e.Helper()
	a, err := e.st.CreateApplication(e.ctx, u, job)
	if err != nil {
		e.Fatal(err)
	}
	for _, status := range statuses {
		if _, err := e.st.UpdateApplication(e.ctx, u, a.ID, status, nil); err != nil {
			e.Fatal(err)
		}
	}
	return a.ID
}

func (e *earlierEnv) imported(u, employer, url, date, status, kind string) {
	e.Helper()
	e.n++
	in := models.HistoryImport{Mode: "preview", AllowPossibleDuplicates: true, Record: models.ExternalApplicationInput{
		ExternalKey: fmt.Sprintf("earlier:%s:%d", e.run, e.n), Employer: employer, Title: "Backend Engineer", CanonicalURL: url,
		AppliedAt: date, Status: status, Source: "Fixture ledger", EvidenceKind: kind, EvidenceRef: fmt.Sprintf("fixture:%d", e.n),
	}}
	key := []byte("earlier-application-test-key")
	preview, err := e.st.ImportExternalHistory(e.ctx, u, in, key)
	if err != nil {
		e.Fatal(err)
	}
	in.Mode, in.PreviewToken = "commit", preview.PreviewToken
	if _, err := e.st.ImportExternalHistory(e.ctx, u, in, key); err != nil {
		e.Fatal(err)
	}
}

// refused fails unless applying to the job is refused with want, or allowed when want is "".
func (e *earlierEnv) refused(what, u, job, want string) {
	e.Helper()
	got, err := e.st.EarlierApplication(e.ctx, u, job, nil)
	if err != nil {
		e.Fatal(err)
	}
	if (want == "") != (got == "") || !strings.Contains(got, want) {
		e.Errorf("%s: refused with %q, want %q", what, got, want)
	}
}

const (
	ownApplication = "You already applied to this job"
	appliedPosting = "You already applied to this same posting"
	maybeArrived   = "JobPilot already tried to send an application to this same posting"
)

func TestAnApplicationMadeIsNotMadeAgainPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u := e.user()
	for _, c := range []struct {
		moves []string
		want  string
	}{
		{nil, ""}, {[]string{"ready"}, ""}, {[]string{"withdrawn"}, ""},
		{[]string{"applied"}, ownApplication}, {[]string{"interview"}, ownApplication}, {[]string{"rejected"}, ownApplication}, {[]string{"offer"}, ownApplication},
		{[]string{"applied", "withdrawn"}, ownApplication},
		// Marked by mistake: moving it back lets the user apply after all.
		{[]string{"applied", "draft"}, ""}, {[]string{"applied", "ready"}, ""},
		{[]string{"applied", "draft", "applied"}, ownApplication},
	} {
		job := e.job(u, "Example Works", "https://example.test/jobs/1", "")
		e.refused("before any application", u, job, "")
		e.moves(u, job, c.moves...)
		e.refused(fmt.Sprintf("after %v", c.moves), u, job, c.want)
	}
}

func TestOnePostingListedTwiceIsAppliedToOncePostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u, other := e.user(), e.user()
	const aggregator = "https://aggregator.example/j/1"
	direct := e.job(u, "Example Works", e.posting("acme"), "")
	// The aggregator writes the employer's name its own way.
	listed := e.job(u, "Example Works International", aggregator, e.posting("acme")+"?gh_src=x")
	next := e.job(u, "Example Works", strings.Replace(e.posting("acme"), "1001", "1002", 1), "")
	elsewhere := e.job(u, "Example Works", e.posting("other"), "")
	unknown := e.job(u, "Example Works", aggregator, "")
	own := e.job(u, "Example Works", "https://careers.example.test/jobs/1", "")
	ownAgain := e.job(u, "Example Works", "https://careers.example.test/jobs/1", "")
	for _, job := range []string{direct, listed} {
		e.matches(other, job)
	}

	application := e.moves(u, direct, "applied")
	e.moves(u, own, "applied")
	e.refused("the listing applied to", u, direct, ownApplication)
	e.refused("the same posting through an aggregator", u, listed, appliedPosting+`, recorded as "Backend Engineer" at Example Works`)
	e.refused("another posting of the board", u, next, "")
	e.refused("the same number on another board", u, elsewhere, "")
	e.refused("a listing whose employer's page is not known", u, unknown, "")
	e.refused("an address that is no known board's", u, ownAgain, "")
	e.refused("another user", other, listed, "")

	if _, err := e.st.UpdateApplication(e.ctx, u, application, "draft", nil); err != nil {
		t.Fatal(err)
	}
	e.refused("after the application was moved back", u, listed, "")
	e.moves(u, listed, "applied")
	e.refused("the other way round", u, direct, appliedPosting)
}

func TestImportedApplicationsStopASecondOnePostgres(t *testing.T) {
	e := newEarlierEnv(t)
	day := func(ago int) string { return time.Now().UTC().AddDate(0, 0, -ago).Format("2006-01-02") }
	for _, c := range []struct {
		name, status, kind, date, lookback, want string
	}{
		{"applied", "applied", "application_receipt", day(10), "all", appliedPosting},
		{"rejected", "rejected", "rejection", day(10), "all", appliedPosting},
		{"no date", "applied", "application_receipt", "", "three_months", appliedPosting},
		{"inside the lookback", "applied", "application_receipt", day(10), "three_months", appliedPosting},
		{"before the lookback", "applied", "application_receipt", day(200), "three_months", ""},
		{"an old one with every day counting", "applied", "application_receipt", day(200), "all", appliedPosting},
		{"a job alert", "unknown", "alert", "", "all", ""},
		{"a receipt that names no role", "unknown", "generic_receipt", "", "all", ""},
		{"an unknown outcome", "unknown", "user_confirmation", day(10), "all", ""},
	} {
		u := e.user()
		if _, err := e.st.SaveFilter(e.ctx, u, models.FilterPreset{Name: "Lookback", Active: true, HistoryMode: "warn", HistoryLookback: c.lookback,
			IncludedTitles: []string{}, ExcludedTitleWords: []string{}, Locations: []string{}, RemoteTypes: []string{}, EmploymentTypes: []string{},
			ExcludedIndustries: []string{}, RequiredSkills: []string{}, IncludedTechnologies: []string{}, ExcludedTechnologies: []string{}}); err != nil {
			t.Fatal(err)
		}
		job := e.job(u, "Example Works", e.posting("acme"), "")
		e.imported(u, "Example Works", e.posting("acme"), c.date, c.status, c.kind)
		e.refused(c.name, u, job, c.want)
	}
}

// queued is an approved entry for the job, due at once.
func (e *earlierEnv) queued(u, job string, with ...models.OutboxAnswer) models.OutboxEntry {
	e.Helper()
	entry := e.composed(u, job, with...)
	entry, err := e.st.ApproveOutboxEntry(e.ctx, u, entry.ID, entry.Version)
	if err != nil {
		e.Fatal(err)
	}
	e.exec(`UPDATE application_outbox SET approved_at=approved_at-interval '1 minute' WHERE id=$1`, entry.ID)
	return entry
}

func (e *earlierEnv) composed(u, job string, with ...models.OutboxAnswer) models.OutboxEntry {
	e.Helper()
	e.n++
	cv, err := e.st.SaveCV(e.ctx, u, models.CVDocument{Kind: "base", Filename: "example.pdf", Format: "pdf", Approved: true, Fingerprint: fmt.Sprintf("earlier-%s-%d", e.run, e.n)}, []byte("%PDF-1.4 example"))
	if err != nil {
		e.Fatal(err)
	}
	entry, err := e.st.SaveOutboxEntry(e.ctx, u, models.OutboxEntry{JobID: job, ApplicationID: e.moves(u, job), Status: models.OutboxReady,
		CVDocumentID: cv.ID, Channel: models.ChannelATSForm, ATSProvider: "greenhouse", Form: map[string]any{"board": "fakeco"}, Answers: with})
	if err != nil {
		e.Fatal(err)
	}
	return entry
}

func (e *earlierEnv) claim(u string) OutboxClaim {
	e.Helper()
	claim, ok, err := e.st.ClaimOutboxEntry(e.ctx, 0, false, u)
	if err != nil || !ok {
		e.Fatalf("nothing claimed: %v", err)
	}
	return claim
}

func TestEveryStepToTheEmployerStopsASecondApplicationPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	is := func(what string, err error, want string) {
		t.Helper()
		var refusal OutboxRefusal
		if !errors.As(err, &refusal) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want it refused with %q", what, err, want)
		}
	}

	u := e.user()
	job := e.job(u, "Example Works", e.posting("steps"), "")
	entry := e.composed(u, job)
	application := e.moves(u, job, "applied")
	_, err := e.st.SaveOutboxEntry(e.ctx, u, models.OutboxEntry{JobID: job, Status: models.OutboxReady, Channel: models.ChannelManual})
	is("composing again", err, ownApplication)
	_, err = e.st.ApproveOutboxEntry(e.ctx, u, entry.ID, entry.Version)
	is("approving", err, ownApplication)

	// Approved, then marked as applied by hand before the sender takes it.
	if _, err := e.st.UpdateApplication(e.ctx, u, application, "draft", nil); err != nil {
		t.Fatal(err)
	}
	e.queued(u, job)
	e.moves(u, job, "applied")
	if claim := e.claim(u); !strings.Contains(claim.Refused, ownApplication) || claim.Entry.Status != models.OutboxFailed {
		t.Errorf("claiming: refused with %q and status %s", claim.Refused, claim.Entry.Status)
	}

	// Taken by the sender, then marked as applied before it posts.
	late := e.job(u, "Example Works", e.posting("late"), "")
	e.queued(u, late)
	claim := e.claim(u)
	e.moves(u, late, "applied")
	is("posting", e.st.RecordSubmitAttempt(e.ctx, claim, nil), ownApplication)
	var attempted bool
	if err := e.st.DB.QueryRow(e.ctx, `SELECT submit_attempted_at IS NOT NULL FROM application_outbox WHERE id=$1`, claim.Entry.ID).Scan(&attempted); err != nil || attempted {
		t.Errorf("a refused post was recorded as attempted: %v, %v", attempted, err)
	}
}

func TestTwoListingsOfOnePostingReachTheEmployerOncePostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u := e.user()
	direct := e.job(u, "Example Works", e.posting("twice"), "")
	listed := e.job(u, "Example Works", "https://aggregator.example/j/2", e.posting("twice"))
	e.queued(u, direct)
	e.queued(u, listed)
	claims := []OutboxClaim{e.claim(u), e.claim(u)}
	results := make(chan error, 2)
	for _, claim := range claims {
		go func() { results <- e.st.RecordSubmitAttempt(e.ctx, claim, nil) }()
	}
	posted, stopped := 0, 0
	for range claims {
		var refusal OutboxRefusal
		if err := <-results; err == nil {
			posted++
		} else if errors.As(err, &refusal) && strings.Contains(err.Error(), maybeArrived) {
			stopped++
		} else {
			t.Fatal(err)
		}
	}
	if posted != 1 || stopped != 1 {
		t.Fatalf("%d posted and %d stopped, want one of each", posted, stopped)
	}

	// The first one's result is not known, so the second is not to be
	// finished by hand either; the first one is.
	var attempted string
	if err := e.st.DB.QueryRow(e.ctx, `SELECT id FROM application_outbox WHERE user_id=$1 AND submit_attempted_at IS NOT NULL`, u).Scan(&attempted); err != nil {
		t.Fatal(err)
	}
	for _, claim := range claims {
		if err := e.st.FinishOutboxSend(e.ctx, claim, false, "The employer did not answer."); err != nil {
			t.Fatal(err)
		}
	}
	feed, err := e.st.Notifications(e.ctx, u, "open", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	var waiting []string
	for _, n := range feed.Items {
		if n.Kind == "handed_back" {
			waiting = append(waiting, n.SubjectID)
		}
	}
	if len(waiting) != 1 || waiting[0] != attempted {
		t.Errorf("handed back to finish: %v, want only %s", waiting, attempted)
	}
	entries, err := e.st.OutboxEntries(e.ctx, u, "")
	if err != nil || len(entries) != 2 {
		t.Fatalf("%d entries, %v", len(entries), err)
	}
	for _, listed := range entries {
		one, err := e.st.OutboxEntry(e.ctx, u, listed.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range []models.OutboxEntry{listed, one} {
			if entry.Status != models.OutboxFailed || (entry.ID == attempted) != (entry.EarlierApplication == "") || entry.ID != attempted && !strings.Contains(entry.EarlierApplication, maybeArrived) {
				t.Errorf("entry %s, attempted %v: %s, %q", entry.ID, entry.ID == attempted, entry.Status, entry.EarlierApplication)
			}
		}
	}
	for _, job := range []string{direct, listed} {
		if a, err := e.st.CreateApplication(e.ctx, u, job); err != nil || a.Status != "draft" {
			t.Errorf("a send whose result is not known left the application %q, %v", a.Status, err)
		}
	}
}

// waiting blocks until n sessions wait for a lock that blocker holds.
func (e *earlierEnv) waiting(blocker pgx.Tx, n int) {
	e.Helper()
	var pid, got int
	if err := blocker.QueryRow(e.ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		e.Fatal(err)
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := e.st.DB.QueryRow(e.ctx, `SELECT count(*) FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid))`, pid).Scan(&got); err != nil {
			e.Fatal(err)
		}
		if got == n {
			return
		}
	}
	e.Fatalf("%d sessions wait, want %d", got, n)
}

func TestOneAttemptOfAUserAtATimePostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u := e.user()
	e.queued(u, e.job(u, "Example Works", e.posting("queue"), ""))
	claim := e.claim(u)
	other, err := e.st.DB.Begin(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Rollback(e.ctx)
	if _, err := other.Exec(e.ctx, `SELECT pg_advisory_xact_lock(hashtextextended('submit-attempt:' || $1, 0))`, u); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.st.RecordSubmitAttempt(e.ctx, claim, nil) }()
	e.waiting(other, 1)
	if err := other.Rollback(e.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// An application recorded while the last check waits for another write counts.
func TestAnApplicationRecordedDuringTheLastCheckCountsPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	for name, record := range map[string]func(u, job, posting string){
		"marked": func(u, job, _ string) { e.moves(u, job, "applied") },
		"imported": func(u, _, posting string) {
			e.imported(u, "Example Works", posting, "", "applied", "application_receipt")
		},
	} {
		u := e.user()
		posting := e.posting("during" + name)
		job := e.job(u, "Example Works", posting, "")
		const question = "What is your favourite build tool?"
		banked, err := e.st.SaveAnswer(e.ctx, u, models.AnswerEntry{QuestionKey: "other", QuestionText: question, QuestionNormalized: question,
			Answer: "An invented one.", RoleFamily: "general", Scope: models.AnswerScopeGlobal, Source: "human", Approved: true})
		if err != nil {
			t.Fatal(err)
		}
		e.queued(u, job, models.OutboxAnswer{Field: "q1", Label: question, Type: "text", Answer: banked.Answer, Source: answers.SourceBank, EntryID: banked.ID})
		claim := e.claim(u)
		if claim.Refused != "" {
			t.Fatal(claim.Refused)
		}
		write, err := e.st.DB.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer write.Rollback(e.ctx)
		if _, err := write.Exec(e.ctx, `SELECT 1 FROM answer_bank WHERE id=$1 FOR UPDATE`, banked.ID); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- e.st.RecordSubmitAttempt(e.ctx, claim, nil) }()
		e.waiting(write, 1)
		record(u, job, posting)
		if err := write.Rollback(e.ctx); err != nil {
			t.Fatal(err)
		}
		var refusal OutboxRefusal
		if err := <-done; !errors.As(err, &refusal) || !strings.Contains(err.Error(), "You already applied to this") {
			t.Errorf("%s meanwhile: got %v, want it refused", name, err)
		}
	}
}

// A board's posting shown on the employer's own site is known by its form.
func TestAPostingOnTheEmployersSiteIsKnownByItsFormPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	board := "Site" + e.run
	form := func(id string) map[string]any {
		return map[string]any{"provider": "greenhouse", "board": board, "job_id": id}
	}
	save := func(u, job, id string) error {
		_, err := e.st.SaveOutboxEntry(e.ctx, u, models.OutboxEntry{JobID: job, Status: models.OutboxReady, Channel: models.ChannelATSForm, Form: form(id)})
		return err
	}
	with := func(u, job, id string) string {
		t.Helper()
		got, err := e.st.EarlierApplication(e.ctx, u, job, form(id))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	u := e.user()
	direct := e.job(u, "Example Works", e.posting("site"), "")
	alias := e.job(u, "Example Works", "https://careers.example.test/?gh_jid=1001", "")
	embed := e.job(u, "Example Works", "https://boards.greenhouse.io/embed/job_app?token=1001", "")
	e.moves(u, direct, "applied")
	e.refused("before its form is read", u, alias, "")
	for _, job := range []string{alias, embed} {
		if got := with(u, job, "1001"); !strings.Contains(got, appliedPosting) {
			t.Errorf("with its form: %q", got)
		}
		var refusal OutboxRefusal
		if err := save(u, job, "1001"); !errors.As(err, &refusal) || !strings.Contains(err.Error(), appliedPosting) {
			t.Errorf("saving it with its form: %v", err)
		}
		if got := with(u, job, "1002"); got != "" {
			t.Errorf("another posting of the board: %q", got)
		}
	}

	// The other way round: applied to on the employer's site after JobPilot read its form.
	v := e.user()
	for _, job := range []string{direct, alias} {
		e.matches(v, job)
	}
	if err := save(v, alias, "1001"); err != nil {
		t.Fatal(err)
	}
	e.refused("nothing applied to yet", v, direct, "")
	e.moves(v, alias, "applied")
	e.refused("the board's own listing", v, direct, appliedPosting)
}

// A send that was confirmed is an application like any other: the lookback bounds it.
func TestAConfirmedSendCountsInsideTheLookbackPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u := e.user()
	direct := e.job(u, "Example Works", e.posting("sent"), "")
	listed := e.job(u, "Example Works", "https://aggregator.example/j/3", e.posting("sent"))
	e.queued(u, direct)
	claim := e.claim(u)
	if err := e.st.RecordSubmitAttempt(e.ctx, claim, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishOutboxSend(e.ctx, claim, true, ""); err != nil {
		t.Fatal(err)
	}
	e.refused("sent just now", u, listed, appliedPosting)
	if _, err := e.st.SaveFilter(e.ctx, u, models.FilterPreset{Name: "Lookback", Active: true, HistoryMode: "warn", HistoryLookback: "three_months",
		IncludedTitles: []string{}, ExcludedTitleWords: []string{}, Locations: []string{}, RemoteTypes: []string{}, EmploymentTypes: []string{},
		ExcludedIndustries: []string{}, RequiredSkills: []string{}, IncludedTechnologies: []string{}, ExcludedTechnologies: []string{}}); err != nil {
		t.Fatal(err)
	}
	e.refused("sent just now, three months counting", u, listed, appliedPosting)
	e.exec(`UPDATE application_events SET created_at=now()-interval '200 days' WHERE user_id=$1`, u)
	e.refused("sent just now, its application older", u, listed, appliedPosting)
	e.exec(`UPDATE application_outbox SET sent_at=now()-interval '200 days' WHERE user_id=$1`, u)
	// The lookback counts days in UTC, whatever the session's time zone.
	cutoff := `(SELECT history_cutoff('three_months', NULL, (now() AT TIME ZONE 'UTC')::date))`
	for _, zone := range []string{"America/New_York", "Pacific/Auckland"} {
		for hours, want := range map[int]bool{1: true, 23: true, -1: false} {
			tx, err := e.st.DB.Begin(e.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(e.ctx)
			var counts bool
			if _, err = tx.Exec(e.ctx, `SELECT set_config('TimeZone',$1,true)`, zone); err == nil {
				_, err = tx.Exec(e.ctx, `UPDATE application_outbox SET sent_at=(`+cutoff+`::timestamp+make_interval(hours => $2)) AT TIME ZONE 'UTC' WHERE user_id=$1`, u, hours)
			}
			if err == nil {
				err = tx.QueryRow(e.ctx, `SELECT EXISTS (SELECT 1 FROM earlier_application($1,$2))`, u, listed).Scan(&counts)
			}
			if err != nil || counts != want {
				t.Errorf("%s, sent %d hours from the first day: counts %v, want %v: %v", zone, hours, counts, want, err)
			}
			_ = tx.Rollback(e.ctx)
		}
	}
	e.refused("sent long ago, three months counting", u, listed, "")
	e.refused("the job itself, however long ago", u, direct, ownApplication)
}

// What the user later says of the application does not undo a confirmed send.
func TestAConfirmedSendOutlivesItsApplicationsStatusPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	for name, c := range map[string]struct{ before, after string }{
		"moved back to draft":            {after: "draft"},
		"withdrawn while it was sending": {before: "withdrawn"},
	} {
		u := e.user()
		posting := e.posting("kept" + strings.Fields(name)[0])
		direct := e.job(u, "Example Works", posting, "")
		listed := e.job(u, "Example Works", "https://aggregator.example/j/kept", posting)
		e.queued(u, direct)
		claim := e.claim(u)
		if err := e.st.RecordSubmitAttempt(e.ctx, claim, nil); err != nil {
			t.Fatal(err)
		}
		if c.before != "" {
			e.moves(u, direct, c.before)
		}
		if err := e.st.FinishOutboxSend(e.ctx, claim, true, ""); err != nil {
			t.Fatal(err)
		}
		if c.after != "" {
			e.moves(u, direct, c.after)
		}
		e.refused(name, u, listed, appliedPosting)
	}
}

// Preparing an entry again after an unconfirmed send replaces its form, not the posting that send went to.
func TestAnAttemptKeepsThePostingItWentToPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u := e.user()
	board := "Kept" + e.run
	direct := e.job(u, "Example Works", "https://boards.greenhouse.io/"+board+"/jobs/1001", "")
	alias := e.job(u, "Example Works", "https://careers.example.test/?gh_jid=1001", "")
	entry := e.composed(u, alias)
	e.exec(`UPDATE application_outbox SET form=jsonb_build_object('provider','greenhouse','board',$2::text,'job_id','1001') WHERE id=$1`, entry.ID, board)
	if _, err := e.st.ApproveOutboxEntry(e.ctx, u, entry.ID, entry.Version); err != nil {
		t.Fatal(err)
	}
	claim := e.claim(u)
	if err := e.st.RecordSubmitAttempt(e.ctx, claim, nil); err != nil {
		t.Fatal(err)
	}
	if err := e.st.FinishOutboxSend(e.ctx, claim, false, "No answer."); err != nil {
		t.Fatal(err)
	}
	e.refused("right after", u, direct, maybeArrived)
	if _, err := e.st.SaveOutboxEntry(e.ctx, u, models.OutboxEntry{JobID: alias, Status: models.OutboxNeedsReview, Channel: models.ChannelManual}); err != nil {
		t.Fatal(err)
	}
	e.refused("prepared again without its form", u, direct, maybeArrived)
}

func TestTheAddressesThatNameAPostingPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	for address, want := range map[string]string{
		"https://boards.greenhouse.io/Acme/jobs/12":                                    "greenhouse:acme/jobs/12",
		"https://job-boards.eu.greenhouse.io/acme/jobs/12?gh_src=x":                    "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?for=Acme&token=12":                 "greenhouse:acme/jobs/12",
		"https://boards.eu.greenhouse.io/embed/job_app?token=12&for=acme#a":            "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?for=acme&token=1%32":               "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?for=ac%6De&token=12":               "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?for=acme&token=1x&token=12":        "",
		"https://boards.greenhouse.io/embed/job_app?for=acme&token=12&token=1":         "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?x=1#&for=acme&token=12":            "",
		"https://boards.greenhouse.io/embed/job_app?for=acme&%74oken=12&token=1":       "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?x=a?token=1&for=acme&token=12":     "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?token&for=acme&token=12":           "",
		"https://boards.greenhouse.io/embed/job_app?for=acme&%74oken=1;src=x&token=12": "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?for=acme&token=1%zz&token=12":      "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?for=acme&token=1%2":                "",
		"https://boards.greenhouse.io/embed/job_app?for=a+b&token=12":                  "greenhouse:a b/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?for=acme&my%74oken=1&token=12":     "greenhouse:acme/jobs/12",
		"https://boards.greenhouse.io/embed/job_app?for=a%2Fb&token=12":                "",
		"https://boards.greenhouse.io/embed/job_app?token=12":                          "",
		"https://boards.greenhouse.io/embed/job_board?for=acme":                        "",
		"https://greenhouse.io.example.test/acme/jobs/12":                              "",
		"https://jobs.lever.co/acme/1-2":                                               "lever:acme/1-2",
		"https://boards.greenhouse.io/acme/jobs/123%3Fgh_src=x":                        "greenhouse:acme/jobs/123",
		"https://boards.greenhouse.io/acme/jobs/123%23apply":                           "greenhouse:acme/jobs/123",
		"https://boards.greenhouse.io/ac%3Fme/jobs/123":                                "greenhouse:ac?me/jobs/123",
		"https://jobs.lever.co//acme/%2F1-2":                                           "lever:acme/1-2",
		"https://ana@jobs.lever.co/acme/1-2":                                           "lever:acme/1-2",
		"https://acme.recruitee.com/en/o/engineer":                                     "recruitee:acme.recruitee.com/o/engineer",
		"https://ana@acme.recruitee.com/o/engineer":                                    "recruitee:acme.recruitee.com/o/engineer",
		"https://ana@acme.recruitee.com/o/%65ngineer":                                  "recruitee:acme.recruitee.com/o/engineer",
		"https://acme.recruitee.com/o/caf%C3%A9":                                       "recruitee:acme.recruitee.com/o/café",
		"https://acme.recruitee.com/o/caf%c3%a9-%E2%82%AC-%F0%9F%98%80":                "recruitee:acme.recruitee.com/o/café-€-😀",
		"https://acme.recruitee.com/o/caf%25C3%25A9":                                   "recruitee:acme.recruitee.com/o/caf%c3%a9",
		"https://acme.recruitee.com/o/caf%C3%28":                                       "recruitee:acme.recruitee.com/o/caf%c3(",
		"https://acme.recruitee.com/o/%C0%AF%ED%A0%80%F4%90%80%80%A9":                  "recruitee:acme.recruitee.com/o/%c0%af%ed%a0%80%f4%90%80%80%a9",
		"": "",
	} {
		var got string
		if err := e.st.DB.QueryRow(e.ctx, `SELECT exact_posting_key($1)`, address).Scan(&got); err != nil || got != want {
			t.Errorf("%q names %q, want %q: %v", address, got, want, err)
		}
	}
	u := e.user()
	name := strings.Split(e.posting("embedded"), "/")[3]
	e.imported(u, "Example Works", "https://boards.greenhouse.io/embed/job_app?for="+name+"&token=1001", "", "applied", "application_receipt")
	e.refused("imported by its embedded form", u, e.job(u, "Example Works", e.posting("embedded"), ""), appliedPosting)
	e.refused("another posting of that board", u, e.job(u, "Example Works", strings.Replace(e.posting("embedded"), "1001", "1002", 1), ""), "")

	encoded := e.user()
	e.imported(encoded, "Example Works", "https://boards.greenhouse.io/embed/job_app?for="+name+"&token=%31001", "", "applied", "application_receipt")
	e.refused("imported by an encoded address", encoded, e.job(encoded, "Example Works", e.posting("embedded"), ""), appliedPosting)
	e.refused("the posting its undecoded digits name", encoded, e.job(encoded, "Example Works", strings.Replace(e.posting("embedded"), "1001", "31001", 1), ""), "")

	for mark, form := range map[string]string{"question mark": "%3Fgh_src=x", "hash": "%23apply"} {
		u := e.user()
		e.imported(u, "Example Works", e.posting("embedded")+form, "", "applied", "application_receipt")
		e.refused("imported by an address with an encoded "+mark, u, e.job(u, "Example Works", e.posting("embedded"), ""), appliedPosting)
	}

	for _, applied := range []string{"o/engineer", "o/%65ngineer"} {
		u, site := e.user(), "https://ana@"+strings.ToLower(name)+".recruitee.com/"
		e.moves(u, e.job(u, "Example Works", site+applied, ""), "applied")
		for _, other := range []string{"o/engineer", "o/%65ngineer"} {
			e.refused("applied to at "+applied+", listed at "+other, u, e.job(u, "Example Works", site+other, ""), appliedPosting)
		}
	}

	for _, applied := range []string{"o/café", "o/caf%C3%A9"} {
		u, site := e.user(), "https://"+strings.ToLower(name)+".recruitee.com/"
		e.moves(u, e.job(u, "Example Works", site+applied, ""), "applied")
		for _, other := range []string{"o/café", "o/caf%C3%A9", "o/caf%c3%a9"} {
			e.refused("applied to at "+applied+", listed at "+other, u, e.job(u, "Example Works", site+other, ""), appliedPosting)
		}
		for _, other := range []string{"o/caf%C3%A8", "o/cafe", "o/caf%25C3%25A9"} {
			e.refused("another posting, "+other, u, e.job(u, "Example Works", site+other, ""), "")
		}
	}

	broken := e.user()
	e.imported(broken, "Example Works", "https://boards.greenhouse.io/embed/job_app?for="+name+"&token=1002%zz&token=1001", "", "applied", "application_receipt")
	e.refused("imported by an address with a broken pair", broken, e.job(broken, "Example Works", e.posting("embedded"), ""), appliedPosting)
	e.refused("the posting its broken pair names", broken, e.job(broken, "Example Works", strings.Replace(e.posting("embedded"), "1001", "1002", 1), ""), "")
}

// The posting an embedded form's address names here is the one whose form is read and sent.
func TestAnEmbeddedAddressNamesThePostingItsFormIsReadFromPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	names, values := []string{"for", "token", "f%6fr", "%74oken", "my%74oken", "to+ken", "x", ""}, []string{"acme", "Ac%6De", "a+b", "12", "1%32", "1;2", "1%", "1%zz", "a?token=1", "a=b", ""}
	addresses, want := []string{}, []string{}
	pick := rand.New(rand.NewPCG(1, 2))
	for len(addresses) < 3000 {
		pairs := []string{"for=acme", "token=7"}
		for range 1 + pick.IntN(3) {
			pair := names[pick.IntN(len(names))]
			if pick.IntN(8) > 0 {
				pair += "=" + values[pick.IntN(len(values))]
			}
			pairs = append(pairs, pair)
		}
		pick.Shuffle(len(pairs), func(i, j int) { pairs[i], pairs[j] = pairs[j], pairs[i] })
		address := "https://boards.greenhouse.io/embed/job_app?" + strings.Join(pairs, "&")
		posting := ""
		if _, board, id, ok := ats.Detect(address); ok && !strings.Contains(board, "/") && strings.Trim(id, "0123456789") == "" {
			posting = "greenhouse:" + strings.ToLower(board) + "/jobs/" + id
		}
		addresses, want = append(addresses, address), append(want, posting)
	}
	rows, err := e.st.DB.Query(e.ctx, `SELECT exact_posting_key(a) FROM unnest($1::text[]) WITH ORDINALITY x(a,n) ORDER BY n`, addresses)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(got) != len(want) {
		t.Fatalf("%d of %d: %v", len(got), len(want), err)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%q names %q, and its form is read from %q", addresses[i], got[i], want[i])
		}
	}
}

// A repost can change a job's address after its form was approved; the send goes where the form does.
func TestAnAttemptIsRecordedWhereItsFormWentPostgres(t *testing.T) {
	e := earlierEnvOn(t, accountStore(t))
	board := "Moved" + e.run
	address := func(id string) string { return "https://boards.greenhouse.io/" + board + "/jobs/" + id }
	for _, c := range []struct{ before, sent bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		u := e.user()
		moved := e.job(u, "Example Works", address("1001"), "")
		same, repost := e.job(u, "Example Works", address("1001"), ""), e.job(u, "Example Works", address("1002"), "")
		entry := e.composed(u, moved)
		e.exec(`UPDATE application_outbox SET form=jsonb_build_object('provider','greenhouse','board',$2::text,'job_id','1001') WHERE id=$1`, entry.ID, board)
		if _, err := e.st.ApproveOutboxEntry(e.ctx, u, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		posted := time.Now()
		if err := e.st.AttachRepost(e.ctx, moved, "moved-"+u, "1002", models.JobInput{ApplyURL: address("1002"), PostedAt: &posted}, nil); err != nil {
			t.Fatal(err)
		}
		claim := e.claim(u)
		if err := e.st.RecordSubmitAttempt(e.ctx, claim, nil); err != nil {
			t.Fatal(err)
		}
		later := posted.Add(time.Hour)
		third := e.job(u, "Example Works", address("1003"), "")
		want, answer := maybeArrived, "No answer."
		if c.sent {
			want, answer = appliedPosting, ""
		}
		if err := e.st.FinishOutboxSend(e.ctx, claim, c.sent, answer); err != nil {
			t.Fatal(err)
		}
		if err := e.st.AttachRepost(e.ctx, moved, "moved-again-"+u, "1003", models.JobInput{ApplyURL: address("1003"), PostedAt: &later}, nil); err != nil {
			t.Fatal(err)
		}
		e.refused("the second repost, which nothing was sent to", u, third, "")
		if c.before {
			// As a database from before the migration, filled in by it.
			e.exec(`UPDATE application_outbox SET attempted_posting='' WHERE user_id=$1`, u)
			e.migrate()
		}
		e.refused("the posting the form names", u, same, want)
		e.refused("the repost, which nothing was sent to", u, repost, "")
	}
}

// An entry stopped because its form's posting was applied to elsewhere is not handed back, though its job's address
// has moved on to a repost.
func TestAStoppedEntryOfAMovedJobIsNotHandedBackPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u, board := e.user(), "Stopped"+e.run
	address := func(id string) string { return "https://boards.greenhouse.io/" + board + "/jobs/" + id }
	moved, same := e.job(u, "Example Works", address("1001"), ""), e.job(u, "Example Works", address("1001"), "")
	entry := e.composed(u, moved)
	e.exec(`UPDATE application_outbox SET form=jsonb_build_object('provider','greenhouse','board',$2::text,'job_id','1001') WHERE id=$1`, entry.ID, board)
	if _, err := e.st.ApproveOutboxEntry(e.ctx, u, entry.ID, entry.Version); err != nil {
		t.Fatal(err)
	}
	posted := time.Now()
	if err := e.st.AttachRepost(e.ctx, moved, "stopped-"+u, "1002", models.JobInput{ApplyURL: address("1002"), PostedAt: &posted}, nil); err != nil {
		t.Fatal(err)
	}
	e.moves(u, same, "applied")
	if claim := e.claim(u); !strings.Contains(claim.Refused, appliedPosting) {
		t.Fatalf("the claim was refused with %q", claim.Refused)
	}
	stopped, err := e.st.OutboxEntry(e.ctx, u, entry.ID)
	if err != nil || stopped.Status != models.OutboxFailed || !strings.Contains(stopped.EarlierApplication, appliedPosting) {
		t.Errorf("the stopped entry is %s with %q, %v", stopped.Status, stopped.EarlierApplication, err)
	}
	feed, err := e.st.Notifications(e.ctx, u, "open", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range feed.Items {
		if n.Kind == "handed_back" {
			t.Errorf("it is handed back to finish: %+v", n)
		}
	}
}

// migrate runs the migration again. It locks whole tables, so only on a database
// of the test's own.
func (e *earlierEnv) migrate() {
	e.Helper()
	migration, err := os.ReadFile("../../../../migrations/053_earlier_application.sql")
	if err != nil {
		e.Fatal(err)
	}
	e.exec(string(migration))
}

// What an application was made to is what the job led to when it was made: not
// when a draft was withdrawn, and not where an earlier attempt went.
func TestTheAppliedPostingIsFromWhenItWasAppliedPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u := e.user()
	board := "When" + e.run
	at := func(id string) string { return "https://boards.greenhouse.io/" + board + "/jobs/" + id }
	posted := time.Now()
	move := func(job, to string) {
		t.Helper()
		posted = posted.Add(time.Hour)
		if err := e.st.AttachRepost(e.ctx, job, fmt.Sprintf("when-%s-%s", job, to), "", models.JobInput{ApplyURL: to, PostedAt: &posted}, nil); err != nil {
			t.Fatal(err)
		}
	}
	first, second := e.job(u, "Example Works", at("1"), ""), e.job(u, "Example Works", at("2"), "")

	withdrawn := e.job(u, "Example Works", at("1"), "")
	e.moves(u, withdrawn, "withdrawn")
	move(withdrawn, at("2"))
	e.moves(u, withdrawn, "applied", "withdrawn")
	move(withdrawn, at("3"))
	e.refused("where a draft was withdrawn", u, first, "")
	e.refused("where it was applied to", u, second, "already applied")

	// A post that may have arrived at 11, then a form of 12 filled in by hand.
	eleven, twelve := e.job(u, "Example Works", at("11"), ""), e.job(u, "Example Works", at("12"), "")
	job := e.job(u, "Example Works", "https://careers.example.test/when/"+e.run, "")
	entry := e.composed(u, job)
	e.exec(`UPDATE application_outbox SET status='failed', submit_attempted_at=now(), attempted_posting='greenhouse:'||lower($2)||'/jobs/11',
		form=jsonb_build_object('provider','greenhouse','board',$2::text,'job_id','12') WHERE id=$1`, entry.ID, board)
	e.moves(u, job, "applied")
	e.refused("the posting that may have an application", u, eleven, maybeArrived)
	e.refused("the one applied to by hand", u, twelve, "already applied")
	move(job, at("13"))
	e.refused("the posting that may have an application, once moved", u, eleven, maybeArrived)
	e.refused("the one applied to by hand, once moved", u, twelve, "already applied")

	// Nor does the attempt make it an application once its form names no posting.
	unnamed := e.job(u, "Example Works", "https://careers.example.test/unnamed/"+e.run, "")
	entry = e.composed(u, unnamed)
	e.exec(`UPDATE application_outbox SET status='failed', submit_attempted_at=now(), attempted_posting='greenhouse:'||lower($2)||'/jobs/14', form='{}' WHERE id=$1`, entry.ID, board)
	e.moves(u, unnamed, "applied")
	e.refused("where only an attempt went", u, e.job(u, "Example Works", at("14"), ""), maybeArrived)

	// An application handed back and finished on the page the job leads to by then.
	handed, reposted := e.job(u, "Example Works", at("21"), ""), e.job(u, "Example Works", at("22"), "")
	job = e.job(u, "Example Works", at("21"), "")
	entry = e.composed(u, job)
	e.exec(`UPDATE application_outbox SET status='failed', form=jsonb_build_object('provider','greenhouse','board',$2::text,'job_id','21') WHERE id=$1`, entry.ID, board)
	move(job, at("22"))
	e.moves(u, job, "applied")
	move(job, at("23"))
	e.refused("the posting the form was prepared for", u, handed, "")
	e.refused("the one its page led to", u, reposted, "already applied")

	// Saving a note says nothing about where it was applied.
	between := e.job(u, "Example Works", at("31"), "")
	job = e.job(u, "Example Works", "https://careers.example.test/noted/"+e.run, "")
	id := e.moves(u, job, "applied")
	move(job, at("31"))
	note := "Called them."
	if _, err := e.st.UpdateApplication(e.ctx, u, id, "", &note); err != nil {
		t.Fatal(err)
	}
	move(job, at("32"))
	e.refused("a posting the job led to only between two reposts", u, between, "")
}

// An application from before the column may have gone to its form's posting or
// to the one the job leads to now, whichever board that is on.
func TestAnOlderApplicationCountsForItsFormTooPostgres(t *testing.T) {
	e := earlierEnvOn(t, accountStore(t))
	u := e.user()
	at := func(n int) string {
		return fmt.Sprintf("https://jobs.ashbyhq.com/older%s/00000000-0000-4000-8000-%012d", e.run, n)
	}
	first, second, third := e.job(u, "Example Works", at(1), ""), e.job(u, "Example Works", at(2), ""), e.job(u, "Example Works", at(3), "")
	job := e.job(u, "Example Works", at(2), "")
	entry := e.composed(u, job)
	e.exec(`UPDATE application_outbox SET form=jsonb_build_object('provider','ashby','board','older','job_id','1','apply_url',$2::text) WHERE id=$1`, entry.ID, at(1))
	e.moves(u, job, "applied")
	e.exec(`UPDATE applications SET applied_postings='{}' WHERE user_id=$1`, u)
	e.migrate()
	posted := time.Now()
	if err := e.st.AttachRepost(e.ctx, job, "older-moved-"+u, "", models.JobInput{ApplyURL: at(4), PostedAt: &posted}, nil); err != nil {
		t.Fatal(err)
	}
	e.refused("the posting of its form", u, first, "already applied")
	e.refused("the posting its job led to", u, second, "already applied")
	e.refused("another", u, third, "")
}

// An address names the posting its form is read from, however it is written.
func TestAnAddressNamesThePostingTheReaderFindsPostgres(t *testing.T) {
	e := newEarlierEnv(t)
	hosts := []string{"boards.greenhouse.io", "Job-Boards.eu.greenhouse.io", "jobs.lever.co", "jobs.ashbyhq.com", "jobs.smartrecruiters.com", "acme.recruitee.com", "ana@acme.recruitee.com", "ana:x@jobs.lever.co", "careers.example.test", "boards.greenhouse.io.example.test"}
	pieces := []string{"/", "/acme", "/Ac%6De", "/a%2Fb", "/a%3Fb", "/a%23b", "/", "/%2F", "/12%3Fgh_src=x", "/12%23a", "/en", "/a+b", "/a%2Bb", "/jobs", "/%6Aobs", "/12", "/1%32", "/12%33", "/12-engineer", "/o", "/o/engineer", "/o/engineer", "/o/caf%C3%A9", "/o/café", "/%E2%82%AC", "/embed/job_app", "/embed%2Fjob_app", "/9f%2e", "/1%", "/%zz"}
	queries := []string{"", "?gh_jid=5", "#a/jobs/9", "?for=acme&token=7", "?for=acme&token=%37", "?u=https://boards.greenhouse.io/other/jobs/3"}
	addresses, want := []string{}, []string{}
	pick := rand.New(rand.NewPCG(3, 4))
	digits := regexp.MustCompile(`^[0-9]+`)
	for len(addresses) < 6000 {
		path := ""
		for range 1 + pick.IntN(4) {
			path += pieces[pick.IntN(len(pieces))]
		}
		address := []string{"https://", "http://", "HTTPS://", " https://"}[pick.IntN(4)] + hosts[pick.IntN(len(hosts))] + path + queries[pick.IntN(len(queries))]
		posting := ""
		if provider, board, id, ok := ats.Detect(address); ok {
			board, id = strings.ToLower(board), strings.ToLower(id)
			switch provider {
			case ats.ProviderGreenhouse:
				posting = provider + ":" + board + "/jobs/" + id
			case ats.ProviderSmartRecruiters:
				if id = digits.FindString(id); id != "" {
					posting = provider + ":" + board + "/" + id
				}
			case ats.ProviderRecruitee:
				posting = provider + ":" + board + ".recruitee.com/o/" + id
			default:
				posting = provider + ":" + board + "/" + id
			}
		}
		addresses, want = append(addresses, address), append(want, posting)
	}
	rows, err := e.st.DB.Query(e.ctx, `SELECT exact_posting_key(a) FROM unnest($1::text[]) WITH ORDINALITY x(a,n) ORDER BY n`, addresses)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(got) != len(want) {
		t.Fatalf("%d of %d: %v", len(got), len(want), err)
	}
	named, wrong := map[string]int{}, 0
	for i := range got {
		provider, _, _ := strings.Cut(want[i], ":")
		named[provider]++
		// A page below an offer's own is still about that offer, though it holds no form.
		if want[i] == "" && strings.HasPrefix(got[i], "recruitee:acme.recruitee.com/o/") {
			continue
		}
		if got[i] != want[i] && wrong < 10 {
			wrong++
			t.Errorf("%q names %q, and its form is read from %q", addresses[i], got[i], want[i])
		}
	}
	for _, provider := range []string{ats.ProviderGreenhouse, ats.ProviderLever, ats.ProviderAshby, ats.ProviderSmartRecruiters, ats.ProviderRecruitee} {
		if named[provider] < 20 {
			t.Errorf("only %d addresses of %s", named[provider], provider)
		}
	}
}

// Preparing by itself changes only a draft the user has not moved meanwhile.
func TestMarkPreparedLeavesTheUsersChangePostgres(t *testing.T) {
	e := newEarlierEnv(t)
	u := e.user()
	for _, c := range []struct {
		moved, elsewhere string
		prepared         bool
	}{{"", "", true}, {"applied", "", false}, {"withdrawn", "", false}, {"ready", "", false}, {"", "applied", false}} {
		posting := e.posting(fmt.Sprint("prepared", c.moved, c.elsewhere))
		job, other := e.job(u, "Example Works", posting, ""), e.job(u, "Example Works", posting, "")
		id := e.moves(u, job)
		if c.moved != "" {
			note := "Changed by the user."
			if _, err := e.st.UpdateApplication(e.ctx, u, id, c.moved, &note); err != nil {
				t.Fatal(err)
			}
		}
		if c.elsewhere != "" {
			e.moves(u, other, c.elsewhere)
		}
		recorded := func() (n int) {
			t.Helper()
			if err := e.st.DB.QueryRow(e.ctx, `SELECT count(*) FROM application_events WHERE application_id=$1 AND user_id=$2 AND event_type='status_changed' AND from_status='draft' AND to_status='ready'`, id, u).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		before := recorded()
		if done, err := e.st.MarkPrepared(e.ctx, u, id, "Prepared."); err != nil || done != c.prepared {
			t.Errorf("%+v: prepared %t, %v", c, done, err)
		}
		if added := recorded() - before; (added == 1) != c.prepared || added > 1 {
			t.Errorf("%+v: %d steps recorded", c, added)
		}
		out, _ := exportOf(t, e.st, u)
		exported := 0
		for _, x := range out.Data["application_events"] {
			if x["application_id"] == id && x["from_status"] == "draft" && x["to_status"] == "ready" {
				exported++
			}
		}
		if exported != recorded() {
			t.Errorf("%+v: the export has %d such steps, want %d", c, exported, recorded())
		}
		a, err := e.st.Application(e.ctx, u, id)
		if err != nil {
			t.Fatal(err)
		}
		want := "draft "
		switch {
		case c.prepared:
			want = "ready Prepared."
		case c.moved != "":
			want = c.moved + " Changed by the user."
		}
		if got := a.Status + " " + a.Notes; got != want {
			t.Errorf("%+v: %q, want %q", c, got, want)
		}
	}
}

// An application marked by hand counts for the posting it was made to, however often the job follows a repost.
func TestAnApplicationByHandOutlivesARepostPostgres(t *testing.T) {
	e := earlierEnvOn(t, accountStore(t))
	board := "Byhand" + e.run
	for name, c := range map[string]struct {
		first, form string
		before      bool
	}{
		"named by its address":                     {e.posting("first"), "", false},
		"named by the form on the employer's site": {"https://careers.example.test/" + e.run, "1001", false},
		"applied to before the migration":          {"https://careers.example.test/" + e.run, "1001", true},
	} {
		u := e.user()
		first := "https://boards.greenhouse.io/" + board + "/jobs/1001"
		if c.form == "" {
			first = c.first
		}
		second, third := e.posting("second"), e.posting("third")
		made := e.job(u, "Example Works", c.first, "")
		if c.form != "" {
			entry := e.composed(u, made)
			e.exec(`UPDATE application_outbox SET form=jsonb_build_object('provider','greenhouse','board',$2::text,'job_id',$3::text) WHERE id=$1`, entry.ID, board, c.form)
		}
		listed := map[string]string{}
		for at, posting := range map[string]string{"first": first, "third": third, "second": second} {
			listed[at] = e.job(u, "Example Works", "https://jobs.example.test/"+e.run+at, posting)
		}
		e.moves(u, made, "ready", "applied")
		day := time.Now().UTC().Truncate(time.Hour)
		for i, at := range []string{second, third, second, third} {
			posted := day.Add(time.Duration(i) * time.Hour)
			if err := e.st.AttachRepost(e.ctx, made, fmt.Sprintf("earlier-repost-%s-%s", u, at), "", models.JobInput{ApplyURL: at, PostedAt: &posted}, nil); err != nil {
				t.Fatal(err)
			}
		}
		if c.before {
			e.exec(`UPDATE applications SET applied_postings='{}' WHERE user_id=$1`, u)
			e.migrate()
		}
		e.refused(name+": the posting applied to", u, listed["first"], "already applied")
		e.refused(name+": the one the job leads to now", u, listed["third"], "already applied")
		e.refused(name+": one it left again", u, listed["second"], "")
		other := e.user()
		e.matches(other, listed["first"])
		e.refused(name+": somebody who did not apply", other, listed["first"], "")

		// Not made after all, it counts for none of them.
		e.moves(u, made, "draft")
		e.refused(name+": moved back to draft", u, listed["first"], "")
	}
}
