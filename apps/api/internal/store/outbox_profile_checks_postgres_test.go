package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"jobpilot/core/api/internal/answers"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/llm"
	"jobpilot/core/api/internal/models"
)

// outboxFixture is one invented user with a profile, an approved CV and
// applications queued for jobs of their own.
type outboxFixture struct {
	ctx  context.Context
	pool *pgxpool.Pool
	st   *Store
	user string
	cv   string
	name string
	jobs int
}

func newOutboxFixture(t *testing.T, name string) *outboxFixture {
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
	f := &outboxFixture{ctx: ctx, pool: pool, st: New(pool), name: name + "-" + time.Now().Format("20060102150405.000000")}
	user, err := f.st.CreateUser(ctx, f.name+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	f.user = user.ID
	if err := f.st.SaveProfile(ctx, f.user, janeProfile()); err != nil {
		t.Fatal(err)
	}
	cv, err := f.st.SaveCV(ctx, f.user, models.CVDocument{Kind: "base", Filename: "jane.pdf", Format: "pdf", Approved: true, Fingerprint: f.name}, []byte("%PDF-1.4 "+f.name))
	if err != nil {
		t.Fatal(err)
	}
	f.cv = cv.ID
	return f
}

// posting is a new job the user matches.
func (f *outboxFixture) posting(t *testing.T) models.Job {
	t.Helper()
	f.jobs++
	name := fmt.Sprint(f.name, "-", f.jobs)
	job, err := f.st.CreateDiscoveredJob(f.ctx, f.user, "", "", "", "", name, models.JobInput{
		Title: "Backend Engineer", Company: "Profile Checks Test " + f.name, Description: "Build services.", ApplyURL: "https://example.test/" + name,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,80)`, f.user, job.ID); err != nil {
		t.Fatal(err)
	}
	return job
}

// composed queues an application for a new job, carrying answers.
func (f *outboxFixture) composed(t *testing.T, carried ...models.OutboxAnswer) models.OutboxEntry {
	t.Helper()
	job := f.posting(t)
	application, err := f.st.CreateApplication(f.ctx, f.user, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := f.st.SaveOutboxEntry(f.ctx, f.user, models.OutboxEntry{
		JobID: job.ID, ApplicationID: application.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm,
		ATSProvider: "greenhouse", CVDocumentID: f.cv, Form: map[string]any{"board": "fakeco", "job_id": job.ID}, Answers: carried,
	})
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

// carry stores answers on an entry as an older version left them there.
func (f *outboxFixture) carry(t *testing.T, id string, carried ...models.OutboxAnswer) {
	t.Helper()
	raw, err := json.Marshal(carried)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE application_outbox SET answers=$2::jsonb WHERE id=$1`, id, string(raw)); err != nil {
		t.Fatal(err)
	}
}

// approved is an entry approved a minute ago, then left carrying answers.
func (f *outboxFixture) approved(t *testing.T, carried ...models.OutboxAnswer) models.OutboxEntry {
	t.Helper()
	entry := f.composed(t)
	if _, err := f.st.ApproveOutboxEntry(f.ctx, f.user, entry.ID, entry.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE application_outbox SET approved_at=approved_at-interval '1 minute' WHERE id=$1`, entry.ID); err != nil {
		t.Fatal(err)
	}
	f.carry(t, entry.ID, carried...)
	return entry
}

func (f *outboxFixture) status(t *testing.T, id string) models.OutboxEntry {
	t.Helper()
	entry, err := f.st.OutboxEntry(f.ctx, f.user, id)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

// A location gate is the same kind of question for every place, so the bank
// offers the answer to one as a similar answer to another. The resolver does
// not take it, and an application that carries one is refused at approval, at
// the sender's claim and before the post.
func TestLocationGateTakesNoSimilarAnswerAgainstPostgres(t *testing.T) {
	f := newOutboxFixture(t, "gate-similar")
	ctx, st := f.ctx, f.st
	service := &answers.Service{Bank: st, LLM: llm.New(nil, nil, 0, 0)}
	job := f.posting(t)
	yesNo := []string{"Yes", "No"}
	const lisbon, bangalore = "Are you based in Lisbon?", "Are you based in Bangalore?"

	own, err := st.SaveAnswer(ctx, f.user, models.AnswerEntry{
		QuestionKey: answers.Classify(lisbon), QuestionText: lisbon, QuestionNormalized: answers.Normalize(lisbon),
		Answer: "Yes", RoleFamily: answers.RoleFamily(job.Title), Scope: models.AnswerScopeGlobal, Source: "human", Approved: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The bank does offer it for any other gate.
	offered, err := st.CandidateAnswers(ctx, f.user, answers.Classify(bangalore), answers.RoleFamily(job.Title), job.ID, 10)
	if err != nil || !slices.ContainsFunc(offered, func(e models.AnswerEntry) bool { return e.ID == own.ID }) {
		t.Fatalf("the bank does not offer the answer as a similar one: %+v, %v", offered, err)
	}

	subject := answers.Subject{Profile: janeProfile(), Job: job}
	for _, question := range []string{bangalore, "Are you currently located in Greater Lisbon?", "Do you live in Lisboa?", "Are you based in Paris, France?"} {
		for _, options := range [][]string{nil, yesNo} {
			kind := ""
			if len(options) > 0 {
				kind = "select"
			}
			r, err := service.Resolve(ctx, f.user, answers.Question{Text: question, Kind: kind, Options: options}, subject)
			if err != nil || r.Answer != "" || r.Source != answers.SourceUnanswered || r.EntryID != "" || r.Approved {
				t.Errorf("%q (options %q): want it left unanswered, got %q from %q (entry %q), %v", question, options, r.Answer, r.Source, r.EntryID, err)
			}
		}
	}
	// Its own question it still answers, where the profile says nothing.
	nowhere := subject
	nowhere.Profile.Location = ""
	if r, err := service.Resolve(ctx, f.user, answers.Question{Text: lisbon, Kind: "select", Options: yesNo}, nowhere); err != nil || r.Answer != "Yes" || r.Source != answers.SourceBank || r.EntryID != own.ID {
		t.Errorf("%q: want the user's own Yes from the bank, got %+v, %v", lisbon, r, err)
	}

	similar := models.OutboxAnswer{Field: "q", Label: bangalore, Type: "select", Options: yesNo, Required: true, Answer: "Yes", Source: answers.SourceBankSimilar, EntryID: own.ID}
	const why = "names a place"

	entry := f.composed(t, similar)
	var refusal OutboxRefusal
	if _, err := st.ApproveOutboxEntry(ctx, f.user, entry.ID, entry.Version); !errors.As(err, &refusal) || !strings.Contains(err.Error(), why) {
		t.Errorf("approving: want a refusal containing %q, got %v", why, err)
	}
	if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
		t.Fatal(err)
	}

	entry = f.approved(t, similar)
	got, ok, err := st.ClaimOutboxEntry(ctx, 0, false, f.user)
	if err != nil || !ok || got.Entry.ID != entry.ID || !strings.Contains(got.Refused, why) || got.Entry.Status != models.OutboxFailed {
		t.Fatalf("the claim: want it failed with %q, got %+v, %v, %v", why, got, ok, err)
	}

	entry = f.approved(t)
	got, ok, err = st.ClaimOutboxEntry(ctx, 0, false, f.user)
	if err != nil || !ok || got.Entry.ID != entry.ID || got.Refused != "" {
		t.Fatalf("want the entry taken for sending, got %+v, %v, %v", got, ok, err)
	}
	f.carry(t, entry.ID, similar)
	if err := st.RecordSubmitAttempt(ctx, got, nil); !errors.Is(err, ErrSendStopped) {
		t.Errorf("the post: want the send stopped, got %v", err)
	}
	if stored := f.status(t, entry.ID); stored.Status != models.OutboxNeedsReview || !slices.Contains(stored.Notices, AnswerWithdrawnNotice) {
		t.Errorf("the post: want the entry back in review with the notice, got %q, %q", stored.Status, stored.Notices)
	}
}

// An answer to a similar question stands only while the work authorization
// statement does not speak against it: an application prepared before it did is
// refused at approval, at the sender's claim and before the post, and one that
// carries the user's answer to the very question is not.
func TestAStatementTakesBackASimilarAnswerAgainstPostgres(t *testing.T) {
	f := newOutboxFixture(t, "statement-similar")
	ctx, st := f.ctx, f.st
	yesNo := []string{"Yes", "No"}
	const why, other = "is yours to answer", "was saved for a question worded differently"
	state := func(statement string) {
		t.Helper()
		p := janeProfile()
		p.WorkAuthorization = statement
		if err := st.SaveProfile(ctx, f.user, p); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ asked, saved, answer, before, after string }{
		{"Are you authorized to work here?", "Do you have the right to work?", "Yes", "EU citizen", "Not authorized to work"},
		{"Will you now or in the future require sponsorship for a visa?", "Do you need visa sponsorship?", "No", "EU citizen", "Requires sponsorship"},
	} {
		save := func(text, answer string) string {
			t.Helper()
			saved, err := st.SaveAnswer(ctx, f.user, models.AnswerEntry{
				QuestionKey: answers.Classify(text), QuestionText: text, QuestionNormalized: answers.Normalize(text),
				Answer: answer, RoleFamily: answers.RoleFamily("Backend Engineer"), Scope: models.AnswerScopeGlobal, Source: "human", Approved: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			return saved.ID
		}
		similar := models.OutboxAnswer{Field: "q", Label: c.asked, Type: "select", Options: yesNo, Required: true, Answer: c.answer, Source: answers.SourceBankSimilar, EntryID: save(c.saved, c.answer)}
		own := similar
		own.Source, own.EntryID = answers.SourceBank, save(c.asked, c.answer)

		state(c.before)
		entry := f.composed(t, similar)
		if _, err := st.ApproveOutboxEntry(ctx, f.user, entry.ID, entry.Version); err != nil {
			t.Errorf("%q, %q: approving: %v", c.asked, c.before, err)
		}
		if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
			t.Fatal(err)
		}

		state(c.after)
		entry = f.composed(t, similar)
		var refusal OutboxRefusal
		if _, err := st.ApproveOutboxEntry(ctx, f.user, entry.ID, entry.Version); !errors.As(err, &refusal) || !strings.Contains(err.Error(), why) {
			t.Errorf("%q: approving: want a refusal containing %q, got %v", c.asked, why, err)
		}
		if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
			t.Fatal(err)
		}

		entry = f.approved(t, similar)
		got, ok, err := st.ClaimOutboxEntry(ctx, 0, false, f.user)
		if err != nil || !ok || got.Entry.ID != entry.ID || !strings.Contains(got.Refused, why) || got.Entry.Status != models.OutboxFailed {
			t.Fatalf("%q: the claim: want it failed with %q, got %+v, %v, %v", c.asked, why, got, ok, err)
		}

		entry = f.approved(t, own)
		got, ok, err = st.ClaimOutboxEntry(ctx, 0, false, f.user)
		if err != nil || !ok || got.Entry.ID != entry.ID || got.Refused != "" {
			t.Fatalf("%q: want the user's own answer taken for sending, got %+v, %v, %v", c.asked, got, ok, err)
		}
		f.carry(t, entry.ID, similar)
		if err := st.RecordSubmitAttempt(ctx, got, nil); !errors.Is(err, ErrSendStopped) {
			t.Errorf("%q: the post: want the send stopped, got %v", c.asked, err)
		}

		// The user's own answer goes all the way, and a draft stands only when
		// it was approved for this very text.
		entry = f.composed(t, own)
		if _, err := st.ApproveOutboxEntry(ctx, f.user, entry.ID, entry.Version); err != nil {
			t.Errorf("%q: approving the user's own answer: %v", c.asked, err)
		}
		if _, err := f.pool.Exec(ctx, `UPDATE application_outbox SET approved_at=approved_at-interval '1 minute' WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		got, ok, err = st.ClaimOutboxEntry(ctx, 0, false, f.user)
		if err != nil || !ok || got.Entry.ID != entry.ID || got.Refused != "" {
			t.Fatalf("%q: want the user's own answer taken for sending, got %+v, %v, %v", c.asked, got, ok, err)
		}
		if err := st.RecordSubmitAttempt(ctx, got, nil); err != nil {
			t.Errorf("%q: the post of the user's own answer: %v", c.asked, err)
		}
		for _, required := range []bool{true, false} {
			draft := own
			draft.Source, draft.NeedsReview, draft.Required = answers.SourceAI, true, required
			entry = f.composed(t, draft)
			if _, err := st.ApproveOutboxEntry(ctx, f.user, entry.ID, entry.Version); err != nil {
				t.Errorf("%q: a draft approved for this text (required %v): %v", c.asked, required, err)
			}
			if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
				t.Fatal(err)
			}
			if moved := save(strings.TrimSuffix(c.asked, "?"), c.answer); moved != own.EntryID {
				t.Fatal("the two wordings are stored apart")
			}
			entry = f.composed(t, draft)
			if _, err := st.ApproveOutboxEntry(ctx, f.user, entry.ID, entry.Version); !errors.As(err, &refusal) || !strings.Contains(err.Error(), other) {
				t.Errorf("%q: a draft approved for another text (required %v): want a refusal containing %q, got %v", c.asked, required, other, err)
			}
			if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
				t.Fatal(err)
			}
			save(c.asked, c.answer)
		}
		if _, err := f.pool.Exec(ctx, `UPDATE answer_bank SET approved=false WHERE id=$1`, own.EntryID); err != nil {
			t.Fatal(err)
		}
		draft := own
		draft.Source, draft.NeedsReview, draft.Required = answers.SourceAI, true, false
		for _, id := range []string{own.EntryID, "", "00000000-0000-4000-8000-000000000000"} {
			draft.EntryID = id
			entry = f.composed(t, draft)
			if _, err := st.ApproveOutboxEntry(ctx, f.user, entry.ID, entry.Version); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "drafted for you") {
				t.Errorf("%q: an optional draft not approved (entry %q): want a refusal, got %v", c.asked, id, err)
			}
			if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A profile write and a decision that reads the profile wait for each other:
// approving, recording the post and carrying an answer's change into an
// approved entry wait for an open write and then see it, the sender's claim
// leaves the entry for its next round, and a write waits for an open decision.
func TestProfileWritesAndOutboxDecisionsWaitForEachOtherAgainstPostgres(t *testing.T) {
	f := newOutboxFixture(t, "profile-lock")
	ctx, st := f.ctx, f.st
	answer := models.OutboxAnswer{Field: "q", Label: "Are you authorized to work here?", Type: "select", Options: []string{"Yes", "No"},
		Required: true, Answer: "Yes", Source: answers.SourceProfile}

	// writing opens a profile write that takes the statement away, and leaves
	// it open.
	var open pgx.Tx
	writing := func(t *testing.T) pgx.Tx {
		t.Helper()
		tx, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		open = tx
		if _, err := tx.Exec(ctx, profileLockSQL, f.user); err != nil {
			t.Fatal(err)
		}
		changed := janeProfile()
		changed.WorkAuthorization = ""
		if err := (&profileStore{tx}).SaveProfile(ctx, f.user, changed); err != nil {
			t.Fatal(err)
		}
		return tx
	}
	restore := func(t *testing.T) {
		t.Helper()
		if open != nil {
			_ = open.Rollback(ctx)
		}
		if err := st.SaveProfile(ctx, f.user, janeProfile()); err != nil {
			t.Fatal(err)
		}
	}
	// waits fails unless the call behind done is held up by this user's
	// profile lock, and is still held up a moment later. Other tests share the
	// server, so only that lock's own key is looked for.
	waits := func(t *testing.T, done <-chan error, what string) {
		t.Helper()
		pause := 50 * time.Millisecond
		for deadline := time.Now().Add(5 * time.Second); ; {
			var waiting int
			if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks l,
					(SELECT hashtextextended('profile:' || $1::text, 0) AS key) profile
				WHERE l.locktype='advisory' AND NOT l.granted AND l.objsubid=1
					AND l.database=(SELECT oid FROM pg_database WHERE datname=current_database())
					AND l.classid::bigint=(profile.key >> 32) & 4294967295 AND l.objid::bigint=profile.key & 4294967295`, f.user).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting > 0 {
				pause = 300 * time.Millisecond
			}
			select {
			case err := <-done:
				t.Fatalf("%s did not wait for the open transaction: it returned %v", what, err)
			case <-time.After(pause):
			}
			if waiting > 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s is neither done nor waiting for a lock", what)
			}
		}
	}
	finished := func(t *testing.T, done <-chan error, what string) error {
		t.Helper()
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			t.Fatalf("%s did not finish once the transaction ended", what)
			return nil
		}
	}

	t.Run("approving waits for an open write and sees it", func(t *testing.T) {
		defer restore(t)
		entry := f.composed(t, answer)
		write := writing(t)
		done := make(chan error, 1)
		go func() {
			_, err := st.ApproveOutboxEntry(ctx, f.user, entry.ID, entry.Version)
			done <- err
		}()
		waits(t, done, "the approval")
		if err := write.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		var refusal OutboxRefusal
		if err := finished(t, done, "the approval"); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "no longer") {
			t.Errorf("want the approval refused by the profile as written, got %v", err)
		}
		if stored := f.status(t, entry.ID); stored.Status == models.OutboxApproved {
			t.Error("the entry is approved on a statement the profile no longer holds")
		}
		if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("the claim leaves the entry while a write is open, and sees the write after it", func(t *testing.T) {
		defer restore(t)
		entry := f.approved(t, answer)
		write := writing(t)
		brief, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if got, ok, err := st.ClaimOutboxEntry(brief, 0, false, f.user); err != nil || ok {
			t.Fatalf("want nothing taken while the profile is being written, got %+v, %v, %v", got, ok, err)
		}
		if stored := f.status(t, entry.ID); stored.Status != models.OutboxApproved {
			t.Fatalf("the entry left alone is %q, want it still approved", stored.Status)
		}
		if err := write.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		got, ok, err := st.ClaimOutboxEntry(ctx, 0, false, f.user)
		if err != nil || !ok || got.Entry.ID != entry.ID || !strings.Contains(got.Refused, "no longer") || got.Entry.Status != models.OutboxFailed {
			t.Errorf("want the entry failed by the profile as written, got %+v, %v, %v", got, ok, err)
		}
	})

	t.Run("recording the post waits for an open write and sees it", func(t *testing.T) {
		defer restore(t)
		entry := f.approved(t, answer)
		got, ok, err := st.ClaimOutboxEntry(ctx, 0, false, f.user)
		if err != nil || !ok || got.Entry.ID != entry.ID || got.Refused != "" {
			t.Fatalf("want the entry taken for sending, got %+v, %v, %v", got, ok, err)
		}
		write := writing(t)
		done := make(chan error, 1)
		go func() { done <- st.RecordSubmitAttempt(ctx, got, nil) }()
		waits(t, done, "recording the post")
		if err := write.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := finished(t, done, "recording the post"); !errors.Is(err, ErrSendStopped) {
			t.Errorf("want the send stopped by the profile as written, got %v", err)
		}
		stored := f.status(t, entry.ID)
		if stored.Status != models.OutboxNeedsReview || !slices.Contains(stored.Notices, AnswerWithdrawnNotice) {
			t.Errorf("want the entry back in review with the notice, got %q, %q", stored.Status, stored.Notices)
		}
		if stored.Status == models.OutboxSending {
			if err := st.FinishOutboxSend(ctx, got, false, "test outcome"); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("an answer change reaching an approved entry waits for an open write and sees it", func(t *testing.T) {
		defer restore(t)
		const question = "Why do you want this role?"
		saved, err := st.SaveAnswer(ctx, f.user, models.AnswerEntry{
			QuestionKey: answers.Classify(question), QuestionText: question, QuestionNormalized: answers.Normalize(question),
			Answer: "Because of the work.", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "human", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		// The profile answer as an older version stored it, tied to a bank answer.
		tied := answer
		tied.EntryID = saved.ID
		entry := f.approved(t, tied)
		write := writing(t)
		done := make(chan error, 1)
		go func() {
			_, err := st.UpdateAnswer(ctx, f.user, saved.ID, "Because of the work.", true, "", "")
			done <- err
		}()
		waits(t, done, "the answer change")
		if err := write.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := finished(t, done, "the answer change"); err != nil {
			t.Errorf("the answer change failed after waiting: %v", err)
		}
		if stored := f.status(t, entry.ID); stored.Status != models.OutboxNeedsReview || !slices.Contains(stored.Notices, AnswerWithdrawnNotice) {
			t.Errorf("want the entry back in review by the profile as written, got %q, %q", stored.Status, stored.Notices)
		}
		if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a write rolled back changes nothing", func(t *testing.T) {
		defer restore(t)
		entry := f.composed(t, answer)
		write := writing(t)
		done := make(chan error, 1)
		go func() {
			_, err := st.ApproveOutboxEntry(ctx, f.user, entry.ID, entry.Version)
			done <- err
		}()
		waits(t, done, "the approval")
		if err := write.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		if err := finished(t, done, "the approval"); err != nil {
			t.Errorf("want the approval given on the profile as it stands, got %v", err)
		}
		if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a write waits for an open decision, and decisions do not wait for each other", func(t *testing.T) {
		defer restore(t)
		deciding, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer deciding.Rollback(ctx)
		if _, err := deciding.Exec(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('profile:' || $1::text, 0))`, f.user); err != nil {
			t.Fatal(err)
		}
		entry := f.composed(t, answer)
		brief, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if approved, err := st.ApproveOutboxEntry(brief, f.user, entry.ID, entry.Version); err != nil || approved.Status != models.OutboxApproved {
			t.Fatalf("another decision: want the entry approved at once, got %q, %v", approved.Status, err)
		}
		if _, err := st.CancelOutboxEntry(ctx, f.user, entry.ID); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			changed := janeProfile()
			changed.WorkAuthorization = ""
			done <- st.SaveProfile(ctx, f.user, changed)
		}()
		waits(t, done, "the profile write")
		if err := deciding.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := finished(t, done, "the profile write"); err != nil {
			t.Errorf("the profile write failed after waiting: %v", err)
		}
	})
}
