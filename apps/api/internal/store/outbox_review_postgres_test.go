package store

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/models"
)

// reviewed reads the entry and checks that its review and an approval agree:
// the page offers an approval on the strength of the one, and gets the other.
func (f *outboxFixture) reviewed(t *testing.T, id string) models.OutboxEntry {
	t.Helper()
	entry, err := f.st.ReviewOutboxEntry(f.ctx, f.user, id)
	if err != nil {
		t.Fatal(err)
	}
	held := len(entry.Blockers) > 0 || len(entry.Review.Refusals) > 0 || entry.Review.Rejected || entry.EarlierApplication != "" || entry.Job != nil && entry.Job.ClosedAt != nil
	var refusal OutboxRefusal
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if refusal, err = approvalRefusal(f.ctx, tx, f.user, entry); err != nil {
		t.Fatal(err)
	}
	if held != (refusal != "") {
		t.Errorf("the review holds the approval back: %v, the approval says %q\nblockers %q, review %+v", held, refusal, entry.Blockers, entry.Review)
	}
	return entry
}

func TestTheReviewSaysAllThatHoldsAnApprovalBackPostgres(t *testing.T) {
	f := newOutboxFixture(t, "review")
	bank := func(t *testing.T, question string, approved bool, scope, jobID string) models.AnswerEntry {
		t.Helper()
		saved, err := f.st.SaveAnswer(f.ctx, f.user, models.AnswerEntry{QuestionKey: "motivation", QuestionText: question, QuestionNormalized: strings.ToLower(question),
			Answer: "I like reliable services.", Scope: scope, JobID: jobID, Source: "ai", Approved: approved})
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	draft := func(field string, stored models.AnswerEntry, required bool) models.OutboxAnswer {
		return models.OutboxAnswer{Field: field, Label: stored.QuestionText, Type: "textarea", Required: required, Answer: stored.Answer, Source: "ai", NeedsReview: true, EntryID: stored.ID}
	}
	check := func(t *testing.T, entry models.OutboxEntry, drafts map[string]string, refusals ...string) {
		t.Helper()
		got := f.reviewed(t, entry.ID).Review
		states := map[string]string{}
		for field, draft := range got.Drafts {
			states[field] = draft.State
		}
		if len(got.Refusals) != len(refusals) || !maps.Equal(states, drafts) {
			t.Fatalf("refusals %q, drafts %v; want %d like %q, %v", got.Refusals, got.Drafts, len(refusals), refusals, drafts)
		}
		for i, want := range refusals {
			if !strings.Contains(got.Refusals[i], want) {
				t.Errorf("refusal %q does not say %q", got.Refusals[i], want)
			}
		}
	}
	other := f.posting(t)

	t.Run("nothing", func(t *testing.T) {
		entry := f.composed(t)
		check(t, entry, nil)
		if got := f.reviewed(t, entry.ID).Review; got.Rejected || got.ApplicationStatus != "draft" && got.ApplicationStatus != "ready" {
			t.Errorf("review %+v", got)
		}
		if _, err := f.st.ApproveOutboxEntry(f.ctx, f.user, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		check(t, entry, nil)
	})
	t.Run("drafts in each state, required or not", func(t *testing.T) {
		waiting, optional := bank(t, "Why this team?", false, models.AnswerScopeGlobal, ""), bank(t, "What do you like about reviews?", false, models.AnswerScopeGlobal, "")
		approved, reworded := bank(t, "Why this product?", true, models.AnswerScopeGlobal, ""), bank(t, "Why this trade?", true, models.AnswerScopeGlobal, "")
		elsewhere := bank(t, "Why this post?", true, models.AnswerScopeJob, other.ID)
		entry := f.composed(t, draft("a", waiting, true), draft("b", optional, false), draft("c", approved, true), draft("d", reworded, true), draft("e", elsewhere, true))
		if _, err := f.st.UpdateAnswer(f.ctx, f.user, reworded.ID, "Another reason.", true, "", ""); err != nil {
			t.Fatal(err)
		}
		check(t, entry, map[string]string{"a": models.DraftWaiting, "b": models.DraftWaiting, "c": models.DraftApproved, "d": models.DraftChanged, "e": models.DraftApproved},
			"have not approved", "You changed your answer", "approved for another job only")
	})
	t.Run("a deleted draft", func(t *testing.T) {
		gone := bank(t, "Why this place?", false, models.AnswerScopeGlobal, "")
		entry := f.composed(t, draft("a", gone, true))
		if err := f.st.DeleteAnswer(f.ctx, f.user, gone.ID); err != nil {
			t.Fatal(err)
		}
		check(t, entry, nil, "have not approved")
	})
	t.Run("a reused answer withdrawn since, and template wording", func(t *testing.T) {
		reused := bank(t, "Why this craft?", false, models.AnswerScopeGlobal, "")
		answer := draft("a", reused, false)
		answer.Source, answer.NeedsReview = "bank", false
		check(t, f.composed(t, answer, models.OutboxAnswer{Field: "b", Label: "Why us?", Type: "textarea", Required: true, Answer: "Because.", Source: "template", NeedsReview: true}),
			nil, "deleted or is no longer approved", "template wording")
	})
	t.Run("a deleted CV", func(t *testing.T) {
		for _, approved := range []bool{true, false} {
			name := f.name + "-gone"
			cv, err := f.st.SaveCV(f.ctx, f.user, models.CVDocument{Kind: "base", Filename: "gone.pdf", Format: "pdf", Approved: approved, Fingerprint: name}, []byte("%PDF-1.4 "+name))
			if err != nil {
				t.Fatal(err)
			}
			entry := f.composed(t)
			blockers := []string{}
			if !approved {
				blockers = append(blockers, BaseCVBlocker)
			}
			if _, err := f.pool.Exec(f.ctx, `UPDATE application_outbox SET cv_document_id=$2, blockers=$3 WHERE id=$1`, entry.ID, cv.ID, blockers); err != nil {
				t.Fatal(err)
			}
			if _, err := f.pool.Exec(f.ctx, `DELETE FROM cv_documents WHERE id=$1`, cv.ID); err != nil {
				t.Fatal(err)
			}
			// One thing to fix either way.
			if approved {
				check(t, entry, nil, "CV was deleted")
			} else {
				check(t, entry, nil)
			}
		}
	})
	t.Run("the user's own questions", func(t *testing.T) {
		entry := f.composed(t,
			models.OutboxAnswer{Field: "visa", Label: "Will you require visa sponsorship to work in Portugal?", Type: "text", Source: "unanswered", NeedsReview: true},
			models.OutboxAnswer{Field: "tools", Label: "Which tools do you use daily?", Type: "text", Source: "unanswered", NeedsReview: true})
		if got := f.reviewed(t, entry.ID).Review.OwnAnswers; !slices.Equal(got, []string{"visa"}) {
			t.Errorf("own answers %q", got)
		}
	})
	t.Run("a job rejected since, one applied to by hand, a closed one", func(t *testing.T) {
		entry := f.composed(t)
		if _, err := f.pool.Exec(f.ctx, `UPDATE applications SET status='applied' WHERE id=$1`, entry.ApplicationID); err != nil {
			t.Fatal(err)
		}
		// The server applies to a job once, so the open one says why it is not to be approved.
		if got := f.reviewed(t, entry.ID); got.Review.ApplicationStatus != "applied" || got.Review.Rejected || !strings.Contains(got.EarlierApplication, "already applied to this job") {
			t.Errorf("review %+v, earlier %q", got.Review, got.EarlierApplication)
		}
		if _, err := f.pool.Exec(f.ctx, `UPDATE job_matches SET rejected=true WHERE user_id=$1 AND job_id=$2`, f.user, entry.JobID); err != nil {
			t.Fatal(err)
		}
		if got := f.reviewed(t, entry.ID).Review; !got.Rejected {
			t.Errorf("review %+v", got)
		}
		closed := f.composed(t)
		if _, err := f.pool.Exec(f.ctx, `UPDATE jobs SET closed_at=now(), closed_reason='taken down' WHERE id=$1`, closed.JobID); err != nil {
			t.Fatal(err)
		}
		check(t, closed, nil)
	})
	t.Run("another user's", func(t *testing.T) {
		entry := f.composed(t)
		stranger, err := f.st.CreateUser(f.ctx, f.name+"-other@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		if got, err := f.st.ReviewOutboxEntry(f.ctx, stranger.ID, entry.ID); err == nil || got.Review != nil {
			t.Errorf("read %+v, %v", got, err)
		}
	})
}

// A failed application is called one that may have arrived only when nobody
// confirmed or refused it.
func TestTheReviewTellsAFailedSendApartPostgres(t *testing.T) {
	for name, tc := range map[string]struct{ posted, refused, tracked, want bool }{
		"stopped before the post": {tracked: true}, "no answer to the post": {posted: true, tracked: true, want: true},
		"refused by the form": {posted: true, refused: true, tracked: true}, "no answer, no application": {posted: true, want: true}, "not posted, no application": {},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOutboxFixture(t, "review-failed")
			entry := f.composed(t)
			if !tc.tracked {
				if _, err := f.pool.Exec(f.ctx, `UPDATE application_outbox SET application_id=NULL WHERE id=$1`, entry.ID); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := f.st.ApproveOutboxEntry(f.ctx, f.user, entry.ID, entry.Version); err != nil {
				t.Fatal(err)
			}
			claim, ok, err := f.st.ClaimOutboxEntry(f.ctx, 0, false, f.user)
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			if tc.posted {
				if _, err := f.pool.Exec(f.ctx, `UPDATE application_outbox SET submit_attempted_at=now() WHERE id=$1`, entry.ID); err != nil {
					t.Fatal(err)
				}
			}
			claim.NotReceived = tc.refused
			if err := f.st.FinishOutboxSend(f.ctx, claim, false, "It did not go through."); err != nil {
				t.Fatal(err)
			}
			got, err := f.st.ReviewOutboxEntry(f.ctx, f.user, entry.ID)
			if err != nil || got.Review.MayHaveArrived != tc.want || len(got.Review.Refusals) != 0 {
				t.Errorf("review %+v, %v; want %v", got.Review, err, tc.want)
			}
		})
	}
	f := newOutboxFixture(t, "review-none")
	if _, err := f.st.ReviewOutboxEntry(f.ctx, f.user, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("a missing entry reads as %v", err)
	}
}

// A send nobody answered stays one that may have arrived when the sender
// refuses the next approval before any post; one the form refused does not.
func TestAnUnansweredPostOutlivesALaterRefusalPostgres(t *testing.T) {
	for name, tc := range map[string]struct{ refused, want bool }{"no answer": {want: true}, "refused by the form": {refused: true}} {
		t.Run(name, func(t *testing.T) {
			f := newOutboxFixture(t, "review-again")
			entry := f.composed(t)
			claim := func() OutboxClaim {
				t.Helper()
				now, err := f.st.OutboxEntry(f.ctx, f.user, entry.ID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.st.ApproveOutboxEntry(f.ctx, f.user, entry.ID, now.Version); err != nil {
					t.Fatal(err)
				}
				got, ok, err := f.st.ClaimOutboxEntry(f.ctx, 0, false, f.user)
				if err != nil || !ok {
					t.Fatal(ok, err)
				}
				return got
			}
			first := claim()
			if err := f.st.RecordSubmitAttempt(f.ctx, first, nil); err != nil {
				t.Fatal(err)
			}
			first.NotReceived = tc.refused
			if err := f.st.FinishOutboxSend(f.ctx, first, false, "It did not go through."); err != nil {
				t.Fatal(err)
			}
			again := entry
			again.Status, again.Version = models.OutboxReady, 0
			if _, err := f.st.SaveOutboxEntry(f.ctx, f.user, again); err != nil {
				t.Fatal(err)
			}
			if got := claim(); got.Refused != SendAttemptedBefore || got.Entry.ApplicationID != entry.ApplicationID {
				t.Fatalf("claimed %+v", got)
			}
			got, err := f.st.ReviewOutboxEntry(f.ctx, f.user, entry.ID)
			if err != nil || got.Status != models.OutboxFailed || got.Review.MayHaveArrived != tc.want {
				t.Errorf("status %s, review %+v, %v; want %v", got.Status, got.Review, err, tc.want)
			}
		})
	}
}

// A draft is approved as the review showed it, or not at all.
func TestADraftIsApprovedOnlyAsItWasReadPostgres(t *testing.T) {
	f := newOutboxFixture(t, "review-draft")
	store := func(answer string) models.AnswerEntry {
		t.Helper()
		saved, err := f.st.SaveAnswer(f.ctx, f.user, models.AnswerEntry{QuestionKey: "motivation", QuestionText: "Why this team?", QuestionNormalized: "why this team",
			Answer: answer, Scope: models.AnswerScopeGlobal, Source: "ai"})
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	first := store("I like reliable services.")
	entry := f.composed(t, models.OutboxAnswer{Field: "why", Label: "Why this team?", Type: "textarea", Required: true, Answer: first.Answer, Source: "ai", NeedsReview: true, EntryID: first.ID})
	read := f.reviewed(t, entry.ID).Review.Drafts["why"]
	if read.State != models.DraftWaiting || !read.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf("draft %+v, stored %v", read, first.UpdatedAt)
	}
	second := store("Another reason, never read.")
	if second.ID != first.ID {
		t.Fatalf("the second draft has its own row: %s, %s", first.ID, second.ID)
	}
	if _, err := f.st.UpdateAnswerAsRead(f.ctx, f.user, first.ID, "", true, "", "", &read.UpdatedAt, nil); !errors.Is(err, ErrAnswerChanged) {
		t.Fatalf("approving the draft read first: %v", err)
	}
	now := f.reviewed(t, entry.ID).Review.Drafts["why"]
	if now.State != models.DraftChanged {
		t.Errorf("the entry's draft is %+v", now)
	}
	if got, err := f.st.UpdateAnswerAsRead(f.ctx, f.user, first.ID, "", true, "", "", &now.UpdatedAt, nil); err != nil || !got.Approved || got.Answer != second.Answer || got.Source != "ai" {
		t.Errorf("approving it as it is now: %+v, %v", got, err)
	}
	if _, err := f.st.UpdateAnswerAsRead(f.ctx, f.user, "00000000-0000-0000-0000-000000000000", "", true, "", "", &now.UpdatedAt, nil); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("a missing answer: %v", err)
	}
}

// A draft approved from an application is approved only while that application
// carries it as it was read, also when it changes at the same moment.
func TestADraftIsApprovedOnlyForTheApplicationReadPostgres(t *testing.T) {
	f := newOutboxFixture(t, "review-carried")
	stored, err := f.st.SaveAnswer(f.ctx, f.user, models.AnswerEntry{QuestionKey: "motivation", QuestionText: "Why this team?", QuestionNormalized: "why this team",
		Answer: "I like reliable services.", Scope: models.AnswerScopeGlobal, Source: "ai"})
	if err != nil {
		t.Fatal(err)
	}
	entry := f.composed(t, models.OutboxAnswer{Field: "why", Label: "Why this team?", Type: "textarea", Required: true, Answer: stored.Answer, Source: "ai", NeedsReview: true, EntryID: stored.ID},
		models.OutboxAnswer{Field: "pay", Label: "Expected pay?", Type: "text"})
	stranger, err := f.st.CreateUser(f.ctx, f.name+"-stranger@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	approve := func(user string, in CarriedIn) error {
		_, err := f.st.UpdateAnswerAsRead(f.ctx, user, stored.ID, "", true, "", "", &stored.UpdatedAt, &in)
		return err
	}
	waits := func(what string) {
		t.Helper()
		if list, err := f.st.ListAnswers(f.ctx, f.user, "approved"); err != nil || len(list) != 0 {
			t.Fatalf("%s: approved %+v, %v", what, list, err)
		}
	}
	shown := CarriedIn{ID: entry.ID, Version: entry.Version, Field: "why"}
	for what, in := range map[string]CarriedIn{"another version": {entry.ID, entry.Version + 1, "why"}, "another field": {entry.ID, entry.Version, "pay"},
		"no field": {entry.ID, entry.Version, ""}, "no application": {"nonsense", entry.Version, "why"}} {
		if err := approve(f.user, in); !errors.Is(err, ErrDraftMoved) {
			t.Errorf("%s: %v", what, err)
		}
		waits(what)
	}
	if err := approve(stranger.ID, shown); !errors.Is(err, ErrDraftMoved) {
		t.Errorf("a stranger's approval: %v", err)
	}
	waits("a stranger")

	// Changed at the same moment: the approval waits for the change, and is refused.
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	if _, err := tx.Exec(f.ctx, `UPDATE application_outbox SET answers='[]', version=version+1 WHERE id=$1`, entry.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- approve(f.user, shown) }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var waiting bool
		if err := f.pool.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, int32(tx.Conn().PgConn().PID())).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) || len(done) > 0 {
			t.Fatal("the approval did not wait for the change")
		}
	}
	if err := tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrDraftMoved) {
		t.Errorf("approved for an application that no longer carries it: %v", err)
	}
	waits("a change at the same moment")

	again := f.composed(t, entry.Answers...)
	if err := approve(f.user, CarriedIn{again.ID, again.Version, "why"}); err != nil {
		t.Errorf("as it was read: %v", err)
	}
	if got := f.reviewed(t, again.ID).Review.Drafts["why"]; got.State != models.DraftApproved {
		t.Errorf("the draft is %+v", got)
	}
}

// A job rejected since takes no other CV either.
func TestARejectedJobTakesNoOtherCVPostgres(t *testing.T) {
	f := newOutboxFixture(t, "review-cv")
	entry := f.composed(t)
	other, err := f.st.SaveCV(f.ctx, f.user, models.CVDocument{Kind: "base", Filename: "other.pdf", Format: "pdf", Approved: true, Fingerprint: f.name + "-other"}, []byte("%PDF-1.4 other "+f.name))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE job_matches SET rejected=true WHERE user_id=$1 AND job_id=$2`, f.user, entry.JobID); err != nil {
		t.Fatal(err)
	}
	var refusal OutboxRefusal
	if _, err := f.st.ChooseOutboxCV(f.ctx, f.user, entry.ID, other.ID, entry.Version); !errors.As(err, &refusal) || string(refusal) != ErrApplicationBlocked.Error() {
		t.Errorf("choosing a CV: %v", err)
	}
	if got := f.reviewed(t, entry.ID); got.CVDocumentID != entry.CVDocumentID || got.Version != entry.Version {
		t.Errorf("the entry changed: CV %s, version %d", got.CVDocumentID, got.Version)
	}
}

// A draft stored since for another question, though the two compare alike, is
// not what the application shows, so it is not approved from there.
func TestADraftStoredForAnotherQuestionIsNotApprovedPostgres(t *testing.T) {
	const plain, more = "Wie hast du von uns erfahren?", "Wie hast du von uns <und der Konkurrenz> erfahren?"
	const sponsored = "Do you need sponsorship"
	for name, x := range map[string]struct {
		shown, stored string
		want          error
	}{"less": {more, plain, ErrDraftMoved}, "more": {plain, more, ErrDraftMoved}, "same": {plain, plain, nil},
		"statement": {sponsored + "?", sponsored, ErrDraftMoved}, "statement same": {sponsored, sponsored, nil}} {
		t.Run(name, func(t *testing.T) {
			f := newOutboxFixture(t, "review-other-"+name)
			save := func(question string) models.AnswerEntry {
				stored, err := f.st.SaveAnswer(f.ctx, f.user, models.AnswerEntry{QuestionKey: answers.Classify(question), QuestionText: question, QuestionNormalized: answers.Normalize(question),
					Answer: "LinkedIn", Scope: models.AnswerScopeGlobal, Source: "ai"})
				if err != nil {
					t.Fatal(err)
				}
				return stored
			}
			first := save(x.shown)
			entry := f.composed(t, models.OutboxAnswer{Field: "source", Label: x.shown, Type: "text", Required: true, Answer: first.Answer, Source: "ai", NeedsReview: true, EntryID: first.ID})
			now := save(x.stored)
			if now.ID != first.ID {
				t.Fatal("the questions are stored apart")
			}
			state := map[bool]string{true: models.DraftWaiting, false: models.DraftChanged}[x.want == nil]
			if got := f.reviewed(t, entry.ID).Review.Drafts["source"]; got.State != state {
				t.Errorf("the draft is %q, want %q", got.State, state)
			}
			_, err := f.st.UpdateAnswerAsRead(f.ctx, f.user, now.ID, "", true, "", "", &now.UpdatedAt, &CarriedIn{entry.ID, entry.Version, "source"})
			if !errors.Is(err, x.want) {
				t.Errorf("approved: %v, want %v", err, x.want)
			}
			list, err := f.st.ListAnswers(f.ctx, f.user, "approved")
			if err != nil || len(list) != map[bool]int{true: 1}[x.want == nil] {
				t.Errorf("approved answers %+v, %v", list, err)
			}
		})
	}
}
