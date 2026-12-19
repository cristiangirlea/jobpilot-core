package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/answers"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

// An approval covers the answers as the bank held them then. When a bank
// answer an approved entry carries is withdrawn, edited, narrowed to another
// job or deleted, the entry goes back to review with a notice, as it does when
// its CV loses approval; a change that leaves the answer as approved leaves the
// entry approved. Runs on a migrated database named by
// JOBPILOT_TEST_DATABASE_URL, and is skipped without one.
func TestAnswerChangesReachApprovedEntriesAgainstPostgres(t *testing.T) {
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
	ana, err := st.CreateUser(ctx, "answers-ana-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	cv, err := st.SaveCV(ctx, ana.ID, models.CVDocument{Kind: "base", Filename: "ana.pdf", Format: "pdf", Approved: true, Fingerprint: "answers-" + run}, []byte("%PDF-1.4 ana"))
	if err != nil {
		t.Fatal(err)
	}
	newJob := func(t *testing.T, name string) models.Job {
		t.Helper()
		job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "answers-"+name+"-"+run, models.JobInput{
			Title: "Backend Engineer", Company: "Answers Test " + run, Description: "Build services.", ApplyURL: "https://example.test/" + name + "-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	// banked saves an approved AI answer for every job.
	banked := func(t *testing.T, question string) models.AnswerEntry {
		t.Helper()
		entry, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
			QuestionKey: "motivation", QuestionText: question, QuestionNormalized: strings.ToLower(question) + " " + run,
			Answer: "I like building reliable services.", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "ai", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	carrying := func(label string, answer models.AnswerEntry, required bool) models.OutboxAnswer {
		return models.OutboxAnswer{Field: label, Label: label, Type: "textarea", Required: required, Answer: answer.Answer, Source: "ai", NeedsReview: true, EntryID: answer.ID}
	}
	// approved composes and approves an entry for a new job carrying answers.
	approved := func(t *testing.T, name string, answers ...models.OutboxAnswer) models.OutboxEntry {
		t.Helper()
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: newJob(t, name).ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID, Answers: answers,
		})
		if err != nil {
			t.Fatal(err)
		}
		if entry, err = st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return entry
	}
	stored := func(t *testing.T, id string) models.OutboxEntry {
		t.Helper()
		entry, err := st.OutboxEntry(ctx, ana.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	backInReview := func(t *testing.T, what string, id string) models.OutboxEntry {
		t.Helper()
		entry := stored(t, id)
		if entry.Status != models.OutboxNeedsReview || entry.ApprovedAt != nil || len(entry.Blockers) != 0 {
			t.Fatalf("%s: the approved entry must go back to review, got status %s, approved %v, blockers %q", what, entry.Status, entry.ApprovedAt, entry.Blockers)
		}
		if !slices.Contains(entry.Notices, AnswerWithdrawnNotice) {
			t.Fatalf("%s: the entry must say why it went back, got notices %q", what, entry.Notices)
		}
		return entry
	}
	stillApproved := func(t *testing.T, what string, id string) {
		t.Helper()
		if entry := stored(t, id); entry.Status != models.OutboxApproved || entry.ApprovedAt == nil || slices.Contains(entry.Notices, AnswerWithdrawnNotice) {
			t.Fatalf("%s: the entry must stay approved, got status %s, notices %q", what, entry.Status, entry.Notices)
		}
	}
	refused := func(t *testing.T, what, id, wantIn string) {
		t.Helper()
		var refusal OutboxRefusal
		if _, err := st.ApproveOutboxEntry(ctx, ana.ID, id, 1); !errors.As(err, &refusal) || !strings.Contains(err.Error(), wantIn) {
			t.Fatalf("%s: approving again must be refused with %q, got %v", what, wantIn, err)
		}
	}

	t.Run("a withdrawn approval sends the entry back, and approving both again works", func(t *testing.T) {
		answer := banked(t, "Why this role?")
		entry := approved(t, "withdrawn", carrying("Why this role?", answer, true))
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		backInReview(t, "a withdrawn answer", entry.ID)
		refused(t, "a withdrawn answer", entry.ID, "not approved")
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", true, "", ""); err != nil {
			t.Fatal(err)
		}
		again, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version)
		if err != nil || again.Status != models.OutboxApproved {
			t.Fatalf("with the answer approved again, the entry approves again: %+v, %v", again, err)
		}
		// Withdrawn a second time, the notice is not repeated.
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		if back := backInReview(t, "withdrawn twice", entry.ID); len(slices.DeleteFunc(slices.Clone(back.Notices), func(n string) bool { return n != AnswerWithdrawnNotice })) != 1 {
			t.Fatalf("the notice must appear once, got %q", back.Notices)
		}
	})

	t.Run("an edited answer sends the entry back", func(t *testing.T) {
		answer := banked(t, "What would you build first?")
		entry := approved(t, "edited", carrying("Build first?", answer, true))
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "Something else entirely.", true, "", ""); err != nil {
			t.Fatal(err)
		}
		backInReview(t, "an edited answer", entry.ID)
		refused(t, "an edited answer", entry.ID, "You changed your answer")
	})

	t.Run("a draft never replaces the approved answer, and the entry stays approved", func(t *testing.T) {
		answer := banked(t, "Why this team?")
		entry := approved(t, "overwritten", carrying("Why this team?", answer, true))
		over := answer
		over.Answer, over.Approved = "A newer draft nobody has read.", false
		if _, err := st.SaveDraftAnswer(ctx, ana.ID, over); !errors.Is(err, ErrAnswerKept) {
			t.Fatalf("a draft over an approved answer must be refused, got %v", err)
		}
		stillApproved(t, "an answer a draft did not replace", entry.ID)
	})

	t.Run("an answer narrowed to another job sends the entry back", func(t *testing.T) {
		answer := banked(t, "When can you start?")
		entry := approved(t, "narrowed", carrying("Start?", answer, true))
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", true, models.AnswerScopeJob, newJob(t, "narrowed-elsewhere").ID); err != nil {
			t.Fatal(err)
		}
		backInReview(t, "an answer narrowed to another job", entry.ID)
		refused(t, "an answer narrowed to another job", entry.ID, "another job only")
	})

	t.Run("a deleted answer sends the entry back", func(t *testing.T) {
		answer := banked(t, "What is your notice period?")
		entry := approved(t, "deleted", carrying("Notice?", answer, true))
		// Spelled in upper case, as a path may spell it: it still names the
		// row, and the entries carry the stored spelling.
		if err := st.DeleteAnswer(ctx, ana.ID, strings.ToUpper(answer.ID)); err != nil {
			t.Fatal(err)
		}
		backInReview(t, "a deleted answer", entry.ID)
		refused(t, "a deleted answer", entry.ID, "not approved")
	})

	t.Run("every approved entry carrying the answer goes back, backup drafts too", func(t *testing.T) {
		answer := banked(t, "What do you know about us?")
		first := approved(t, "shared-first", carrying("About us?", answer, true))
		backup := carrying("About us?", answer, true)
		backup.Source = "ai_backup"
		second := approved(t, "shared-backup", backup)
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		backInReview(t, "the first entry sharing the answer", first.ID)
		backInReview(t, "the entry carrying it as a backup draft", second.ID)
	})

	t.Run("changes that leave the approval standing leave the entry approved", func(t *testing.T) {
		answer := banked(t, "Where are you based?")
		other := banked(t, "Do you need a visa?")
		optional := banked(t, "Anything else?")
		entry := approved(t, "kept", carrying("Based?", answer, true), carrying("Anything else?", optional, false))
		// Approved again with the same wording, and kept for every job.
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", true, "", ""); err != nil {
			t.Fatal(err)
		}
		// Narrowed to this entry's own job.
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", true, models.AnswerScopeJob, entry.JobID); err != nil {
			t.Fatal(err)
		}
		// Saved again with the same wording, as a resolver does.
		if _, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
			QuestionKey: "motivation", QuestionText: "Where are you based?", QuestionNormalized: "where are you based? " + run,
			Answer: answer.Answer + "\n", RoleFamily: "backend", Scope: models.AnswerScopeJob, JobID: entry.JobID, Source: "ai", Approved: true,
		}); err != nil {
			t.Fatal(err)
		}
		// Another answer, and an optional one the sender leaves out unless approved.
		if _, err := st.UpdateAnswer(ctx, ana.ID, other.ID, "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpdateAnswer(ctx, ana.ID, optional.ID, "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		stillApproved(t, "unchanged and unrelated answers", entry.ID)
	})

	t.Run("entries that are not approved are left as they are", func(t *testing.T) {
		answer := banked(t, "What motivates you?")
		ready, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: newJob(t, "ready").ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID,
			Answers: []models.OutboxAnswer{carrying("Motivation?", answer, true)},
		})
		if err != nil {
			t.Fatal(err)
		}
		sent := approved(t, "sent", carrying("Motivation?", answer, true))
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='sent', sent_at=now() WHERE id=$1`, sent.ID); err != nil {
			t.Fatal(err)
		}
		// Its post has begun, so it may already have reached the employer.
		sending := approved(t, "sending", carrying("Motivation?", answer, true))
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='sending', submit_attempted_at=now() WHERE id=$1`, sending.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		if got := stored(t, ready.ID); got.Status != models.OutboxReady || len(got.Notices) != 0 {
			t.Fatalf("a ready entry waits for approval as before, got %s with %q", got.Status, got.Notices)
		}
		if got := stored(t, sent.ID); got.Status != models.OutboxSent || len(got.Notices) != 0 {
			t.Fatalf("a sent entry is history, got %s with %q", got.Status, got.Notices)
		}
		if got := stored(t, sending.ID); got.Status != models.OutboxSending || len(got.Notices) != 0 {
			t.Fatalf("an entry being posted is past taking back, got %s with %q", got.Status, got.Notices)
		}
	})

	t.Run("an answer withdrawn during an approval still sends the entry back", func(t *testing.T) {
		bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		answer := banked(t, "What do you value in a team?")
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: newJob(t, "raced").ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID,
			Answers: []models.OutboxAnswer{carrying("Value?", answer, true)},
		})
		if err != nil {
			t.Fatal(err)
		}
		// An approval in flight, holding what ApproveOutboxEntry holds: the
		// entry locked, the answer read under a share lock, the status set.
		approving, err := pool.Begin(bounded)
		if err != nil {
			t.Fatal(err)
		}
		defer approving.Rollback(ctx)
		for _, step := range []struct{ sql, id string }{
			{`SELECT 1 FROM application_outbox WHERE id=$1 FOR UPDATE`, entry.ID},
			{`SELECT 1 FROM answer_bank WHERE id=$1 FOR SHARE`, answer.ID},
			{`UPDATE application_outbox SET status='approved', approved_at=now() WHERE id=$1`, entry.ID},
		} {
			if _, err := approving.Exec(bounded, step.sql, step.id); err != nil {
				t.Fatal(err)
			}
		}
		var holder int
		if err := approving.QueryRow(bounded, `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
			t.Fatal(err)
		}
		withdrawn := make(chan error, 1)
		go func() {
			_, err := st.UpdateAnswer(bounded, ana.ID, answer.ID, "", false, "", "")
			withdrawn <- err
		}()
		for waiting := false; !waiting; {
			select {
			case err := <-withdrawn:
				t.Fatalf("the withdrawal must wait for the approval in flight, but it finished: %v", err)
			case <-time.After(20 * time.Millisecond):
			}
			if err := pool.QueryRow(bounded, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid)))`, holder).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
		}
		if err := approving.Commit(bounded); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-withdrawn:
			if err != nil {
				t.Fatal(err)
			}
		case <-bounded.Done():
			t.Fatal("timed out waiting for the withdrawal")
		}
		backInReview(t, "an answer withdrawn during the approval", entry.ID)
	})

	// reused carries a bank answer as the resolver reuses one: approved
	// already, so not held for review, and sent whether required or not.
	reused := func(label string, answer models.AnswerEntry, source string, required bool) models.OutboxAnswer {
		return models.OutboxAnswer{Field: label, Label: label, Type: "textarea", Required: required, Answer: answer.Answer, Source: source, EntryID: answer.ID}
	}

	t.Run("answers reused from the bank are checked again, required or not", func(t *testing.T) {
		changes := []struct {
			name, refusal string
			change        func(t *testing.T, answer models.AnswerEntry)
		}{
			{"edited", "You changed your answer", func(t *testing.T, answer models.AnswerEntry) {
				if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "Something else entirely.", true, "", ""); err != nil {
					t.Fatal(err)
				}
			}},
			{"withdrawn", "no longer approved", func(t *testing.T, answer models.AnswerEntry) {
				if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", false, "", ""); err != nil {
					t.Fatal(err)
				}
			}},
			{"narrowed to another job", "another job only", func(t *testing.T, answer models.AnswerEntry) {
				if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", true, models.AnswerScopeJob, newJob(t, "elsewhere-"+answer.ID).ID); err != nil {
					t.Fatal(err)
				}
			}},
			{"deleted", "no longer approved", func(t *testing.T, answer models.AnswerEntry) {
				if err := st.DeleteAnswer(ctx, ana.ID, answer.ID); err != nil {
					t.Fatal(err)
				}
			}},
		}
		for _, source := range []string{"bank", "bank_similar"} {
			for _, required := range []bool{true, false} {
				for _, c := range changes {
					name := fmt.Sprintf("%s %s, required %v", c.name, source, required)
					t.Run(name, func(t *testing.T) {
						answer := banked(t, "Reused "+name+"?")
						entry := approved(t, "reused-"+strings.ReplaceAll(name, " ", "-"), reused("Reused?", answer, source, required))
						c.change(t, answer)
						backInReview(t, name, entry.ID)
						refused(t, name, entry.ID, c.refusal)
					})
				}
			}
		}
	})

	t.Run("a reused select answer is compared as the option it was given", func(t *testing.T) {
		answer := banked(t, "Can you work on site?")
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "yes", true, "", ""); err != nil {
			t.Fatal(err)
		}
		onsite := models.OutboxAnswer{Field: "onsite", Label: "On site?", Type: "select", Options: []string{"Yes", "No"}, Required: true, Answer: "Yes", Source: "bank", EntryID: answer.ID}
		entry := approved(t, "reused-select", onsite)
		// Saved again in other words that still give the same option.
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "YES", true, "", ""); err != nil {
			t.Fatal(err)
		}
		stillApproved(t, "the same option in other words", entry.ID)
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "No", true, "", ""); err != nil {
			t.Fatal(err)
		}
		backInReview(t, "another option", entry.ID)
		refused(t, "another option", entry.ID, "You changed your answer")
	})

	t.Run("a reused answer narrowed to another kind of role sends the entry back", func(t *testing.T) {
		for _, source := range []string{"bank", "bank_similar"} {
			t.Run(source, func(t *testing.T) {
				answer, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
					QuestionKey: "motivation", QuestionText: "Why frontend?", QuestionNormalized: "why frontend? " + source + " " + run,
					Answer: "I like building interfaces.", RoleFamily: "frontend", Scope: models.AnswerScopeGlobal, Source: "human", Approved: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				entry := approved(t, "reused-family-"+source, reused("Why?", answer, source, false))
				if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", true, models.AnswerScopeRoleFamily, ""); err != nil {
					t.Fatal(err)
				}
				backInReview(t, "narrowed to frontend roles", entry.ID)
				refused(t, "narrowed to frontend roles", entry.ID, "no longer one the answer bank offers")
			})
		}
	})

	t.Run("a similar answer whose job no longer shares its stack cannot be approved", func(t *testing.T) {
		// Kept for frontend roles and reused for a backend job for its stack;
		// the posting is then reworded without it, as discovery may do.
		answer, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
			QuestionKey: "motivation", QuestionText: "Why this stack?", QuestionNormalized: "why this stack? " + run,
			Answer: "I like typed services.", RoleFamily: "frontend", Scope: models.AnswerScopeRoleFamily, Technologies: []string{"go", "postgresql"},
			Source: "human", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		job := newJob(t, "reused-stack")
		if _, err := pool.Exec(ctx, `UPDATE jobs SET description='Build services in Go on PostgreSQL.' WHERE id=$1`, job.ID); err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID,
			Answers: []models.OutboxAnswer{reused("Why this stack?", answer, "bank_similar", true)},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Approvable while the posting names the stack.
		if _, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil {
			t.Fatalf("a similar answer reused for a shared stack must be approvable: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='ready', approved_at=NULL WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE jobs SET description='Build services.' WHERE id=$1`, job.ID); err != nil {
			t.Fatal(err)
		}
		refused(t, "a stack the job no longer names", entry.ID, "no longer one the answer bank offers")
	})

	t.Run("a required draft narrowed to another kind of role sends the entry back", func(t *testing.T) {
		draft, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
			QuestionKey: "motivation", QuestionText: "Why design?", QuestionNormalized: "why design? " + run,
			Answer: "I like clear interfaces.", RoleFamily: "frontend", Scope: models.AnswerScopeGlobal, Source: "ai", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		entry := approved(t, "draft-family", carrying("Why design?", draft, true))
		if _, err := st.UpdateAnswer(ctx, ana.ID, draft.ID, "", true, models.AnswerScopeRoleFamily, ""); err != nil {
			t.Fatal(err)
		}
		backInReview(t, "a draft narrowed to frontend roles", entry.ID)
		refused(t, "a draft narrowed to frontend roles", entry.ID, "no longer one the answer bank offers")
	})

	t.Run("narrowing a reused answer to what still covers the job leaves it approved", func(t *testing.T) {
		for _, source := range []string{"bank", "bank_similar"} {
			t.Run(source, func(t *testing.T) {
				// banked answers are for backend roles, as the entries' jobs are.
				answer := banked(t, "Why backend "+source+"?")
				entry := approved(t, "reused-kept-"+source, reused("Why?", answer, source, true))
				if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", true, models.AnswerScopeRoleFamily, ""); err != nil {
					t.Fatal(err)
				}
				stillApproved(t, "narrowed to the job's own kind of role", entry.ID)
				if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", true, models.AnswerScopeJob, entry.JobID); err != nil {
					t.Fatal(err)
				}
				stillApproved(t, "narrowed to the job itself", entry.ID)
			})
		}
		// An exact reuse also takes answers kept for roles of any kind.
		general, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
			QuestionKey: "motivation", QuestionText: "Why general?", QuestionNormalized: "why general? " + run,
			Answer: "I like the work.", RoleFamily: "general", Scope: models.AnswerScopeRoleFamily, Source: "human", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		entry := approved(t, "reused-general", reused("Why?", general, "bank", true))
		if _, err := st.UpdateAnswer(ctx, ana.ID, general.ID, "", true, "", ""); err != nil {
			t.Fatal(err)
		}
		stillApproved(t, "an answer for roles of any kind", entry.ID)
	})

	t.Run("a reused multiselect answer is compared as the options it gives", func(t *testing.T) {
		answer := banked(t, "Which languages do you use?")
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "go, python", true, "", ""); err != nil {
			t.Fatal(err)
		}
		options := []string{"Go", "Python", "Rust"}
		carried, ok := answers.Fit("go, python", options, "multiselect")
		if !ok {
			t.Fatal("the options must fit")
		}
		entry := approved(t, "reused-multiselect", models.OutboxAnswer{Field: "languages", Label: "Languages?", Type: "multiselect", Options: options, Answer: carried, Source: "bank", EntryID: answer.ID})
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "Python, Go", true, "", ""); err != nil {
			t.Fatal(err)
		}
		stillApproved(t, "the same options in another order", entry.ID)
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "Go, Rust", true, "", ""); err != nil {
			t.Fatal(err)
		}
		backInReview(t, "other options", entry.ID)
	})

	t.Run("a reused answer naming another user's bank entry cannot be approved", func(t *testing.T) {
		cara, err := st.CreateUser(ctx, "answers-cara-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		hers, err := st.SaveAnswer(ctx, cara.ID, models.AnswerEntry{
			QuestionKey: "motivation", QuestionText: "Why us?", QuestionNormalized: "why us? cara " + run,
			Answer: "Cara's own words.", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "human", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: newJob(t, "reused-cara").ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID,
			Answers: []models.OutboxAnswer{reused("Why us?", hers, "bank", false)},
		})
		if err != nil {
			t.Fatal(err)
		}
		refused(t, "another user's answer", entry.ID, "no longer approved")
	})

	t.Run("a reused answer that names no bank entry cannot be approved", func(t *testing.T) {
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: newJob(t, "reused-unnamed").ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID,
			Answers: []models.OutboxAnswer{{Field: "why", Label: "Why?", Type: "textarea", Answer: "Because.", Source: "bank"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		refused(t, "an answer without its bank entry", entry.ID, "no longer approved")
	})

	t.Run("an answer change reaches only its own user's entries", func(t *testing.T) {
		answer := banked(t, "Why us?")
		entry := approved(t, "other-user", carrying("Why us?", answer, true))
		bob, err := st.CreateUser(ctx, "answers-bob-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpdateAnswer(ctx, bob.ID, answer.ID, "", false, "", ""); err == nil {
			t.Fatal("another user must not reach this answer")
		}
		if err := st.DeleteAnswer(ctx, bob.ID, answer.ID); err == nil {
			t.Fatal("another user must not delete this answer")
		}
		stillApproved(t, "another user's attempt", entry.ID)

		// Bob's approved entry names Ana's answer (set in SQL, since nothing
		// else would): Ana withdrawing it sends back her entry, never his.
		bobs, err := st.SaveOutboxEntry(ctx, bob.ID, models.OutboxEntry{
			JobID: entry.JobID, Status: models.OutboxReady, Channel: models.ChannelATSForm,
			Answers: []models.OutboxAnswer{carrying("Why us?", answer, true)},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='approved', approved_at=now() WHERE id=$1`, bobs.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpdateAnswer(ctx, ana.ID, answer.ID, "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		backInReview(t, "Ana's own entry", entry.ID)
		if got, err := st.OutboxEntry(ctx, bob.ID, bobs.ID); err != nil || got.Status != models.OutboxApproved || len(got.Notices) != 0 {
			t.Fatalf("another user's entry must stay as it was, got %+v, %v", got, err)
		}
	})
}
