package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

// notifyEnv is a migrated database, named by JOBPILOT_TEST_DATABASE_URL, with
// helpers that read the notification rows as stored, so a test sees what the
// triggers wrote and nothing a reader adds.
type notifyEnv struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	st   *Store
	tag  string
	run  string
}

func newNotifyEnv(t *testing.T, tag string) *notifyEnv {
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
	e := &notifyEnv{t: t, ctx: ctx, pool: pool, st: New(pool), tag: tag, run: time.Now().Format("20060102150405.000000")}
	// Registered before any account, so it runs after their jobs are gone.
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM companies WHERE name=$1`, e.company()); err != nil {
			t.Errorf("could not remove the test's company: %v", err)
		}
	})
	return e
}

// company is the one employer every job of the test belongs to.
func (e *notifyEnv) company() string { return "Trigger Test " + e.tag + " " + e.run }

// user creates an account that is removed, with everything it owns, when the
// test ends.
func (e *notifyEnv) user(name string) models.User {
	e.t.Helper()
	u, err := e.st.CreateUser(e.ctx, e.tag+"-"+name+"-"+e.run+"@example.test", "not a real hash")
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		if _, err := e.pool.Exec(e.ctx, `DELETE FROM users WHERE id=$1`, u.ID); err != nil {
			e.t.Errorf("could not remove the test's account: %v", err)
		}
	})
	return u
}

func (e *notifyEnv) job(owner models.User, name string) models.Job {
	e.t.Helper()
	job, err := e.st.CreateDiscoveredJob(e.ctx, owner.ID, "", "", "", "", e.tag+"-"+name+"-"+e.run, models.JobInput{
		Title: "Backend Engineer", Company: e.company(), Description: "Build services.",
		ApplyURL: "https://example.test/" + e.tag + "-" + name + "-" + e.run,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return job
}

func (e *notifyEnv) cv(u models.User, kind, name string, approved bool) models.CVDocument {
	e.t.Helper()
	doc, err := e.st.SaveCV(e.ctx, u.ID, models.CVDocument{
		Kind: kind, Label: name, Filename: name + ".pdf", Format: "pdf", Approved: approved, Fingerprint: e.tag + "-" + name + "-" + e.run,
		Parsed: map[string]any{"tailored": map[string]any{"summary": "", "skills": []string{}, "experiences": []any{}}},
	}, []byte("%PDF-1.4 test"))
	if err != nil {
		e.t.Fatal(err)
	}
	return doc
}

func (e *notifyEnv) answer(u models.User, question string, approved bool) models.AnswerEntry {
	e.t.Helper()
	entry, err := e.st.SaveAnswer(e.ctx, u.ID, models.AnswerEntry{
		QuestionKey: "motivation", QuestionText: question, QuestionNormalized: strings.ToLower(question) + " " + e.run,
		Answer: "I like building reliable services.", RoleFamily: "backend", Source: "ai", Approved: approved,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return entry
}

// compose queues or prepares again the user's entry for a job, as the compose
// handler would: ready when nothing blocks it.
func (e *notifyEnv) compose(u models.User, job models.Job, cvID string, blockers ...string) models.OutboxEntry {
	e.t.Helper()
	status := models.OutboxReady
	if len(blockers) > 0 {
		status = models.OutboxNeedsReview
	}
	entry, err := e.st.SaveOutboxEntry(e.ctx, u.ID, models.OutboxEntry{
		JobID: job.ID, Status: status, Channel: models.ChannelATSForm, CVDocumentID: cvID, Blockers: blockers,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return entry
}

func (e *notifyEnv) approve(u models.User, entryID string) {
	e.t.Helper()
	current, err := e.st.OutboxEntry(e.ctx, u.ID, entryID)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.st.ApproveOutboxEntry(e.ctx, u.ID, entryID, current.Version); err != nil {
		e.t.Fatalf("approval refused: %v", err)
	}
}

// rows returns every notification the user has for one thing. Callers do not
// rely on the order: rows of one thing differ by whether they are resolved.
func (e *notifyEnv) rows(userID, kind, subject string) []models.Notification {
	e.t.Helper()
	rows, err := e.pool.Query(e.ctx, `SELECT `+notificationColumns+` FROM notifications WHERE user_id=$1 AND kind=$2 AND subject_id=$3`, userID, kind, subject)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []models.Notification
	for rows.Next() {
		n, err := scanNotification(rows)
		if err != nil {
			e.t.Fatal(err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// waiting is the open row of a thing; the test fails when it has none.
func (e *notifyEnv) waiting(userID, kind, subject string) models.Notification {
	e.t.Helper()
	all := e.rows(userID, kind, subject)
	for _, n := range all {
		if n.ResolvedAt == nil {
			return n
		}
	}
	e.t.Fatalf("expected an open %s notification for %s, got %+v", kind, subject, all)
	return models.Notification{}
}

// resolved is how many resolved rows a thing left; the test fails when the
// thing still has an open one.
func (e *notifyEnv) resolved(userID, kind, subject string) int {
	e.t.Helper()
	all := e.rows(userID, kind, subject)
	for _, n := range all {
		if n.ResolvedAt == nil {
			e.t.Fatalf("expected no open %s notification for %s, got %+v", kind, subject, n)
		}
	}
	return len(all)
}

type rowQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// notificationSnapshot is the selected notifications exactly as stored, one
// line each, for comparing a list before and after something that must not
// change it. where is empty or a condition on $1.
func notificationSnapshot(t *testing.T, ctx context.Context, q rowQuerier, where string, args ...any) []string {
	t.Helper()
	query := `SELECT concat_ws('|', id, user_id, kind, subject_id, title, detail, created_at, updated_at, COALESCE(resolved_at::text,'open')) FROM notifications`
	if where != "" {
		query += ` WHERE ` + where
	}
	rows, err := q.Query(ctx, query+` ORDER BY id`, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func openLines(snapshot []string) int {
	n := 0
	for _, line := range snapshot {
		if strings.HasSuffix(line, "|open") {
			n++
		}
	}
	return n
}

// Saving an answer again moves its notification only when the save changes
// whether the answer waits: the same row while it stays unapproved, resolved
// when saved approved, and a new row when the approval is withdrawn.
func TestNotificationAnswerUpsertPostgres(t *testing.T) {
	e := newNotifyEnv(t, "answer-upsert")
	ana := e.user("ana")
	entry := models.AnswerEntry{
		QuestionKey: "motivation", QuestionText: "Why this role?", QuestionNormalized: "why this role " + e.run,
		Answer: "I like building reliable services.", RoleFamily: "backend", Source: "ai",
	}
	save := func() models.AnswerEntry {
		t.Helper()
		saved, err := e.st.SaveAnswer(e.ctx, ana.ID, entry)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	id := save().ID
	first := e.waiting(ana.ID, NotificationAnswer, id)

	// The same wording, still unapproved: the row is left as it is.
	if again := save(); again.ID != id {
		t.Fatalf("a second save must keep the answer's row, got %s and %s", id, again.ID)
	}
	if same := e.waiting(ana.ID, NotificationAnswer, id); same.ID != first.ID || !same.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf("an unchanged answer must not touch its notification: %+v then %+v", first, same)
	}

	// Other wording, still unapproved: the same row shows it.
	entry.Answer = "I enjoy careful backend work."
	save()
	if edited := e.waiting(ana.ID, NotificationAnswer, id); edited.ID != first.ID || edited.Detail["answer"] != entry.Answer {
		t.Fatalf("an edited draft keeps its row and shows the new wording: %+v", edited)
	}

	// Saved as approved: it stops waiting.
	entry.Approved = true
	save()
	if n := e.resolved(ana.ID, NotificationAnswer, id); n != 1 {
		t.Fatalf("an answer saved approved leaves one resolved row, got %d", n)
	}
	// Saved approved again, drafted again in the same words, and drafted in
	// other words (refused): the approval stands, so nothing opens.
	save()
	draft := entry
	draft.Approved = false
	if _, err := e.st.SaveDraftAnswer(e.ctx, ana.ID, draft); err != nil {
		t.Fatal(err)
	}
	draft.Answer = "Something else entirely."
	if _, err := e.st.SaveDraftAnswer(e.ctx, ana.ID, draft); !errors.Is(err, ErrAnswerKept) {
		t.Fatalf("a draft of other wording must be refused, got %v", err)
	}
	if n := e.resolved(ana.ID, NotificationAnswer, id); n != 1 {
		t.Fatalf("an approval that stands must open nothing, got %d rows", n)
	}

	// Saved as unapproved: it waits again, under a new row.
	entry.Approved = false
	save()
	if again := e.waiting(ana.ID, NotificationAnswer, id); again.ID == first.ID {
		t.Fatal("a withdrawn approval must open a new row, not reopen the resolved one")
	}
	if all := e.rows(ana.ID, NotificationAnswer, id); len(all) != 2 {
		t.Fatalf("expected the resolved row and the open one, got %+v", all)
	}

	// The same question saved from several connections at once: one answer,
	// one open row.
	raced := models.AnswerEntry{
		QuestionKey: "notice", QuestionText: "What is your notice period?", QuestionNormalized: "notice period " + e.run,
		RoleFamily: "backend", Source: "ai",
	}
	ids := make([]string, 8)
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mine := raced
			mine.Answer = fmt.Sprintf("Wording %d.", i)
			saved, err := e.st.SaveAnswer(e.ctx, ana.ID, mine)
			ids[i], errs[i] = saved.ID, err
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
		if ids[i] != ids[0] {
			t.Fatalf("saves of one question must share a row, got %v", ids)
		}
	}
	var stored string
	if err := e.pool.QueryRow(e.ctx, `SELECT answer FROM answer_bank WHERE id=$1`, ids[0]).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if all := e.rows(ana.ID, NotificationAnswer, ids[0]); len(all) != 1 || all[0].ResolvedAt != nil || all[0].Detail["answer"] != stored {
		t.Fatalf("saves at the same moment must leave one open row with the stored wording %q, got %+v", stored, all)
	}
}

// Uploading a CV's file again keeps its row while it stays unapproved, and
// opens a new one when the upload withdraws an approval. An upload never
// approves, and an approved tailored CV generated again stays approved.
func TestNotificationCVUpsertPostgres(t *testing.T) {
	e := newNotifyEnv(t, "cv-upsert")
	ana := e.user("ana")
	base := models.CVDocument{Kind: "base", Label: "Main CV", Filename: "main.pdf", Format: "pdf", Fingerprint: "cv-upsert-base-" + e.run}
	upload := func(doc models.CVDocument) models.CVDocument {
		t.Helper()
		saved, err := e.st.SaveCV(e.ctx, ana.ID, doc, []byte("%PDF-1.4 test"))
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	id := upload(base).ID
	first := e.waiting(ana.ID, NotificationCV, id)
	if first.Title != "Approve the CV: Main CV" {
		t.Fatalf("a CV item names the CV, got %q", first.Title)
	}

	// Uploaded again under another label, still unapproved: the same row,
	// with the new name.
	base.Label = "Renamed CV"
	if again := upload(base); again.ID != id {
		t.Fatalf("the same file must keep its row, got %s and %s", id, again.ID)
	}
	if renamed := e.waiting(ana.ID, NotificationCV, id); renamed.ID != first.ID || renamed.Title != "Approve the CV: Renamed CV" {
		t.Fatalf("a renamed CV keeps its row and shows the new name: %+v", renamed)
	}

	if _, err := e.st.SetCVApproval(e.ctx, ana.ID, id, true); err != nil {
		t.Fatal(err)
	}
	if n := e.resolved(ana.ID, NotificationCV, id); n != 1 {
		t.Fatalf("an approved CV leaves one resolved row, got %d", n)
	}

	// The approved CV's file uploaded again: the approval is withdrawn, and
	// the CV waits under a new row.
	upload(base)
	again := e.waiting(ana.ID, NotificationCV, id)
	if again.ID == first.ID {
		t.Fatal("a withdrawn approval must open a new row, not reopen the resolved one")
	}

	// An upload that asks for approval does not get it: the item still waits.
	base.Approved = true
	if saved := upload(base); saved.Approved {
		t.Fatal("uploading a stored file again must not approve it")
	}
	if still := e.waiting(ana.ID, NotificationCV, id); still.ID != again.ID {
		t.Fatalf("the CV must keep waiting under the same row: %+v", still)
	}

	// A tailored CV stored approved never waits, and generating it again
	// keeps the approval.
	tailored := models.CVDocument{Kind: "tailored", Label: "Tailored CV", Filename: "tailored.pdf", Format: "pdf", Approved: true, Fingerprint: "cv-upsert-tailored-" + e.run}
	tailoredID := upload(tailored).ID
	tailored.Approved = false
	if saved := upload(tailored); saved.ID != tailoredID || !saved.Approved {
		t.Fatalf("an approved tailored CV generated again stays approved: %+v", saved)
	}
	if n := e.resolved(ana.ID, NotificationCV, tailoredID); n != 0 {
		t.Fatalf("a CV that never waited has no notification, got %d", n)
	}
}

// Preparing an application again keeps its row while it waits, whatever
// changes in it, and opens a new row when it withdraws an approval or revives
// a cancelled entry.
func TestNotificationOutboxRecomposePostgres(t *testing.T) {
	e := newNotifyEnv(t, "recompose")
	ana := e.user("ana")
	job := e.job(ana, "main")
	cv := e.cv(ana, "tailored", "approved", true)

	id := e.compose(ana, job, cv.ID, "Answer the salary question.").ID
	first := e.waiting(ana.ID, NotificationOutbox, id)
	if !strings.HasPrefix(first.Title, "Review the application to Backend Engineer") {
		t.Fatalf("an entry with a blocker is to review: %q", first.Title)
	}

	// Prepared again with another blocker: the same row carries it.
	if again := e.compose(ana, job, cv.ID, "Answer the notice period question."); again.ID != id {
		t.Fatalf("preparing again must keep the entry's row, got %s and %s", id, again.ID)
	}
	changed := e.waiting(ana.ID, NotificationOutbox, id)
	if blockers, _ := changed.Detail["blockers"].([]any); changed.ID != first.ID || len(blockers) != 1 || blockers[0] != "Answer the notice period question." {
		t.Fatalf("the row must follow the entry's blockers: %+v", changed)
	}

	// Prepared again with nothing missing: the same row asks for approval.
	e.compose(ana, job, cv.ID)
	if ready := e.waiting(ana.ID, NotificationOutbox, id); ready.ID != first.ID || !strings.HasPrefix(ready.Title, "Approve the application") || ready.Detail["status"] != models.OutboxReady {
		t.Fatalf("a ready entry keeps its row and asks for approval: %+v", ready)
	}

	e.approve(ana, id)
	if n := e.resolved(ana.ID, NotificationOutbox, id); n != 1 {
		t.Fatalf("an approved entry leaves one resolved row, got %d", n)
	}

	// Prepared again after the approval: it is withdrawn, and the entry
	// waits under a new row.
	e.compose(ana, job, cv.ID)
	again := e.waiting(ana.ID, NotificationOutbox, id)
	if again.ID == first.ID {
		t.Fatal("a withdrawn approval must open a new row, not reopen the resolved one")
	}

	// Cancelled, then prepared again: it waits once more.
	if _, err := e.st.CancelOutboxEntry(e.ctx, ana.ID, id); err != nil {
		t.Fatal(err)
	}
	if n := e.resolved(ana.ID, NotificationOutbox, id); n != 2 {
		t.Fatalf("a cancelled entry waits for nothing, got %d resolved rows", n)
	}
	e.compose(ana, job, cv.ID)
	if revived := e.waiting(ana.ID, NotificationOutbox, id); revived.ID == again.ID {
		t.Fatal("an entry prepared again after cancelling must open a new row")
	}
}

// One change to a CV's approval moves every waiting entry that carries it, in
// the same write: each keeps or changes its row by its own state, and entries
// that are history or carry another CV are left alone.
func TestNotificationCVBlockerManyEntriesPostgres(t *testing.T) {
	e := newNotifyEnv(t, "fan-out")
	ana := e.user("ana")
	cv := e.cv(ana, "tailored", "shared", false)
	other := e.cv(ana, "tailored", "other", false)
	blocker := CVBlocker

	onlyCV := e.compose(ana, e.job(ana, "only-cv"), cv.ID, blocker)
	twoBlockers := e.compose(ana, e.job(ana, "two"), cv.ID, blocker, "Answer the salary question.")
	cancelled := e.compose(ana, e.job(ana, "cancelled"), cv.ID, blocker)
	if _, err := e.st.CancelOutboxEntry(e.ctx, ana.ID, cancelled.ID); err != nil {
		t.Fatal(err)
	}
	otherCV := e.compose(ana, e.job(ana, "other-cv"), other.ID, blocker)

	onlyRow := e.waiting(ana.ID, NotificationOutbox, onlyCV.ID)
	twoRow := e.waiting(ana.ID, NotificationOutbox, twoBlockers.ID)
	otherRow := e.waiting(ana.ID, NotificationOutbox, otherCV.ID)
	cvRow := e.waiting(ana.ID, NotificationCV, cv.ID)
	blockersOf := func(n models.Notification) []any {
		list, _ := n.Detail["blockers"].([]any)
		return list
	}
	untouched := func(when string) {
		t.Helper()
		if n := e.resolved(ana.ID, NotificationOutbox, cancelled.ID); n != 1 {
			t.Fatalf("%s: a cancelled entry must stay resolved, got %d rows", when, n)
		}
		if n := e.waiting(ana.ID, NotificationOutbox, otherCV.ID); n.ID != otherRow.ID || !n.UpdatedAt.Equal(otherRow.UpdatedAt) {
			t.Fatalf("%s: an entry carrying another CV must not change: %+v", when, n)
		}
	}

	// Approving the CV frees both waiting entries at once.
	if _, err := e.st.SetCVApproval(e.ctx, ana.ID, cv.ID, true); err != nil {
		t.Fatal(err)
	}
	if n := e.resolved(ana.ID, NotificationCV, cv.ID); n != 1 {
		t.Fatalf("the approved CV leaves one resolved row, got %d", n)
	}
	if n := e.waiting(ana.ID, NotificationOutbox, onlyCV.ID); n.ID != onlyRow.ID || !strings.HasPrefix(n.Title, "Approve the application") || n.Detail["status"] != models.OutboxReady || len(blockersOf(n)) != 0 {
		t.Fatalf("the entry held back only by the CV becomes ready under its row: %+v", n)
	}
	if n := e.waiting(ana.ID, NotificationOutbox, twoBlockers.ID); n.ID != twoRow.ID || !strings.HasPrefix(n.Title, "Review the application") || len(blockersOf(n)) != 1 || blockersOf(n)[0] != "Answer the salary question." {
		t.Fatalf("the entry with another blocker keeps that one under its row: %+v", n)
	}
	untouched("after the approval")

	// Withdrawing the approval moves an approved entry and a waiting one in
	// one write: the first waits again under a new row, the second keeps its.
	e.approve(ana, onlyCV.ID)
	if n := e.resolved(ana.ID, NotificationOutbox, onlyCV.ID); n != 1 {
		t.Fatalf("the approved entry leaves one resolved row, got %d", n)
	}
	if _, err := e.st.SetCVApproval(e.ctx, ana.ID, cv.ID, false); err != nil {
		t.Fatal(err)
	}
	if n := e.waiting(ana.ID, NotificationCV, cv.ID); n.ID == cvRow.ID {
		t.Fatal("the CV waits again under a new row")
	}
	if n := e.waiting(ana.ID, NotificationOutbox, onlyCV.ID); n.ID == onlyRow.ID || n.Detail["status"] != models.OutboxNeedsReview || !slices.Contains(blockersOf(n), any(blocker)) {
		t.Fatalf("the approved entry comes back to review under a new row: %+v", n)
	}
	if n := e.waiting(ana.ID, NotificationOutbox, twoBlockers.ID); n.ID != twoRow.ID || n.Detail["status"] != models.OutboxNeedsReview || len(blockersOf(n)) != 2 ||
		!slices.Contains(blockersOf(n), any(blocker)) || !slices.Contains(blockersOf(n), any("Answer the salary question.")) {
		t.Fatalf("the waiting entry gets the blocker back beside its other one, under its row: %+v", n)
	}
	untouched("after the withdrawal")
}

// Deleting a waiting thing ends its wait and keeps the history, whether the
// delete is the user's own or a cascade from a job or an account. A cascade
// reaches every user's rows for what it removed and nobody else's.
func TestNotificationDeletesAndCascadesPostgres(t *testing.T) {
	e := newNotifyEnv(t, "delete")
	ana, bob := e.user("ana"), e.user("bob")

	// An outbox entry: another user's delete does not reach it.
	gone := e.compose(ana, e.job(ana, "entry"), "")
	if err := e.st.DeleteOutboxEntry(e.ctx, bob.ID, gone.ID); err != nil {
		t.Fatal(err)
	}
	e.waiting(ana.ID, NotificationOutbox, gone.ID)
	if err := e.st.DeleteOutboxEntry(e.ctx, ana.ID, gone.ID); err != nil {
		t.Fatal(err)
	}
	if n := e.resolved(ana.ID, NotificationOutbox, gone.ID); n != 1 {
		t.Fatalf("a deleted entry leaves one resolved row, got %d", n)
	}

	// A waiting CV: its entry keeps waiting under its row.
	draft := e.cv(ana, "tailored", "draft", false)
	held := e.compose(ana, e.job(ana, "held"), draft.ID, CVBlocker)
	heldRow := e.waiting(ana.ID, NotificationOutbox, held.ID)
	if err := e.st.DeleteCV(e.ctx, ana.ID, draft.ID); err != nil {
		t.Fatal(err)
	}
	if n := e.resolved(ana.ID, NotificationCV, draft.ID); n != 1 {
		t.Fatalf("a deleted CV leaves one resolved row, got %d", n)
	}
	if n := e.waiting(ana.ID, NotificationOutbox, held.ID); n.ID != heldRow.ID {
		t.Fatalf("an entry whose CV is gone keeps waiting under its row: %+v", n)
	}

	// An approved CV carried by an approved entry: the CV never waited, and
	// the entry comes back to review.
	used := e.cv(ana, "tailored", "used", true)
	released := e.compose(ana, e.job(ana, "released"), used.ID)
	e.approve(ana, released.ID)
	if err := e.st.DeleteCV(e.ctx, ana.ID, used.ID); err != nil {
		t.Fatal(err)
	}
	if n := e.resolved(ana.ID, NotificationCV, used.ID); n != 0 {
		t.Fatalf("a CV that never waited has no notification, got %d", n)
	}
	if n := e.waiting(ana.ID, NotificationOutbox, released.ID); !strings.HasPrefix(n.Title, "Review the application") || n.Detail["status"] != models.OutboxNeedsReview {
		t.Fatalf("an approved entry whose CV is deleted waits for review: %+v", n)
	}
	if all := e.rows(ana.ID, NotificationOutbox, released.ID); len(all) != 2 {
		t.Fatalf("expected the resolved row and the new open one, got %+v", all)
	}

	// A job: every user's entry for it goes with it, and an unapproved
	// answer kept for that job still waits.
	shared := e.job(ana, "shared")
	anaEntry := e.compose(ana, shared, "")
	bobEntry := e.compose(bob, shared, "")
	scoped, err := e.st.SaveAnswer(e.ctx, ana.ID, models.AnswerEntry{
		QuestionKey: "motivation", QuestionText: "Why this company?", QuestionNormalized: "why this company " + e.run,
		Answer: "The product is useful.", Scope: models.AnswerScopeJob, JobID: shared.ID, Source: "ai",
	})
	if err != nil {
		t.Fatal(err)
	}
	scopedRow := e.waiting(ana.ID, NotificationAnswer, scoped.ID)
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM jobs WHERE id=$1`, shared.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ user, entry string }{{ana.ID, anaEntry.ID}, {bob.ID, bobEntry.ID}} {
		if n := e.resolved(c.user, NotificationOutbox, c.entry); n != 1 {
			t.Fatalf("an entry deleted with its job leaves one resolved row, got %d", n)
		}
	}
	if n := e.waiting(ana.ID, NotificationAnswer, scoped.ID); n.ID != scopedRow.ID {
		t.Fatalf("an answer that outlives its job keeps waiting under its row: %+v", n)
	}

	// An account: its notifications go with it, also when an entry of its
	// own waits on someone else's job with a CV. Another user's entry on a
	// job the account created stops waiting; the rest of theirs stays.
	leaving := e.cv(ana, "tailored", "leaving", false)
	e.compose(ana, e.job(bob, "bobs"), leaving.ID, CVBlocker)
	onAnasJob := e.compose(bob, e.job(ana, "anas"), "")
	bobAnswer := e.answer(bob, "Where are you based?", false)
	bobRow := e.waiting(bob.ID, NotificationAnswer, bobAnswer.ID)
	if _, err := e.pool.Exec(e.ctx, `DELETE FROM users WHERE id=$1`, ana.ID); err != nil {
		t.Fatalf("deleting an account with waiting items must succeed: %v", err)
	}
	if left := notificationSnapshot(t, e.ctx, e.pool, `user_id=$1`, ana.ID); len(left) != 0 {
		t.Fatalf("a deleted account must leave no notifications: %v", left)
	}
	if n := e.resolved(bob.ID, NotificationOutbox, onAnasJob.ID); n != 1 {
		t.Fatalf("an entry on a deleted account's job leaves one resolved row, got %d", n)
	}
	if n := e.waiting(bob.ID, NotificationAnswer, bobAnswer.ID); n.ID != bobRow.ID || !n.UpdatedAt.Equal(bobRow.UpdatedAt) {
		t.Fatalf("another user's own item must not change: %+v", n)
	}
}

// The triggers write in the transaction of the change that causes them, so a
// change that does not commit leaves the list as it was: when the caller rolls
// back, and when a later statement fails.
func TestNotificationRollbackPostgres(t *testing.T) {
	e := newNotifyEnv(t, "rollback")
	ana := e.user("ana")
	waitingAnswer := e.answer(ana, "Why this role?", false)
	cv := e.cv(ana, "tailored", "draft", false)
	entry := e.compose(ana, e.job(ana, "main"), cv.ID, CVBlocker)
	before := notificationSnapshot(t, e.ctx, e.pool, `user_id=$1`, ana.ID)
	if len(before) != 3 || openLines(before) != 3 {
		t.Fatalf("expected three open items to start from, got %v", before)
	}
	cvRow := e.waiting(ana.ID, NotificationCV, cv.ID)

	// change makes one write of each effect and confirms the triggers ran:
	// inside the transaction the list has moved.
	change := func(tx pgx.Tx) {
		t.Helper()
		for _, w := range []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO answer_bank(user_id,question_text,question_normalized,answer) VALUES($1,'What is your notice period?',$2,'One month.')`, []any{ana.ID, "notice period " + e.run}},
			{`UPDATE cv_documents SET label='Renamed' WHERE id=$1`, []any{cv.ID}},
			{`UPDATE answer_bank SET approved=true WHERE id=$1`, []any{waitingAnswer.ID}},
			{`DELETE FROM application_outbox WHERE id=$1`, []any{entry.ID}},
		} {
			if _, err := tx.Exec(e.ctx, w.sql, w.args...); err != nil {
				t.Fatal(err)
			}
		}
		if err := OpenNotification(e.ctx, tx, ana.ID, "proposal", "p-"+e.run, "Review a proposed profile change", nil); err != nil {
			t.Fatal(err)
		}
		// Two rows opened and two resolved.
		during := notificationSnapshot(t, e.ctx, tx, `user_id=$1`, ana.ID)
		if len(during) != 5 || openLines(during) != 3 {
			t.Fatalf("inside the transaction the list should show the changes, got %v", during)
		}
		var id, title string
		if err := tx.QueryRow(e.ctx, `SELECT id,title FROM notifications WHERE user_id=$1 AND kind=$2 AND subject_id=$3 AND resolved_at IS NULL`,
			ana.ID, NotificationCV, cv.ID).Scan(&id, &title); err != nil || id != cvRow.ID || title != "Approve the tailored CV: Renamed" {
			t.Fatalf("inside the transaction the CV's row should carry the new name, got %s %q (%v)", id, title, err)
		}
	}
	unchanged := func(when string) {
		t.Helper()
		if after := notificationSnapshot(t, e.ctx, e.pool, `user_id=$1`, ana.ID); !slices.Equal(after, before) {
			t.Fatalf("%s: the list changed:\nbefore %v\nafter  %v", when, before, after)
		}
	}

	// begin's rollback on exit also covers a failure half way through
	// change, which would otherwise hold its locks against the cleanup.
	begin := func() pgx.Tx {
		t.Helper()
		tx, err := e.pool.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(e.ctx) })
		return tx
	}
	tx := begin()
	change(tx)
	if err := tx.Rollback(e.ctx); err != nil {
		t.Fatal(err)
	}
	unchanged("after a rollback")

	tx = begin()
	change(tx)
	// An entry for a job that does not exist.
	if _, err := tx.Exec(e.ctx, `INSERT INTO application_outbox(user_id,job_id) VALUES($1,gen_random_uuid())`, ana.ID); err == nil {
		t.Fatal("expected the write half way to fail")
	}
	if err := tx.Commit(e.ctx); err == nil {
		t.Fatal("a transaction with a failed statement must not commit")
	}
	unchanged("after a failed statement")
}

// The migration opens a row for everything that already waits, dated from the
// item's last change, and nothing for what does not wait. Running it again,
// also after the triggers have been at work, adds and changes nothing.
func TestNotificationMigrationBackfillPostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a throwaway database")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// Everything happens in a schema of its own inside a transaction that
	// is rolled back, so the migrated tables are not touched.
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := tx.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	insert := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if e := tx.QueryRow(ctx, sql+` RETURNING id`, args...).Scan(&id); e != nil {
			t.Fatal(e)
		}
		return id
	}
	schema := pgx.Identifier{fmt.Sprintf("notify_migration_%d", time.Now().UnixNano())}.Sanitize()
	exec("CREATE SCHEMA " + schema)
	exec("SET LOCAL search_path TO " + schema)
	const migration = "020_notifications.sql"
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 20 {
		t.Fatal("missing migration fixtures")
	}
	for _, file := range files {
		if filepath.Base(file) >= migration {
			break
		}
		raw, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		exec(string(raw))
	}
	raw, err := os.ReadFile("../../../../migrations/" + migration)
	if err != nil {
		t.Fatal(err)
	}

	// Data from before the migration, last changed on a known day.
	old := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	ana := insert(`INSERT INTO users(email,password_hash) VALUES('backfill-ana@example.test','fake')`)
	bob := insert(`INSERT INTO users(email,password_hash) VALUES('backfill-bob@example.test','fake')`)
	answer := func(user, question string, approved bool) string {
		return insert(`INSERT INTO answer_bank(user_id,question_text,question_normalized,answer,approved,updated_at) VALUES($1,$2,lower($2),'An answer.',$3,$4)`, user, question, approved, old)
	}
	cv := func(kind, label, filename string, approved bool) string {
		return insert(`INSERT INTO cv_documents(user_id,kind,label,filename,approved,updated_at) VALUES($1,$2,$3,$4,$5,$6)`, ana, kind, label, filename, approved, old)
	}
	outbox := func(status string) string {
		job := insert(`INSERT INTO jobs(user_id,title,company,company_normalized,description) VALUES($1,'Backend Engineer','Backfill Test','backfill test','Build services.')`, ana)
		return insert(`INSERT INTO application_outbox(user_id,job_id,status,updated_at) VALUES($1,$2,$3,$4)`, ana, job, status, old)
	}
	waitingAnswer := answer(ana, "Why this role?", false)
	approvedAnswer := answer(ana, "Where are you based?", true)
	bobAnswer := answer(bob, "Why this role?", false)
	tailored := cv("tailored", "Backend CV", "backend.pdf", false)
	unlabelled := cv("base", "", "main.pdf", false)
	unnamed := cv("base", "", "", false)
	approvedCV := cv("base", "Sent CV", "sent.pdf", true)
	toReview := outbox(models.OutboxNeedsReview)
	toApprove := outbox(models.OutboxReady)
	notWaiting := []string{approvedAnswer, approvedCV, outbox(models.OutboxApproved), outbox(models.OutboxSending),
		outbox(models.OutboxSent), outbox(models.OutboxFailed), outbox(models.OutboxCancelled)}

	exec(string(raw))

	for _, want := range []struct{ user, kind, subject, title string }{
		{ana, NotificationAnswer, waitingAnswer, "Approve the answer to: Why this role?"},
		{bob, NotificationAnswer, bobAnswer, "Approve the answer to: Why this role?"},
		{ana, NotificationCV, tailored, "Approve the tailored CV: Backend CV"},
		{ana, NotificationCV, unlabelled, "Approve the CV: main.pdf"},
		{ana, NotificationCV, unnamed, "Approve the CV: untitled"},
		{ana, NotificationOutbox, toReview, "Review the application to Backend Engineer at Backfill Test"},
		{ana, NotificationOutbox, toApprove, "Approve the application to Backend Engineer at Backfill Test"},
	} {
		var title string
		var created, updated time.Time
		var open bool
		// A row under another user or kind is not found, and fails here.
		if e := tx.QueryRow(ctx, `SELECT title,created_at,updated_at,resolved_at IS NULL FROM notifications WHERE subject_id=$1 AND user_id=$2 AND kind=$3`,
			want.subject, want.user, want.kind).Scan(&title, &created, &updated, &open); e != nil {
			t.Fatalf("%s %q: %v", want.kind, want.title, e)
		}
		if title != want.title || !open || !created.Equal(old) || !updated.Equal(old) {
			t.Errorf("backfilled %s: got %q open=%v created=%s updated=%s, want %q open since %s", want.kind, title, open, created, updated, want.title, old)
		}
	}
	var stray int
	if e := tx.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE subject_id=ANY($1)`, notWaiting).Scan(&stray); e != nil || stray != 0 {
		t.Fatalf("items that do not wait must get no row, got %d (%v)", stray, e)
	}
	first := notificationSnapshot(t, ctx, tx, "")
	if len(first) != 7 {
		t.Fatalf("expected one row per waiting item, got %v", first)
	}
	var tailoredRow string
	if e := tx.QueryRow(ctx, `SELECT id FROM notifications WHERE subject_id=$1`, tailored).Scan(&tailoredRow); e != nil {
		t.Fatal(e)
	}

	// Run again straight away.
	exec(string(raw))
	if again := notificationSnapshot(t, ctx, tx, ""); !slices.Equal(again, first) {
		t.Fatalf("a rerun changed the list:\nfirst %v\nagain %v", first, again)
	}

	// Run again after the triggers have worked: an approval, a rename, and
	// a new draft whose own date is older than its row.
	exec(`UPDATE answer_bank SET approved=true WHERE id=$1`, waitingAnswer)
	exec(`UPDATE cv_documents SET label='Renamed CV' WHERE id=$1`, tailored)
	answer(ana, "What is your notice period?", false)
	live := notificationSnapshot(t, ctx, tx, "")
	if len(live) != 8 || openLines(live) != 7 {
		t.Fatalf("the triggers should have resolved one row and opened one, got %v", live)
	}
	var renamed int
	if e := tx.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE id=$1 AND subject_id=$2 AND title='Approve the tailored CV: Renamed CV' AND created_at=$3 AND resolved_at IS NULL`,
		tailoredRow, tailored, old).Scan(&renamed); e != nil || renamed != 1 {
		t.Fatalf("the backfilled row of the renamed CV should carry the new name, got %d (%v)", renamed, e)
	}
	exec(string(raw))
	if again := notificationSnapshot(t, ctx, tx, ""); !slices.Equal(again, live) {
		t.Fatalf("a rerun after live changes changed the list:\nbefore %v\nafter  %v", live, again)
	}
}
