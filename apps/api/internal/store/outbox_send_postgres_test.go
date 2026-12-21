package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

// Sending takes only approved entries, checks the approval again at that
// moment, moves each through sending to sent or failed, and never lets an entry
// that may have reached the employer go out a second time. Runs on a migrated
// database named by JOBPILOT_TEST_DATABASE_URL, and is skipped without one.
func TestOutboxSendingAgainstPostgres(t *testing.T) {
	url := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := New(pool)

	run := time.Now().Format("20060102150405.000000")
	ana, err := st.CreateUser(ctx, "send-ana-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	cv, err := st.SaveCV(ctx, ana.ID, models.CVDocument{Kind: "base", Filename: "ana.pdf", Format: "pdf", Approved: true, Fingerprint: "send-" + run}, []byte("%PDF-1.4 ana"))
	if err != nil {
		t.Fatal(err)
	}
	// backdate moves an approval a minute back, so a backward step of the
	// database's clock cannot make it look not yet due to claim(0).
	backdate := func(id string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET approved_at=approved_at-interval '1 minute' WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	// approved queues an approved entry for a new job Ana matches, with its
	// application, as compose and the web app's approval would.
	approved := func(name string, rejected bool) models.OutboxEntry {
		t.Helper()
		job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "send-"+name+"-"+run, models.JobInput{
			Title: "Backend Engineer", Company: "Send Test " + run, Description: "Build services.", ApplyURL: "https://example.test/" + name + "-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,80)`, ana.ID, job.ID); err != nil {
			t.Fatal(err)
		}
		application, err := st.CreateApplication(ctx, ana.ID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: job.ID, ApplicationID: application.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm,
			ATSProvider: "greenhouse", CVDocumentID: cv.ID, Form: map[string]any{"board": "fakeco", "job_id": name},
		})
		if err != nil {
			t.Fatal(err)
		}
		if entry, err = st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		backdate(entry.ID)
		if rejected {
			if _, err := pool.Exec(ctx, `UPDATE job_matches SET rejected=true WHERE user_id=$1 AND job_id=$2`, ana.ID, job.ID); err != nil {
				t.Fatal(err)
			}
		}
		return entry
	}
	claim := func(delay time.Duration) (OutboxClaim, bool) {
		t.Helper()
		got, ok, err := st.ClaimOutboxEntry(ctx, delay, false, ana.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got, ok
	}
	stored := func(id string) models.OutboxEntry {
		t.Helper()
		entry, err := st.OutboxEntry(ctx, ana.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	refusedWhileSending := func(id string) {
		t.Helper()
		var refusal OutboxRefusal
		if _, err := st.ApproveOutboxEntry(ctx, ana.ID, id, 1); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "being sent") {
			t.Fatalf("approving an entry being sent should be refused, got %v", err)
		}
		if _, err := st.CancelOutboxEntry(ctx, ana.ID, id); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "being sent") {
			t.Fatalf("cancelling an entry being sent should be refused, got %v", err)
		}
		entry := stored(id)
		if _, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{JobID: entry.JobID, Status: models.OutboxReady}); !errors.Is(err, ErrOutboxSending) {
			t.Fatalf("composing an entry being sent should be refused, got %v", err)
		}
	}

	t.Run("a submit without a CV records no version", func(t *testing.T) {
		entry := approved("no-cv-version", false)
		got, ok := claim(0)
		if !ok || got.Entry.ID != entry.ID {
			t.Fatal("expected the entry taken")
		}
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET sent_cv_updated_at=$2 WHERE id=$1`, entry.ID, cv.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordSubmitAttempt(ctx, got, nil); err != nil {
			t.Fatal(err)
		}
		var version, attempted *time.Time
		if err := pool.QueryRow(ctx, `SELECT sent_cv_updated_at,submit_attempted_at FROM application_outbox WHERE id=$1`, entry.ID).Scan(&version, &attempted); err != nil {
			t.Fatal(err)
		}
		if version != nil || attempted == nil {
			t.Fatalf("want NULL CV version and a submit attempt, got %v, %v", version, attempted)
		}
		if err := st.FinishOutboxSend(ctx, got, false, "fake outcome"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an approval waits out the delay, then is sent once", func(t *testing.T) {
		entry := approved("sent", false)
		if _, ok := claim(time.Hour); ok {
			t.Fatal("an entry approved just now must wait out the delay")
		}
		got, ok := claim(0)
		if !ok || got.Entry.ID != entry.ID || got.Refused != "" || got.Entry.Status != models.OutboxSending || got.UserID != ana.ID {
			t.Fatalf("expected the entry taken for sending, got %+v (ok %v)", got, ok)
		}
		if _, ok := claim(0); ok {
			t.Fatal("an entry being sent must not be taken twice")
		}
		refusedWhileSending(entry.ID)
		if err := st.RecordSubmitAttempt(ctx, got, nil); err != nil {
			t.Fatal(err)
		}
		if err := st.FinishOutboxSend(ctx, got, true, "ignored"); err != nil {
			t.Fatal(err)
		}
		sent := stored(entry.ID)
		if sent.Status != models.OutboxSent || sent.SentAt == nil || sent.Error != "" {
			t.Fatalf("expected sent with a time and no error, got %+v", sent)
		}
		application, err := st.Application(ctx, ana.ID, entry.ApplicationID)
		if err != nil || application.Status != "applied" {
			t.Fatalf("a sent application should be marked applied, got %+v (%v)", application, err)
		}
		var events int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM application_events WHERE application_id=$1 AND to_status='applied'`, entry.ApplicationID).Scan(&events); err != nil || events != 1 {
			t.Fatalf("marking it applied should be recorded once, got %d (%v)", events, err)
		}
		if err := st.FinishOutboxSend(ctx, got, false, "again"); !errors.Is(err, ErrSendStopped) {
			t.Fatal("a sent entry must not be finished again")
		}
		if _, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{JobID: entry.JobID, Status: models.OutboxReady}); !errors.Is(err, ErrOutboxSent) {
			t.Fatalf("a sent entry must never be composed again, got %v", err)
		}
	})

	t.Run("a hand-back is failed with its reason, and can be prepared again", func(t *testing.T) {
		entry := approved("handback", false)
		got, ok := claim(0)
		if !ok || got.Entry.ID != entry.ID {
			t.Fatalf("expected the entry taken, got %+v", got)
		}
		reason := "The employer's form is protected by a CAPTCHA."
		if err := st.FinishOutboxSend(ctx, got, false, reason); err != nil {
			t.Fatal(err)
		}
		failed := stored(entry.ID)
		if failed.Status != models.OutboxFailed || failed.Error != reason || failed.SentAt != nil {
			t.Fatalf("expected failed with the reason, got %+v", failed)
		}
		if application, _ := st.Application(ctx, ana.ID, entry.ApplicationID); application.Status != "draft" {
			t.Fatalf("an unsent application stays where it was, got %q", application.Status)
		}
		// Nothing was posted, so preparing and approving it again sends it.
		again, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{JobID: entry.JobID, ApplicationID: entry.ApplicationID, Status: models.OutboxReady,
			Channel: models.ChannelATSForm, ATSProvider: "greenhouse", CVDocumentID: cv.ID})
		if err != nil || again.Error != "" {
			t.Fatalf("a handed-back entry should prepare again with its reason cleared, got %+v (%v)", again, err)
		}
		if _, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, again.Version); err != nil {
			t.Fatal(err)
		}
		backdate(entry.ID)
		if got, ok = claim(0); !ok || got.Refused != "" {
			t.Fatalf("a handed-back entry approved again should be sendable, got %+v", got)
		}
		if err := st.FinishOutboxSend(ctx, got, false, reason); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an entry that may have arrived is never sent again", func(t *testing.T) {
		entry := approved("posted", false)
		got, ok := claim(0)
		if !ok {
			t.Fatal("expected the entry taken")
		}
		if err := st.RecordSubmitAttempt(ctx, got, nil); err != nil {
			t.Fatal(err)
		}
		if err := st.FinishOutboxSend(ctx, got, false, "The employer's form failed (502)."); err != nil {
			t.Fatal(err)
		}
		again, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{JobID: entry.JobID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, again.Version); err != nil {
			t.Fatal(err)
		}
		backdate(entry.ID)
		// Ana's address is not verified either; that it may have arrived counts first.
		got, ok, err = st.ClaimOutboxEntry(ctx, 0, true, ana.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !ok || got.Refused != SendAttemptedBefore || got.Entry.Status != models.OutboxFailed {
			t.Fatalf("a posted entry approved again must be refused, got %+v", got)
		}
		if failed := stored(entry.ID); failed.Error != SendAttemptedBefore {
			t.Fatalf("the refusal should be the entry's error, got %q", failed.Error)
		}
	})

	t.Run("the approval is checked again when sending", func(t *testing.T) {
		excluded := approved("excluded", true)
		got, ok := claim(0)
		if !ok || got.Entry.ID != excluded.ID || got.Refused != ErrApplicationBlocked.Error() {
			t.Fatalf("a job the user's rules now exclude must not be sent, got %+v", got)
		}
		closed := approved("closed", false)
		if err := st.CloseJob(ctx, closed.JobID, "the employer removed it"); err != nil {
			t.Fatal(err)
		}
		got, ok = claim(0)
		if !ok || got.Entry.ID != closed.ID || !strings.Contains(got.Refused, "closed") {
			t.Fatalf("a closed posting must not be sent, got %+v", got)
		}
		if _, ok := claim(0); ok {
			t.Fatal("refused entries are failed, not left to be taken again")
		}
	})

	t.Run("an answer withdrawn after the approval is not sent", func(t *testing.T) {
		answer, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
			QuestionKey: "motivation", QuestionText: "Why this role?", QuestionNormalized: "why this role send " + run,
			Answer: "I like building reliable services.", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "ai", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "send-withdrawn-"+run, models.JobInput{
			Title: "Backend Engineer", Company: "Send Test " + run, Description: "Build services.", ApplyURL: "https://example.test/withdrawn-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, ATSProvider: "greenhouse", CVDocumentID: cv.ID,
			Form: map[string]any{"board": "fakeco", "job_id": "withdrawn"},
			Answers: []models.OutboxAnswer{{Field: "why", Label: "Why this role?", Type: "textarea", Required: true,
				Answer: answer.Answer, Source: "ai", NeedsReview: true, EntryID: answer.ID}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		backdate(entry.ID)
		// Withdrawn in SQL, so the entry is still approved and only the
		// sender's own check stands between it and the employer.
		if _, err := pool.Exec(ctx, `UPDATE answer_bank SET approved=false WHERE id=$1`, answer.ID); err != nil {
			t.Fatal(err)
		}
		got, ok := claim(0)
		if !ok || got.Entry.ID != entry.ID || !strings.Contains(got.Refused, "not approved") || got.Entry.Status != models.OutboxFailed {
			t.Fatalf("an entry whose answer lost its approval must not be sent, got %+v", got)
		}
	})

	t.Run("a profile answer to a question naming a place, approved before that was refused, is not sent", func(t *testing.T) {
		if err := st.SaveProfile(ctx, ana.ID, models.Profile{WorkAuthorization: "Authorized to work, no sponsorship required"}); err != nil {
			t.Fatal(err)
		}
		job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "send-place-"+run, models.JobInput{
			Title: "Backend Engineer", Company: "Send Test " + run, Description: "Build services.", ApplyURL: "https://example.test/place-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, ATSProvider: "greenhouse", CVDocumentID: cv.ID,
			Form: map[string]any{"board": "fakeco", "job_id": "place"},
			Answers: []models.OutboxAnswer{{Field: "auth", Label: "Are you authorized to work?", Type: "select", Required: true,
				Answer: "Yes", Source: "profile", Options: []string{"Yes", "No"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		backdate(entry.ID)
		// The label as an older version stored it, approved then.
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET answers=jsonb_set(answers, '{0,label}', '"Are you authorized to work in Canada?"') WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		got, ok := claim(0)
		if !ok || got.Entry.ID != entry.ID || !strings.Contains(got.Refused, "yours to answer") || got.Entry.Status != models.OutboxFailed {
			t.Fatalf("an entry answering a place question from the profile must not be sent, got %+v", got)
		}
	})

	t.Run("a CV withdrawn as the post begins comes wholly before or after it", func(t *testing.T) {
		bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		withdraw := func(approved bool) {
			t.Helper()
			if _, err := st.SetCVApproval(bounded, ana.ID, cv.ID, approved); err != nil {
				t.Fatal(err)
			}
		}
		defer withdraw(true)

		// Before: the withdrawal holds the entry, uncommitted, when the send asks.
		entry := approved("withdrawn-first", false)
		got, ok := claim(0)
		if !ok || got.Entry.ID != entry.ID {
			t.Fatalf("expected the entry taken, got %+v", got)
		}
		tx, err := pool.Begin(bounded)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(bounded, `UPDATE cv_documents SET approved=false WHERE id=$1`, cv.ID); err != nil {
			t.Fatal(err)
		}
		if err := syncCVBlocker(bounded, tx, ana.ID, models.CVDocument{ID: cv.ID, Kind: "base"}); err != nil {
			t.Fatal(err)
		}
		recorded := make(chan error, 1)
		go func() { recorded <- st.RecordSubmitAttempt(bounded, got, nil) }()
		for waiting := false; !waiting; time.Sleep(20 * time.Millisecond) {
			select {
			case err := <-recorded:
				t.Fatalf("the attempt must wait for the withdrawal, got %v", err)
			default:
			}
			if err := pool.QueryRow(bounded, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, tx.Conn().PgConn().PID()).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(bounded); err != nil {
			t.Fatal(err)
		}
		if err := <-recorded; !errors.Is(err, ErrSendStopped) {
			t.Fatalf("want the send stopped, got %v", err)
		}
		if back := stored(entry.ID); back.Status != models.OutboxNeedsReview || back.ApprovedAt != nil {
			t.Fatalf("want the entry in review, got %+v", back)
		}
		if err := st.FinishOutboxSend(bounded, got, false, "handed back"); !errors.Is(err, ErrSendStopped) {
			t.Fatalf("the stopped send must not end the entry, got %v", err)
		}
		withdraw(true)

		// After: the attempt is on record, so the entry stays with its send.
		posted := approved("posted-first", false)
		if got, ok = claim(0); !ok || got.Entry.ID != posted.ID {
			t.Fatalf("expected the entry taken, got %+v", got)
		}
		if err := st.RecordSubmitAttempt(bounded, got, nil); err != nil {
			t.Fatal(err)
		}
		withdraw(false)
		if during := stored(posted.ID); during.Status != models.OutboxSending {
			t.Fatalf("an entry being posted is past taking back, got %s", during.Status)
		}
		if err := st.RecordSubmitAttempt(bounded, got, nil); !errors.Is(err, ErrSendStopped) {
			t.Fatalf("a claim posts once, got %v", err)
		}
		if err := st.FinishOutboxSend(bounded, got, true, ""); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("the sender's claim takes a due entry of any user", func(t *testing.T) {
		// Approved thirty years ago and claimed with a twenty-year delay: no
		// other test's entry is that old, so the claim for every user takes
		// nothing of theirs.
		entry := approved("every-user", false)
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET approved_at=now()-interval '30 years' WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		got, ok, err := st.ClaimOutboxEntry(ctx, 20*365*24*time.Hour, false, "")
		if err != nil || !ok || got.Entry.ID != entry.ID || got.UserID != ana.ID || got.Entry.Status != models.OutboxSending {
			t.Fatalf("the claim for every user should take Ana's due entry, got %+v (ok %v, %v)", got, ok, err)
		}
		if err := st.FinishOutboxSend(ctx, got, false, "fake outcome"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a stopped send is written off, and says whether it may have arrived", func(t *testing.T) {
		before := approved("stopped-before", false)
		beforeClaim, ok := claim(0)
		if !ok || beforeClaim.Entry.ID != before.ID {
			t.Fatalf("expected the first entry taken, got %+v", beforeClaim)
		}
		during := approved("stopped-during", false)
		duringClaim, ok := claim(0)
		if !ok || duringClaim.Entry.ID != during.ID {
			t.Fatalf("expected the second entry taken, got %+v", duringClaim)
		}
		if err := st.RecordSubmitAttempt(ctx, duringClaim, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET updated_at=now()-interval '1 hour' WHERE id IN ($1,$2)`, before.ID, during.ID); err != nil {
			t.Fatal(err)
		}
		// Another user's send, stopped thirty years ago: a write-off limited to
		// Ana leaves it.
		bob, err := st.CreateUser(ctx, "send-bob-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		// Jobs are shared between users, so Bob's entry can use Ana's job.
		bobs, err := st.SaveOutboxEntry(ctx, bob.ID, models.OutboxEntry{JobID: before.JobID, Status: models.OutboxReady, Channel: models.ChannelATSForm})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='sending', updated_at=now()-interval '30 years' WHERE id=$1`, bobs.ID); err != nil {
			t.Fatal(err)
		}
		if n, err := st.FailStaleSends(ctx, 10*time.Minute, ana.ID); err != nil || n != 2 {
			t.Fatalf("expected both of Ana's written off, got %d (%v)", n, err)
		}
		if got, err := st.OutboxEntry(ctx, bob.ID, bobs.ID); err != nil || got.Status != models.OutboxSending {
			t.Fatalf("another user's entry must be left to its own write-off, got %+v (%v)", got, err)
		}
		// The sender's own write-off, for every user. Only this test leaves a
		// send stopped twenty years ago, so it takes nothing of other tests'.
		if n, err := st.FailStaleSends(ctx, 20*365*24*time.Hour, ""); err != nil || n < 1 {
			t.Fatalf("expected Bob's written off by the sender's write-off, got %d (%v)", n, err)
		}
		if got, err := st.OutboxEntry(ctx, bob.ID, bobs.ID); err != nil || got.Status != models.OutboxFailed || got.Error != SendInterrupted {
			t.Fatalf("the write-off for every user must take Bob's too, got %+v (%v)", got, err)
		}
		if got := stored(before.ID); got.Status != models.OutboxFailed || got.Error != SendInterrupted {
			t.Fatalf("one stopped before posting is interrupted, got %+v", got)
		}
		if got := stored(during.ID); got.Status != models.OutboxFailed || got.Error != SendOutcomeUnknown {
			t.Fatalf("one stopped after posting may have arrived, got %+v", got)
		}
		if err := st.RecordSubmitAttempt(ctx, beforeClaim, nil); !errors.Is(err, ErrSendStopped) {
			t.Fatal("an entry written off must never be posted after all")
		}
	})
}
