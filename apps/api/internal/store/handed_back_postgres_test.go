package store

import (
	"context"
	"os"
	"testing"
	"time"

	"jobpilot/core/api/internal/models"
)

const captchaReason = "The form asks for a CAPTCHA, which JobPilot does not solve."

// handBack prepares and approves an application, and has the sender take it
// and give it back.
func (e *notifyEnv) handBack(u models.User, name string) (models.Job, models.OutboxEntry) {
	e.t.Helper()
	job := e.job(u, name)
	if _, err := e.st.SaveJobMatch(e.ctx, u.ID, job.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, ""); err != nil {
		e.t.Fatal(err)
	}
	application, err := e.st.CreateApplication(e.ctx, u.ID, job.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	cv := e.cv(u, "tailored", name, true)
	entry, err := e.st.SaveOutboxEntry(e.ctx, u.ID, models.OutboxEntry{JobID: job.ID, ApplicationID: application.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID})
	if err != nil {
		e.t.Fatal(err)
	}
	e.approve(u, entry.ID)
	claim, ok, err := e.st.ClaimOutboxEntry(e.ctx, 0, false, u.ID)
	if err != nil || !ok || claim.Entry.ID != entry.ID || claim.Refused != "" {
		e.t.Fatalf("the sender should take the entry: %+v, %v, %v", claim, ok, err)
	}
	if open, _ := e.handedBack(u, entry.ID); open != nil {
		e.t.Fatalf("nothing waits while it is being sent, got %+v", open)
	}
	if err := e.st.FinishOutboxSend(e.ctx, claim, false, captchaReason); err != nil {
		e.t.Fatal(err)
	}
	return job, claim.Entry
}

// handedBack reads the user's feed: the entry's open hand-back, if any, and how
// many it had in all. The feed's own count is checked on the way.
func (e *notifyEnv) handedBack(u models.User, entryID string) (open *models.Notification, all int) {
	e.t.Helper()
	feed, err := e.st.Notifications(e.ctx, u.ID, "open", "", 200)
	if err != nil {
		e.t.Fatal(err)
	}
	if feed.Open != len(feed.Items) {
		e.t.Fatalf("the feed counts %d open items and lists %d", feed.Open, len(feed.Items))
	}
	for i, n := range feed.Items {
		if n.Kind == NotificationHandedBack && n.SubjectID == entryID {
			if open != nil {
				e.t.Fatalf("one hand-back waits twice: %+v", feed.Items)
			}
			open = &feed.Items[i]
		}
	}
	if feed, err = e.st.Notifications(e.ctx, u.ID, "all", "", 200); err != nil {
		e.t.Fatal(err)
	}
	for _, n := range feed.Items {
		if n.Kind != NotificationHandedBack || n.SubjectID != entryID {
			continue
		}
		all++
		if _, linked := n.Detail["employer_url"]; linked != (open != nil && n.ID == open.ID) {
			e.t.Fatalf("only the open one names the employer's page: %+v", n)
		}
	}
	for _, n := range e.rows(u.ID, NotificationHandedBack, entryID) {
		if _, stored := n.Detail["employer_url"]; stored {
			e.t.Fatalf("the employer's page is stored: %+v", n)
		}
	}
	return open, all
}

// waits wants the entry's one open hand-back, among this many in all.
func (e *notifyEnv) waits(u models.User, entryID string, all int) models.Notification {
	e.t.Helper()
	open, n := e.handedBack(u, entryID)
	if open == nil || n != all {
		e.t.Fatalf("want an open hand-back among %d, got %+v among %d", all, open, n)
	}
	return *open
}

func (e *notifyEnv) over(u models.User, entryID string, all int) {
	e.t.Helper()
	if open, n := e.handedBack(u, entryID); open != nil || n != all {
		e.t.Fatalf("want no open hand-back among %d, got %+v among %d", all, open, n)
	}
}

func (e *notifyEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *notifyEnv) setApplication(u models.User, id, status string) {
	e.t.Helper()
	if _, err := e.st.UpdateApplication(e.ctx, u.ID, id, status, nil); err != nil {
		e.t.Fatal(err)
	}
}

func TestHandedBackNotificationPostgres(t *testing.T) {
	e := newNotifyEnv(t, "handed-back")
	ana, bob := e.user("ana"), e.user("bob")
	job, entry := e.handBack(ana, "main")

	first := e.waits(ana, entry.ID, 1)
	for key, want := range map[string]any{"reason": captchaReason, "employer_url": job.ApplyURL, "application_id": entry.ApplicationID, "job_id": job.ID, "href": "/outbox"} {
		if first.Detail[key] != want {
			t.Errorf("%s: want %v, got %v", key, want, first.Detail[key])
		}
	}
	if want := "Finish the application to Backend Engineer at " + e.company() + " on the employer's site"; first.Title != want {
		t.Errorf("want the title %q, got %q", want, first.Title)
	}
	e.exec(`UPDATE jobs SET employer_url='https://careers.example.test/1' WHERE id=$1`, job.ID)
	if n := e.waits(ana, entry.ID, 1); n.Detail["employer_url"] != "https://careers.example.test/1" {
		t.Errorf("the employer's own page goes before the address it was found at, got %v", n.Detail["employer_url"])
	}
	if feed, err := e.st.Notifications(e.ctx, bob.ID, "all", "", 100); err != nil || len(feed.Items) != 0 || feed.Open != 0 {
		t.Fatalf("another user sees none of it, got %+v, %v", feed.Items, err)
	}

	// Writing to the entry without moving it, or to the application's notes, changes nothing.
	if err := e.st.DeleteCV(e.ctx, ana.ID, entry.CVDocumentID); err != nil {
		t.Fatal(err)
	}
	notes := "Trying on the site."
	if _, err := e.st.UpdateApplication(e.ctx, ana.ID, entry.ApplicationID, "ready", &notes); err != nil {
		t.Fatal(err)
	}
	if still := e.waits(ana, entry.ID, 1); still.ID != first.ID || !still.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("it keeps its one row, got %+v", still)
	}

	// Prepared again, and handed back once more.
	if _, err := e.st.SaveOutboxEntry(e.ctx, ana.ID, models.OutboxEntry{JobID: entry.JobID, ApplicationID: entry.ApplicationID, Status: models.OutboxReady}); err != nil {
		t.Fatal(err)
	}
	e.over(ana, entry.ID, 1)
	e.waiting(ana.ID, NotificationOutbox, entry.ID)
	e.exec(`UPDATE application_outbox SET status='failed', error='Another reason.' WHERE id=$1`, entry.ID)
	if n := e.waits(ana, entry.ID, 2); n.ID == first.ID || n.Detail["reason"] != "Another reason." {
		t.Fatalf("it waits under a new row, got %+v", n)
	}

	// Cancelled, and deleted.
	_, cancelled := e.handBack(ana, "cancelled")
	if _, err := e.st.CancelOutboxEntry(e.ctx, ana.ID, cancelled.ID); err != nil {
		t.Fatal(err)
	}
	_, deleted := e.handBack(ana, "deleted")
	if err := e.st.DeleteOutboxEntry(e.ctx, ana.ID, deleted.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{cancelled.ID, deleted.ID} {
		// Resolved with the write itself, before anyone reads the feed.
		if rows := e.rows(ana.ID, NotificationHandedBack, id); len(rows) != 1 || rows[0].ResolvedAt == nil {
			t.Fatalf("want one resolved row, got %+v", rows)
		}
	}
	for _, id := range []string{cancelled.ID, deleted.ID} {
		e.over(ana, id, 1)
	}
	e.waits(ana, entry.ID, 2)
}

// Recorded as applied, or further along, it is over, and stays so when the status goes back.
func TestHandedBackEndsWithTheApplicationPostgres(t *testing.T) {
	e := newNotifyEnv(t, "recorded")
	ana := e.user("ana")
	for _, status := range []string{"applied", "interview", "offer", "rejected", "withdrawn"} {
		_, entry := e.handBack(ana, status)
		e.setApplication(ana, entry.ApplicationID, status)
		e.over(ana, entry.ID, 1)
		if status == "applied" {
			e.setApplication(ana, entry.ApplicationID, "ready")
			e.over(ana, entry.ID, 1)
		}
	}
	// Made before the hand-back, though its status says ready again.
	_, entry := e.handBack(ana, "before")
	e.exec(`UPDATE application_outbox SET status='sending' WHERE id=$1`, entry.ID)
	e.setApplication(ana, entry.ApplicationID, "applied")
	e.setApplication(ana, entry.ApplicationID, "ready")
	e.exec(`UPDATE application_outbox SET status='failed' WHERE id=$1`, entry.ID)
	e.over(ana, entry.ID, 1)
	if err := e.st.DeleteOutboxEntry(e.ctx, ana.ID, entry.ID); err != nil {
		t.Fatal(err)
	}
	e.over(ana, entry.ID, 1)

	// Withdrawn as a draft while the sender had it.
	_, entry = e.handBack(ana, "dropped")
	e.exec(`UPDATE application_outbox SET status='sending' WHERE id=$1`, entry.ID)
	e.setApplication(ana, entry.ApplicationID, "withdrawn")
	e.exec(`UPDATE application_outbox SET status='failed' WHERE id=$1`, entry.ID)
	e.over(ana, entry.ID, 1)
}

// An entry whose application was never linked is matched by its job.
func TestHandedBackWithoutALinkedApplicationPostgres(t *testing.T) {
	e := newNotifyEnv(t, "unlinked")
	ana := e.user("ana")
	job, entry := e.handBack(ana, "unlinked")
	e.exec(`UPDATE application_outbox SET application_id=NULL WHERE id=$1`, entry.ID)
	if n := e.waits(ana, entry.ID, 1); n.Detail["application_id"] != entry.ApplicationID {
		t.Fatalf("want the job's application, got %+v", n.Detail)
	}
	e.setApplication(ana, entry.ApplicationID, "applied")
	e.over(ana, entry.ID, 1)

	job, entry = e.handBack(ana, "none")
	e.exec(`UPDATE application_outbox SET application_id=NULL WHERE id=$1`, entry.ID)
	e.exec(`DELETE FROM applications WHERE job_id=$1`, job.ID)
	n := e.waits(ana, entry.ID, 1)
	if _, named := n.Detail["application_id"]; named || n.Detail["employer_url"] != job.ApplyURL {
		t.Fatalf("without an application none is named, got %+v", n.Detail)
	}
}

// Neither listed nor counted while its posting is closed or its match rejected,
// before or after the hand-back. It is there again when that is over.
func TestHandedBackFollowsThePostingAndTheMatchPostgres(t *testing.T) {
	e := newNotifyEnv(t, "follows")
	ana := e.user("ana")
	for name, change := range map[string][2]string{
		"closed":   {`UPDATE jobs SET closed_at=now(), closed_reason='gone' WHERE id=$1`, `UPDATE jobs SET closed_at=NULL, closed_reason='' WHERE id=$1`},
		"rejected": {`UPDATE job_matches SET rejected=true WHERE job_id=$1`, `UPDATE job_matches SET rejected=false WHERE job_id=$1`},
	} {
		job, entry := e.handBack(ana, name)
		first := e.waits(ana, entry.ID, 1)
		e.exec(change[0], job.ID)
		e.over(ana, entry.ID, 0)
		e.exec(change[1], job.ID)
		if again := e.waits(ana, entry.ID, 1); again.ID != first.ID || again.Detail["reason"] != captchaReason || !again.CreatedAt.Equal(first.CreatedAt) || !again.UpdatedAt.Equal(first.UpdatedAt) {
			t.Fatalf("%s: reading must change nothing, got %+v after %+v", name, again, first)
		}

		job, entry = e.handBack(ana, name+"-before")
		e.exec(`UPDATE application_outbox SET status='sending' WHERE id=$1`, entry.ID)
		e.exec(change[0], job.ID)
		e.exec(`UPDATE application_outbox SET status='failed' WHERE id=$1`, entry.ID)
		e.over(ana, entry.ID, 1)
		e.exec(change[1], job.ID)
		e.waits(ana, entry.ID, 2)
	}

	// Rejected by the filter's rule on earlier applications, which no match row says.
	_, entry := e.handBack(ana, "history")
	other, _ := e.handBack(ana, "applied-elsewhere")
	e.exec(`INSERT INTO filter_presets (user_id, name, active, history_mode) VALUES ($1, 'Test', true, 'company')`, ana.ID)
	e.waits(ana, entry.ID, 1)
	e.exec(`UPDATE applications SET status='applied' WHERE job_id=$1`, other.ID)
	e.over(ana, entry.ID, 0)
}

// The application is recorded while the sender hands the entry back: whichever commits last, nothing waits.
func TestHandedBackWhileTheApplicationIsRecordedPostgres(t *testing.T) {
	e := newNotifyEnv(t, "overlap")
	ana := e.user("ana")
	for _, recordedLast := range []bool{true, false} {
		_, entry := e.handBack(ana, map[bool]string{true: "recorded-last", false: "handed-back-last"}[recordedLast])
		e.exec(`UPDATE application_outbox SET status='sending' WHERE id=$1`, entry.ID)
		last, first := `UPDATE applications SET status='applied' WHERE id=$1`, `UPDATE application_outbox SET status='failed' WHERE id=$1`
		lastID, firstID := entry.ApplicationID, entry.ID
		if !recordedLast {
			last, first, lastID, firstID = first, last, firstID, lastID
		}
		tx, err := e.pool.Begin(e.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(e.ctx)
		if _, err := tx.Exec(e.ctx, last, lastID); err != nil {
			t.Fatal(err)
		}
		// Limited, since the one could wait for the other.
		ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
		defer cancel()
		if _, err := e.pool.Exec(ctx, first, firstID); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(e.ctx); err != nil {
			t.Fatal(err)
		}
		e.over(ana, entry.ID, 1)
	}
}

// The sender may refuse an approved entry without trying the form.
func TestRefusedByTheSenderIsHandedBackPostgres(t *testing.T) {
	e := newNotifyEnv(t, "refused")
	ana := e.user("ana")
	for _, closed := range []bool{false, true} {
		job, entry := e.handBack(ana, map[bool]string{false: "open", true: "closed"}[closed])
		if _, err := e.st.SaveOutboxEntry(e.ctx, ana.ID, models.OutboxEntry{JobID: entry.JobID, ApplicationID: entry.ApplicationID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: entry.CVDocumentID}); err != nil {
			t.Fatal(err)
		}
		e.approve(ana, entry.ID)
		if closed {
			e.exec(`UPDATE jobs SET closed_at=now(), closed_reason='gone' WHERE id=$1`, job.ID)
		} else {
			e.exec(`UPDATE cv_documents SET approved=false WHERE id=$1`, entry.CVDocumentID)
		}
		claim, ok, err := e.st.ClaimOutboxEntry(e.ctx, 0, false, ana.ID)
		if err != nil || !ok || claim.Refused == "" || claim.Entry.ID != entry.ID {
			t.Fatalf("the sender should refuse it: %+v, %v, %v", claim, ok, err)
		}
		if closed {
			e.over(ana, entry.ID, 1)
		} else if n := e.waits(ana, entry.ID, 2); n.Detail["reason"] != claim.Refused {
			t.Fatalf("want the sender's reason %q, got %+v", claim.Refused, n)
		}
	}
}

// Sends left by a stopped sender come back too, each with its own reason.
func TestStaleSendIsHandedBackPostgres(t *testing.T) {
	e := newNotifyEnv(t, "stale")
	ana := e.user("ana")
	_, entry := e.handBack(ana, "stale")
	e.exec(`UPDATE application_outbox SET status='sending', submit_attempted_at=now(), updated_at=now()-interval '1 hour' WHERE id=$1`, entry.ID)
	e.over(ana, entry.ID, 1)
	if n, err := e.st.FailStaleSends(e.ctx, time.Minute, ana.ID); err != nil || n != 1 {
		t.Fatalf("one stale send, got %d, %v", n, err)
	}
	if n := e.waits(ana, entry.ID, 2); n.Detail["reason"] != SendOutcomeUnknown {
		t.Fatalf("it waits with the new reason, got %+v", n)
	}
}

// Migration 041 adds what was handed back before it, once and dated from then,
// also where the posting is closed for now, but not where the application is made.
func TestHandedBackBackfillPostgres(t *testing.T) {
	// Of its own: the migration also puts back functions that later ones replaced.
	st := accountStore(t)
	e := &notifyEnv{t: t, ctx: context.Background(), pool: st.DB, st: st, tag: "backfill", run: "own"}
	ana := e.user("ana")
	_, entry := e.handBack(ana, "old")
	job, closed := e.handBack(ana, "closed")
	_, made := e.handBack(ana, "made")
	e.exec(`UPDATE jobs SET closed_at=now(), closed_reason='gone' WHERE id=$1`, job.ID)
	e.setApplication(ana, made.ApplicationID, "applied")
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	e.exec(`UPDATE application_outbox SET updated_at=$2 WHERE user_id=$1`, ana.ID, when)
	e.exec(`DELETE FROM notifications WHERE user_id=$1`, ana.ID)
	raw, err := os.ReadFile("../../../../migrations/041_handed_back_notification.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		e.exec(string(raw))
	}
	if n := e.waits(ana, entry.ID, 1); !n.CreatedAt.Equal(when) {
		t.Errorf("want it dated from the hand-back, got %v", n.CreatedAt)
	}
	e.over(ana, closed.ID, 0)
	e.over(ana, made.ID, 0)
	e.exec(`UPDATE jobs SET closed_at=NULL, closed_reason='' WHERE id=$1`, job.ID)
	e.waits(ana, closed.ID, 1)
	if err := e.st.DeleteOutboxEntry(e.ctx, ana.ID, made.ID); err != nil {
		t.Fatal(err)
	}
	e.over(ana, made.ID, 0)
}
