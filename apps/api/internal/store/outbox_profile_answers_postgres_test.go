package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
)

// An entry may carry a profile answer to a question the resolver no longer
// reads as asking for that fact, or an answer reused by kind for a question
// that has lost its kind. Approving, the sender's claim and the record of the
// post each refuse it, and leave every other entry alone. Runs on a migrated
// database named by JOBPILOT_TEST_DATABASE_URL, and is skipped without one.
func TestOutboxProfileAnswersAgainstPostgres(t *testing.T) {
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
	newUser := func(name string) (models.User, models.CVDocument) {
		t.Helper()
		user, err := st.CreateUser(ctx, "facts-"+name+"-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		cv, err := st.SaveCV(ctx, user.ID, models.CVDocument{Kind: "base", Filename: name + ".pdf", Format: "pdf", Approved: true, Fingerprint: "facts-" + name + "-" + run}, []byte("%PDF-1.4 "+name))
		if err != nil {
			t.Fatal(err)
		}
		return user, cv
	}
	ana, anaCV := newUser("ana")
	bob, bobCV := newUser("bob")
	// Every profile answer is looked up again, so each user's are what their
	// profile gives.
	if err := st.SaveProfile(ctx, ana.ID, models.Profile{
		Name: "Ana Pop", GivenName: "Ana", FamilyName: "Pop", Email: "ana@example.test", Phone: "+351 900 000 000",
		Location: "Lisbon, Portugal", CurrentTitle: "Senior Backend Engineer", YearsExperience: 9, NoticePeriod: "30 days",
		WorkAuthorization: "EU citizen, authorized to work in the EU, no sponsorship required",
		SalaryExpectation: 85000, Currency: "EUR", WorkPreference: []string{"remote"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddSkill(ctx, ana.ID, models.Skill{Name: "Go", Years: 7}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddExperience(ctx, ana.ID, models.WorkExperience{Company: "Northwind", Title: "Senior Backend Engineer", StartDate: "Jan 2024", Current: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProfile(ctx, bob.ID, models.Profile{Name: "Bob Stone", Email: "bob@example.test"}); err != nil {
		t.Fatal(err)
	}

	// queued is a ready entry for a new job, carrying these answers.
	queued := func(user models.User, cv models.CVDocument, name string, carried ...models.OutboxAnswer) models.OutboxEntry {
		t.Helper()
		job, err := st.CreateDiscoveredJob(ctx, user.ID, "", "", "", "", "facts-"+name+"-"+run, models.JobInput{
			Title: "Backend Engineer", Company: "Facts Test " + run, Description: "Build services.", ApplyURL: "https://example.test/facts-" + name + "-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,80)`, user.ID, job.ID); err != nil {
			t.Fatal(err)
		}
		application, err := st.CreateApplication(ctx, user.ID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, user.ID, models.OutboxEntry{
			JobID: job.ID, ApplicationID: application.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm,
			ATSProvider: "greenhouse", CVDocumentID: cv.ID, Answers: carried,
		})
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	// approvedBefore marks an entry approved as an earlier release left it,
	// a minute ago so the claim finds it due.
	approvedBefore := func(id string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='approved', approved_at=now()-interval '1 minute' WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	stored := func(user models.User, id string) models.OutboxEntry {
		t.Helper()
		entry, err := st.OutboxEntry(ctx, user.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	fact := func(label, answer string) models.OutboxAnswer {
		return models.OutboxAnswer{Field: label, Label: label, Type: "text", Required: true, Answer: answer, Source: "profile"}
	}
	const fragment = "E-Mail-Adresse (Referenzperson)"
	const dropped = "City of residence 日本"
	refusal := func(label string) string {
		return fmt.Sprintf("The answer to %q was filled in from your profile, but the question may ask for something else. Prepare this application again.", label)
	}
	refusedWith := func(t *testing.T, user models.User, entry models.OutboxEntry, want string) {
		t.Helper()
		_, err := st.ApproveOutboxEntry(ctx, user.ID, entry.ID, entry.Version)
		var got OutboxRefusal
		if !errors.As(err, &got) || string(got) != want {
			t.Fatalf("approval: got %v, want the refusal %q", err, want)
		}
	}
	refused := func(t *testing.T, user models.User, entry models.OutboxEntry, label string) {
		t.Helper()
		refusedWith(t, user, entry, refusal(label))
	}
	// sends approves her entry and takes it through the sender's steps.
	sends := func(t *testing.T, entry models.OutboxEntry) {
		t.Helper()
		approved, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version)
		if err != nil || approved.Status != models.OutboxApproved {
			t.Fatalf("approval: got %+v (%v), want it approved", approved.Status, err)
		}
		approvedBefore(entry.ID)
		claim, ok, err := st.ClaimOutboxEntry(ctx, 0, false, ana.ID)
		if err != nil || !ok || claim.Entry.ID != entry.ID || claim.Refused != "" || claim.Entry.Status != models.OutboxSending {
			t.Fatalf("claim: got %+v (ok %v, %v), want the entry taken for sending", claim, ok, err)
		}
		if err := st.RecordSubmitAttempt(ctx, claim, nil); err != nil {
			t.Fatalf("the post should be recorded, got %v", err)
		}
		// The post is on record from here: it cannot begin a second time.
		if err := st.RecordSubmitAttempt(ctx, claim, nil); !errors.Is(err, ErrSendStopped) {
			t.Fatalf("a second record of the post: got %v, want the send stopped", err)
		}
		if err := st.FinishOutboxSend(ctx, claim, true, ""); err != nil {
			t.Fatal(err)
		}
		if sent := stored(ana, entry.ID); sent.Status != models.OutboxSent || sent.Error != "" {
			t.Fatalf("got %s (%q), want sent", sent.Status, sent.Error)
		}
	}
	// sendsAgain prepares a refused entry's application again with an answer
	// the profile does give, and sends it. A refusal that had recorded a post
	// would stop the claim: an entry posted once is never sent again.
	sendsAgain := func(t *testing.T, before models.OutboxEntry) {
		t.Helper()
		again, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: before.JobID, ApplicationID: before.ApplicationID, Status: models.OutboxReady, Channel: models.ChannelATSForm,
			ATSProvider: "greenhouse", CVDocumentID: anaCV.ID, Answers: []models.OutboxAnswer{fact("Email", "ana@example.test")},
		})
		if err != nil || again.ID != before.ID {
			t.Fatalf("preparing the application again: got entry %s (%v), want %s", again.ID, err, before.ID)
		}
		sends(t, again)
	}

	// banked is her approved answer about how she prefers to work.
	banked, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
		QuestionKey: "remote_preference", QuestionText: "Remote work preference", QuestionNormalized: "remote work preference",
		Answer: "Remote", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "human", Approved: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// similar carries it as the resolver reuses an answer by kind.
	similar := func(label string) models.OutboxAnswer {
		return models.OutboxAnswer{Field: label, Label: label, Type: "text", Required: true, Answer: banked.Answer, Source: "bank_similar", EntryID: banked.ID}
	}
	const german = "Remote-Erfahrung (Jahre)"
	similarRefusal := fmt.Sprintf("The answer to %q was reused from a similar question, but the question may ask for something else. Prepare this application again.", german)
	const similarNotice = "You had approved this application, but an answer reused from a similar question may not be what its question asks for, so the application needs preparing again."
	const profileNotice = "You had approved this application, but an answer filled in from your profile may not be what its question asks for, so the application needs preparing again."
	optional := fact(fragment, "ana@example.test")
	optional.Required = false
	// carried are answers an earlier release left on entries, approved.
	carried := []struct {
		name            string
		answer          models.OutboxAnswer
		refusal, notice string
	}{
		{"a required profile answer", fact(fragment, "ana@example.test"), refusal(fragment), profileNotice},
		{"an optional profile answer", optional, refusal(fragment), profileNotice},
		{"a profile answer to a label holding dropped text", fact(dropped, "Lisbon"), refusal(dropped), profileNotice},
		{"an answer reused by kind", similar(german), similarRefusal, similarNotice},
	}

	t.Run("profile answers to whole labels approve and send", func(t *testing.T) {
		held := fact("First Name", "Ana")
		held.NeedsReview = true
		salary := fact("What are your salary expectations?", "85,000 EUR per year")
		salary.NeedsReview = true
		yesNo := func(label, answer string) models.OutboxAnswer {
			a := fact(label, answer)
			a.Type, a.Options = "select", []string{"Yes", "No"}
			return a
		}
		entry := queued(ana, anaCV, "whole",
			fact("Email", "ana@example.test"), held, fact("Last Name", "Pop"), fact("Full name", "Ana Pop"),
			fact("Preferred First Name", "Ana"), fact("Phone number", "+351 900 000 000"), fact("Current company", "Northwind"),
			yesNo("Have you previously worked at or consulted for Northwind?", "Yes"),
			yesNo("Are you based in the EU?", "Yes"),
			yesNo("Will you now or in the future require sponsorship for a visa?", "No"),
			fact("How many years of Go experience do you have?", "7"),
			fact("How many years of professional experience do you have?", "9"),
			salary, fact("What is your notice period?", "30 days"), fact("Remote work preference", "remote"),
		)
		sends(t, entry)
	})

	t.Run("approving refuses an answer to another question, the same every time", func(t *testing.T) {
		for i, c := range carried {
			t.Run(c.name, func(t *testing.T) {
				entry := queued(ana, anaCV, fmt.Sprintf("fragment-%d", i), fact("Email", "ana@example.test"), c.answer)
				before := stored(ana, entry.ID)
				refusedWith(t, ana, entry, c.refusal)
				refusedWith(t, ana, entry, c.refusal)
				// Two approvals at the same moment are both refused.
				var wg sync.WaitGroup
				errs := make([]error, 2)
				for i := range errs {
					wg.Add(1)
					go func() {
						defer wg.Done()
						_, errs[i] = st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version)
					}()
				}
				wg.Wait()
				for _, err := range errs {
					var got OutboxRefusal
					if !errors.As(err, &got) || string(got) != c.refusal {
						t.Fatalf("a concurrent approval: got %v, want the refusal", err)
					}
				}
				after := stored(ana, entry.ID)
				if after.Status != models.OutboxReady || after.ApprovedAt != nil || after.Version != before.Version ||
					!after.UpdatedAt.Equal(before.UpdatedAt) || after.Error != "" || len(after.Notices) != 0 {
					t.Fatalf("a refused approval must change nothing, got %+v", after)
				}
			})
		}
	})

	t.Run("a held or optional profile answer is refused as well", func(t *testing.T) {
		held := fact("Phone number of your current manager", "+351 900 000 000")
		held.NeedsReview, held.Required = true, false
		refused(t, ana, queued(ana, anaCV, "held", held), held.Label)
		// A profile answer always has a question; one without is not sent.
		refused(t, ana, queued(ana, anaCV, "no-label", fact("", "ana@example.test")), "")
	})

	t.Run("answers from other sources are not read as profile answers", func(t *testing.T) {
		blank := models.OutboxAnswer{Field: "ref", Label: fragment, Type: "text", Source: "unanswered", NeedsReview: true}
		cv := models.OutboxAnswer{Field: "resume", Label: "Remote-Erfahrung (Jahre)", Type: "file", Required: true, Answer: "(the approved CV is attached)", Source: "cv"}
		entry := queued(ana, anaCV, "other-sources", blank, cv)
		if approved, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil || approved.Status != models.OutboxApproved {
			t.Fatalf("got %v (%v), want it approved", approved.Status, err)
		}
		if _, err := st.CancelOutboxEntry(ctx, ana.ID, entry.ID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an answer reused by kind for a question that keeps its kind approves and sends", func(t *testing.T) {
		// Her own answer to the German question itself is reused by its text.
		exact, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
			QuestionText: german, QuestionNormalized: "remote erfahrung jahre",
			Answer: "3", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "human", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		own := models.OutboxAnswer{Field: german, Label: german, Type: "text", Required: true, Answer: exact.Answer, Source: "bank", EntryID: exact.ID}
		sends(t, queued(ana, anaCV, "similar-kept", fact("Email", "ana@example.test"), similar("What is your preferred working arrangement?"), own))
	})

	t.Run("saving the bank answer again returns an entry that reused it by kind, saying why", func(t *testing.T) {
		entry := queued(ana, anaCV, "old-synced", fact("Email", "ana@example.test"), similar(german))
		approvedBefore(entry.ID)
		if _, err := st.UpdateAnswer(ctx, ana.ID, banked.ID, "", true, "", ""); err != nil {
			t.Fatal(err)
		}
		back := stored(ana, entry.ID)
		if back.Status != models.OutboxNeedsReview || back.ApprovedAt != nil || !slices.Equal(back.Notices, []string{similarNotice}) {
			t.Fatalf("got %s with notices %q, want it back in review with the one notice %q", back.Status, back.Notices, similarNotice)
		}
		refusedWith(t, ana, back, similarRefusal)
	})

	t.Run("the claim fails an entry approved earlier, and only that one", func(t *testing.T) {
		for i, c := range carried {
			t.Run(c.name, func(t *testing.T) {
				entry := queued(ana, anaCV, fmt.Sprintf("old-approved-%d", i), fact("Email", "ana@example.test"), c.answer)
				approvedBefore(entry.ID)
				// Another user's approved entry, with the same label answered by hand.
				own := c.answer
				own.Answer, own.Source, own.EntryID = "written by hand", "unanswered", ""
				bobs := queued(bob, bobCV, fmt.Sprintf("bob-%d", i), fact("Email", "bob@example.test"), own)
				approvedBefore(bobs.ID)
				bobBefore := stored(bob, bobs.ID)

				claim, ok, err := st.ClaimOutboxEntry(ctx, 0, false, ana.ID)
				if err != nil || !ok || claim.Entry.ID != entry.ID {
					t.Fatalf("claim: got %+v (ok %v, %v), want the entry", claim, ok, err)
				}
				if claim.Refused != c.refusal || claim.Entry.Status != models.OutboxFailed {
					t.Fatalf("claim: got %s with %q, want failed with the refusal", claim.Entry.Status, claim.Refused)
				}
				failed := stored(ana, entry.ID)
				if failed.Status != models.OutboxFailed || failed.Error != c.refusal || failed.SentAt != nil {
					t.Fatalf("got %s (%q), want failed with the refusal", failed.Status, failed.Error)
				}
				// A second sweep finds nothing of hers and changes nothing.
				if again, ok, err := st.ClaimOutboxEntry(ctx, 0, false, ana.ID); err != nil || ok {
					t.Fatalf("a second claim took %+v (%v)", again.Entry.ID, err)
				}
				if unchanged := stored(ana, entry.ID); !unchanged.UpdatedAt.Equal(failed.UpdatedAt) || unchanged.Error != failed.Error {
					t.Fatalf("a second claim changed the entry: %+v", unchanged)
				}
				if bobAfter := stored(bob, bobs.ID); bobAfter.Status != models.OutboxApproved || !bobAfter.UpdatedAt.Equal(bobBefore.UpdatedAt) {
					t.Fatalf("another user's entry was touched: %+v", bobAfter)
				}
				got, ok, err := st.ClaimOutboxEntry(ctx, 0, false, bob.ID)
				if err != nil || !ok || got.Entry.ID != bobs.ID || got.Refused != "" || got.Entry.Status != models.OutboxSending {
					t.Fatalf("his own entry should be taken for sending, got %+v (ok %v, %v)", got, ok, err)
				}
				if err := st.FinishOutboxSend(ctx, got, false, "not sent by this test"); err != nil {
					t.Fatal(err)
				}
				// Nothing was recorded as posted: prepared again, it is sent.
				sendsAgain(t, failed)
			})
		}
	})

	t.Run("recording the post returns an entry taken earlier to review, once", func(t *testing.T) {
		for i, c := range carried {
			t.Run(c.name, func(t *testing.T) {
				entry := queued(ana, anaCV, fmt.Sprintf("old-sending-%d", i), fact("Email", "ana@example.test"), c.answer)
				if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='sending', approved_at=now()-interval '1 minute' WHERE id=$1`, entry.ID); err != nil {
					t.Fatal(err)
				}
				claim := OutboxClaim{UserID: ana.ID, Entry: stored(ana, entry.ID)}
				for range 2 {
					if err := st.RecordSubmitAttempt(ctx, claim, nil); !errors.Is(err, ErrSendStopped) {
						t.Fatalf("got %v, want the send stopped", err)
					}
					back := stored(ana, entry.ID)
					if back.Status != models.OutboxNeedsReview || back.ApprovedAt != nil || !slices.Equal(back.Notices, []string{c.notice}) {
						t.Fatalf("got %s with notices %q, want it back in review with the one notice %q", back.Status, back.Notices, c.notice)
					}
				}
				// Back in review, approving it says why.
				back := stored(ana, entry.ID)
				refusedWith(t, ana, back, c.refusal)
				// Nothing was recorded as posted: prepared again, it is sent.
				sendsAgain(t, back)
			})
		}
	})
}
