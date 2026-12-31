package sender

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// A sweep sends what is due through the employer's form and records each
// outcome: sent with the approved CV, handed back from a form behind a
// CAPTCHA, and handed back from a provider the sender cannot fill. Runs on a
// migrated database named by JOBPILOT_TEST_DATABASE_URL, and is skipped
// without one.
func TestSweepSendsApprovedEntriesAgainstPostgres(t *testing.T) {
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
	st := store.New(pool)

	run := time.Now().Format("20060102150405.000000")
	ana, err := st.CreateUser(ctx, "sweep-ana-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	// What the profile answers in the entries come from.
	if err := st.SaveProfile(ctx, ana.ID, models.Profile{GivenName: "Ana", Email: "ana@example.test", WorkAuthorization: "No sponsorship required"}); err != nil {
		t.Fatal(err)
	}
	cv, err := st.SaveCV(ctx, ana.ID, models.CVDocument{Kind: "base", Filename: "ana-cv.pdf", Format: "pdf", ContentType: "application/pdf", Approved: true, Fingerprint: "sweep-" + run}, []byte("%PDF-1.4 ana"))
	if err != nil {
		t.Fatal(err)
	}

	e := newEmployer(t)
	guarded := newEmployer(t)
	guarded.page = strings.Replace(formPage, "</form>", `<script src="https://js.hcaptcha.com/1/api.js"></script></form>`, 1)

	approve := func(name, provider string, extra ...models.OutboxAnswer) models.OutboxEntry {
		t.Helper()
		job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "sweep-"+name+"-"+run, models.JobInput{
			Title: "Backend Engineer", Company: "Sweep Test " + run, Description: "Build services.", ApplyURL: "https://example.test/" + name + "-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{
			JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, ATSProvider: provider,
			CVDocumentID: cv.ID, CoverLetter: "Dear team,\nI would like to apply.",
			Form: map[string]any{"board": "fakeco", "job_id": "1"}, Answers: append(answers(), extra...),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		// Approved an hour ago, so a backward step of the database's clock
		// cannot make an entry approved just now look not yet due.
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET approved_at=approved_at-interval '1 hour' WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	sweep := func(employer *employer) {
		service := New(st, NewGreenhouse(employer.server.URL), 0)
		service.onlyUser = ana.ID
		service.Sweep(ctx)
	}
	stored := func(id string) models.OutboxEntry {
		entry, err := st.OutboxEntry(ctx, ana.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}

	// Another user's stopped send: a sweep kept to Ana leaves it to its own
	// write-off, as packages sharing the database need.
	bea, err := st.CreateUser(ctx, "sweep-bea-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProfile(ctx, bea.ID, models.Profile{GivenName: "Ana", Email: "ana@example.test", WorkAuthorization: "No sponsorship required"}); err != nil {
		t.Fatal(err)
	}
	beaJob, err := st.CreateDiscoveredJob(ctx, bea.ID, "", "", "", "", "sweep-bea-"+run, models.JobInput{
		Title: "Backend Engineer", Company: "Sweep Test " + run, Description: "Build services.", ApplyURL: "https://example.test/bea-" + run,
	})
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := st.SaveOutboxEntry(ctx, bea.ID, models.OutboxEntry{JobID: beaJob.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='sending', updated_at=now()-interval '1 hour' WHERE id=$1`, stopped.ID); err != nil {
		t.Fatal(err)
	}

	sent := approve("sent", "greenhouse")
	sweep(e)
	if got, err := st.OutboxEntry(ctx, bea.ID, stopped.ID); err != nil || got.Status != models.OutboxSending {
		t.Fatalf("a sweep kept to Ana must leave another user's entry, got %+v (%v)", got, err)
	}
	if n, err := st.FailStaleSends(ctx, 10*time.Minute, bea.ID); err != nil || n != 1 {
		t.Fatalf("expected the other user's entry written off by its own write-off, got %d (%v)", n, err)
	}
	if got := stored(sent.ID); got.Status != models.OutboxSent || got.SentAt == nil {
		t.Fatalf("expected sent, got %s: %s", got.Status, got.Error)
	}
	if e.posted() != 1 || e.files["resume"] != "ana-cv.pdf:%PDF-1.4 ana" || e.parts["first_name"] != "Ana" {
		t.Fatalf("expected one post carrying the answers and the stored CV, got %d posts, %v, %v", e.posted(), e.parts, e.files)
	}
	sweep(e)
	if e.posted() != 1 {
		t.Fatal("a sent entry must never be posted again")
	}

	t.Run("the recorded CV version is the one read before fetching the form", func(t *testing.T) {
		entry := approve("edited-cv", "greenhouse")
		fake := newEmployer(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				if _, err := pool.Exec(ctx, `UPDATE cv_documents SET data=$2,extracted_text='Unsent edit',updated_at=now() WHERE id=$1`, cv.ID, []byte("new CV bytes")); err != nil {
					t.Error(err)
					http.Error(w, "fake edit failed", http.StatusInternalServerError)
					return
				}
			}
			fake.server.Config.Handler.ServeHTTP(w, r)
		}))
		defer server.Close()
		service := New(st, NewGreenhouse(server.URL), 0)
		service.onlyUser = ana.ID
		service.Sweep(ctx)
		var recorded *time.Time
		if err := pool.QueryRow(ctx, `SELECT sent_cv_updated_at FROM application_outbox WHERE id=$1`, entry.ID).Scan(&recorded); err != nil {
			t.Fatal(err)
		}
		if recorded == nil || !recorded.Equal(cv.UpdatedAt) {
			t.Errorf("want read CV version %v, got %v", cv.UpdatedAt, recorded)
		}
		if got := stored(entry.ID); got.Status != models.OutboxSent || fake.posted() != 1 || fake.files["resume"] != "ana-cv.pdf:%PDF-1.4 ana" {
			t.Fatalf("the original file must still be posted once: status %s, posts %d, files %v", got.Status, fake.posted(), fake.files)
		}
	})

	t.Run("a form without a CV records no CV version", func(t *testing.T) {
		entry := approve("no-cv", "greenhouse")
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET answers=(SELECT jsonb_agg(a) FROM jsonb_array_elements(answers) a WHERE a->>'source'<>'cv') WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		fake := newEmployer(t)
		fake.page = strings.Replace(formPage, `<input type="file" name="resume" required>`, "", 1)
		sweep(fake)
		var recorded *time.Time
		if err := pool.QueryRow(ctx, `SELECT sent_cv_updated_at FROM application_outbox WHERE id=$1`, entry.ID).Scan(&recorded); err != nil {
			t.Fatal(err)
		}
		if got := stored(entry.ID); recorded != nil || got.Status != models.OutboxSent || fake.posted() != 1 || len(fake.files) != 0 {
			t.Fatalf("want one post without a CV and NULL version: version %v, status %s, posts %d, files %v", recorded, got.Status, fake.posted(), fake.files)
		}
	})

	// An answer reused from the answer bank is checked again when the entry is
	// taken, as approval checked it. The changes are made in SQL, so the step
	// that sends approved entries back to review on a bank change never runs:
	// the sender's own check is what stops them.
	t.Run("a reused answer changed after approval is never posted", func(t *testing.T) {
		elsewhere, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "sweep-elsewhere-"+run, models.JobInput{
			Title: "Backend Engineer", Company: "Sweep Test " + run, Description: "Build services.", ApplyURL: "https://example.test/elsewhere-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		changes := map[string]string{
			"edited":                  `UPDATE answer_bank SET answer='Something else entirely.' WHERE id=$1`,
			"withdrawn":               `UPDATE answer_bank SET approved=false WHERE id=$1`,
			"deleted":                 `DELETE FROM answer_bank WHERE id=$1`,
			"narrowed to another job": `UPDATE answer_bank SET scope='job', job_id='` + elsewhere.ID + `' WHERE id=$1`,
			"narrowed to other roles": `UPDATE answer_bank SET scope='role_family', role_family='frontend', technologies='{}' WHERE id=$1`,
		}
		for _, source := range []string{"bank", "bank_similar"} {
			for _, required := range []bool{true, false} {
				for change, sql := range changes {
					name := fmt.Sprintf("%s %s, required %v", change, source, required)
					t.Run(name, func(t *testing.T) {
						banked, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
							QuestionKey: "motivation", QuestionText: "Why us?", QuestionNormalized: "why us? " + name + " " + run,
							Answer: "I like building reliable services.", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "human", Approved: true,
						})
						if err != nil {
							t.Fatal(err)
						}
						entry := approve("reused-"+strings.ReplaceAll(name, " ", "-"), "greenhouse", models.OutboxAnswer{
							Field: "question_why", Label: "Why us?", Type: "textarea", Required: required, Answer: banked.Answer, Source: source, EntryID: banked.ID,
						})
						if _, err := pool.Exec(ctx, sql, banked.ID); err != nil {
							t.Fatal(err)
						}
						fake := newEmployer(t)
						fake.page = strings.Replace(formPage, `<textarea name="cover_letter">`, `<textarea name="question_why"></textarea><textarea name="cover_letter">`, 1)
						sweep(fake)
						if got := stored(entry.ID); got.Status != models.OutboxFailed || !strings.Contains(got.Error, "Why us?") {
							t.Fatalf("the entry must come back unsent, naming the answer, got %s: %s", got.Status, got.Error)
						}
						if fake.posted() != 0 {
							t.Fatal("nothing may be posted for an entry whose reused answer changed")
						}
					})
				}
			}
		}
	})

	t.Run("an untouched reused answer is posted as approved", func(t *testing.T) {
		for _, source := range []string{"bank", "bank_similar"} {
			banked, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
				QuestionKey: "motivation", QuestionText: "Why us?", QuestionNormalized: "why us? untouched " + source + " " + run,
				Answer: "I like building reliable services.", RoleFamily: "backend", Scope: models.AnswerScopeRoleFamily, Source: "human", Approved: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			entry := approve("reused-untouched-"+source, "greenhouse", models.OutboxAnswer{
				Field: "question_why", Label: "Why us?", Type: "textarea", Required: true, Answer: banked.Answer, Source: source, EntryID: banked.ID,
			})
			fake := newEmployer(t)
			fake.page = strings.Replace(formPage, `<textarea name="cover_letter">`, `<textarea name="question_why"></textarea><textarea name="cover_letter">`, 1)
			sweep(fake)
			if got := stored(entry.ID); got.Status != models.OutboxSent || fake.posted() != 1 || fake.parts["question_why"] != banked.Answer {
				t.Fatalf("%s: want one post carrying the reused answer, got %s (%s), %d posts, %q", source, got.Status, got.Error, fake.posted(), fake.parts["question_why"])
			}
		}
	})

	// The employer's form is fetched after the entry is taken for sending and
	// before anything is posted; during runs in between. Until the post begins
	// the user can still take the approval back.
	t.Run("an approval taken back before the post stops it", func(t *testing.T) {
		attempted := func(id string) bool {
			t.Helper()
			var at *time.Time
			if err := pool.QueryRow(ctx, `SELECT submit_attempted_at FROM application_outbox WHERE id=$1`, id).Scan(&at); err != nil {
				t.Fatal(err)
			}
			return at != nil
		}
		sweepWhile := func(page string, during func()) *employer {
			t.Helper()
			fake := newEmployer(t)
			fake.page = strings.Replace(page, `<textarea name="cover_letter">`, `<textarea name="question_why"></textarea><textarea name="cover_letter">`, 1)
			var ran atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && ran.CompareAndSwap(false, true) {
					during()
				}
				fake.server.Config.Handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			service := New(st, NewGreenhouse(server.URL), 0)
			service.onlyUser = ana.ID
			service.Sweep(ctx)
			if !ran.Load() {
				t.Fatal("the employer's form was never asked for, so nothing was taken for sending")
			}
			return fake
		}
		check := func(err error) {
			if err != nil {
				t.Error(err)
			}
		}
		exec := func(sql string, args ...any) {
			_, err := pool.Exec(ctx, sql, args...)
			check(err)
		}
		prepare := func(t *testing.T, name, source string) (models.OutboxEntry, models.AnswerEntry, models.CVDocument) {
			t.Helper()
			tailored, err := st.SaveCV(ctx, ana.ID, models.CVDocument{Kind: "base", Filename: "ana-" + name + ".pdf", Format: "pdf", ContentType: "application/pdf", Approved: true, Fingerprint: name + "-" + run}, []byte("%PDF-1.4 ana"))
			if err != nil {
				t.Fatal(err)
			}
			banked, err := st.SaveAnswer(ctx, ana.ID, models.AnswerEntry{
				QuestionKey: "motivation", QuestionText: "Why us?", QuestionNormalized: "why us? " + name + " " + run,
				Answer: "I like building reliable services.", RoleFamily: "backend", Scope: models.AnswerScopeGlobal, Source: "ai", Approved: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			whole := cv
			cv = tailored
			defer func() { cv = whole }()
			entry := approve(name, "greenhouse", models.OutboxAnswer{
				Field: "question_why", Label: "Why us?", Type: "textarea", Required: true, NeedsReview: source == "ai", Answer: banked.Answer, Source: source, EntryID: banked.ID,
			})
			return entry, banked, tailored
		}
		for _, tc := range []struct {
			name, source, notice string
			during               func(models.AnswerEntry, models.CVDocument)
		}{
			{"draft-withdrawn", "ai", store.AnswerWithdrawnNotice, func(a models.AnswerEntry, _ models.CVDocument) {
				_, err := st.UpdateAnswer(ctx, ana.ID, a.ID, "", false, "", "")
				check(err)
			}},
			{"reused-withdrawn", "bank", store.AnswerWithdrawnNotice, func(a models.AnswerEntry, _ models.CVDocument) {
				_, err := st.UpdateAnswer(ctx, ana.ID, a.ID, "", false, "", "")
				check(err)
			}},
			{"reused-edited", "bank", store.AnswerWithdrawnNotice, func(a models.AnswerEntry, _ models.CVDocument) {
				_, err := st.UpdateAnswer(ctx, ana.ID, a.ID, "Something else entirely.", true, "", "")
				check(err)
			}},
			{"reused-deleted", "bank", store.AnswerWithdrawnNotice, func(a models.AnswerEntry, _ models.CVDocument) {
				check(st.DeleteAnswer(ctx, ana.ID, a.ID))
			}},
			// In SQL, so nothing carries the change into the entry and only the check at the post sees it.
			{"answer-unsynced", "bank", store.AnswerWithdrawnNotice, func(a models.AnswerEntry, _ models.CVDocument) {
				exec(`UPDATE answer_bank SET approved=false WHERE id=$1`, a.ID)
			}},
			{"cv-withdrawn", "bank", store.CVWithdrawnNotice, func(_ models.AnswerEntry, d models.CVDocument) {
				_, err := st.SetCVApproval(ctx, ana.ID, d.ID, false)
				check(err)
			}},
			{"cv-unsynced", "bank", store.CVWithdrawnNotice, func(_ models.AnswerEntry, d models.CVDocument) {
				exec(`UPDATE cv_documents SET approved=false WHERE id=$1`, d.ID)
			}},
			{"cv-unbacked", "bank", store.CVUnbackedNotice, func(_ models.AnswerEntry, d models.CVDocument) {
				exec(`UPDATE cv_documents SET kind='tailored', parsed='{"tailored":{"summary":"Leads a Kafka team.","skills":[],"experiences":[]}}' WHERE id=$1`, d.ID)
			}},
			{"cv-overstated", "bank", store.CVUnbackedNotice, func(_ models.AnswerEntry, d models.CVDocument) {
				exec(`UPDATE user_profiles SET summary='Engineer with 40 years of experience.', years_experience=4 WHERE user_id=$1`, ana.ID)
				exec(`UPDATE cv_documents SET kind='tailored', parsed='{"tailored":{"summary":"Engineer with 40 years of experience.","skills":[],"experiences":[]}}' WHERE id=$1`, d.ID)
			}},
			{"cv-deleted", "bank", store.CVDeletedNotice, func(_ models.AnswerEntry, d models.CVDocument) {
				check(st.DeleteCV(ctx, ana.ID, d.ID))
			}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				entry, banked, doc := prepare(t, tc.name, tc.source)
				exec(`INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,false,80) ON CONFLICT DO NOTHING`, ana.ID, entry.JobID)
				application, err := st.CreateApplication(ctx, ana.ID, entry.JobID)
				if err != nil {
					t.Fatal(err)
				}
				exec(`UPDATE application_outbox SET application_id=$2 WHERE id=$1`, entry.ID, application.ID)
				fake := sweepWhile(formPage, func() { tc.during(banked, doc) })
				got := stored(entry.ID)
				if fake.posted() != 0 || attempted(entry.ID) {
					t.Fatalf("nothing may be posted or recorded as posted: %d posts, attempted %v, status %s", fake.posted(), attempted(entry.ID), got.Status)
				}
				if got.Status != models.OutboxNeedsReview || got.ApprovedAt != nil || !slices.Contains(got.Notices, tc.notice) {
					t.Fatalf("want the entry back in review with a notice, got %s, approved at %v, notices %q, error %q", got.Status, got.ApprovedAt, got.Notices, got.Error)
				}
				timeline, err := st.ApplicationTimeline(ctx, ana.ID, application.ID, store.MaxTimeline)
				check(err)
				withdrawn := ""
				for _, x := range timeline.Events {
					if x.Kind == "send_attempted" {
						t.Errorf("the timeline says that sending began: %+v", x)
					}
					if x.Kind == "approval_withdrawn" {
						withdrawn = x.Detail
					}
				}
				if withdrawn != tc.notice {
					t.Errorf("the timeline says the approval was withdrawn because of %q, want %q", withdrawn, tc.notice)
				}
			})
		}

		t.Run("a form that would be handed back leaves it in review", func(t *testing.T) {
			for name, during := range map[string]func(string) error{
				"withdrawn-captcha": func(id string) error { _, err := st.SetCVApproval(ctx, ana.ID, id, false); return err },
				"deleted-captcha":   func(id string) error { return st.DeleteCV(ctx, ana.ID, id) },
			} {
				entry, _, doc := prepare(t, name, "bank")
				fake := sweepWhile(guarded.page, func() { check(during(doc.ID)) })
				if got := stored(entry.ID); got.Status != models.OutboxNeedsReview || got.Error != "" || fake.posted() != 0 {
					t.Fatalf("%s: want it in review without a send error, got %s: %q", name, got.Status, got.Error)
				}
			}
		})

		t.Run("a CV that nothing backs before the claim is not taken", func(t *testing.T) {
			entry, _, doc := prepare(t, "unbacked-before", "bank")
			exec(`UPDATE cv_documents SET kind='tailored', parsed='{"tailored":{"summary":"Leads a Kafka team.","skills":[],"experiences":[]}}' WHERE id=$1`, doc.ID)
			var asked atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { asked.Add(1); w.WriteHeader(http.StatusNotFound) }))
			defer server.Close()
			service := New(st, NewGreenhouse(server.URL), 0)
			service.onlyUser = ana.ID
			service.Sweep(ctx)
			if got := stored(entry.ID); got.Status != models.OutboxFailed || !strings.Contains(got.Error, "Leads a Kafka team.") || asked.Load() != 0 || attempted(entry.ID) {
				t.Errorf("%s: %q, the employer was asked %d times", got.Status, got.Error, asked.Load())
			}
		})

		t.Run("an approval given again belongs to the next send", func(t *testing.T) {
			entry, banked, _ := prepare(t, "approved-again", "ai")
			fake := sweepWhile(formPage, func() {
				_, err := st.UpdateAnswer(ctx, ana.ID, banked.ID, "", false, "", "")
				check(err)
				_, err = st.UpdateAnswer(ctx, ana.ID, banked.ID, "", true, "", "")
				check(err)
				_, err = st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version)
				check(err)
				// As another sender would take it, in the middle of this send.
				_, ok, err := st.ClaimOutboxEntry(ctx, 0, false, ana.ID)
				if check(err); !ok {
					t.Error("the entry approved again should be taken")
				}
			})
			if got := stored(entry.ID); fake.posted() != 0 || attempted(entry.ID) || got.Status != models.OutboxSending {
				t.Fatalf("the send whose approval was taken back may not post or end the next one: %d posts, status %s: %s", fake.posted(), got.Status, got.Error)
			}
			exec(`UPDATE application_outbox SET status='approved' WHERE id=$1`, entry.ID)
			next := newEmployer(t)
			next.page = strings.Replace(formPage, `<textarea name="cover_letter">`, `<textarea name="question_why"></textarea><textarea name="cover_letter">`, 1)
			sweep(next)
			if got := stored(entry.ID); got.Status != models.OutboxSent || next.posted() != 1 {
				t.Fatalf("the approval given again should be sent once, got %s, %d posts", got.Status, next.posted())
			}
		})

		t.Run("a job excluded or closed meanwhile is not applied to", func(t *testing.T) {
			entry, _, _ := prepare(t, "excluded-meanwhile", "bank")
			fake := sweepWhile(formPage, func() {
				exec(`INSERT INTO job_matches(user_id,job_id,rejected,score) VALUES($1,$2,true,0)`, ana.ID, entry.JobID)
			})
			if got := stored(entry.ID); fake.posted() != 0 || got.Status != models.OutboxFailed || !strings.Contains(got.Error, store.ErrApplicationBlocked.Error()) {
				t.Fatalf("want it failed with the rule, got %s: %q, %d posts", got.Status, got.Error, fake.posted())
			}
			entry, _, _ = prepare(t, "closed-meanwhile", "bank")
			fake = sweepWhile(formPage, func() { check(st.CloseJob(ctx, entry.JobID, "the employer removed it")) })
			if got := stored(entry.ID); fake.posted() != 0 || got.Status != models.OutboxFailed || !strings.Contains(got.Error, "has closed") {
				t.Fatalf("want it failed as closed, got %s: %q, %d posts", got.Status, got.Error, fake.posted())
			}
		})

		t.Run("another answer, CV or user changes nothing", func(t *testing.T) {
			entry, _, _ := prepare(t, "unrelated", "bank")
			_, elsewhere, spare := prepare(t, "unrelated-spare", "bank")
			exec(`UPDATE application_outbox SET status='cancelled' WHERE user_id=$1 AND status='approved' AND id<>$2`, ana.ID, entry.ID)
			fake := sweepWhile(formPage, func() {
				_, err := st.UpdateAnswer(ctx, ana.ID, elsewhere.ID, "", false, "", "")
				check(err)
				_, err = st.SetCVApproval(ctx, ana.ID, spare.ID, false)
				check(err)
			})
			if got := stored(entry.ID); got.Status != models.OutboxSent || fake.posted() != 1 {
				t.Fatalf("want it sent once, got %s: %q, %d posts", got.Status, got.Error, fake.posted())
			}
		})
	})

	captcha := approve("captcha", "greenhouse")
	other := approve("ashby", "ashby")
	sweep(guarded)
	if got := stored(captcha.ID); got.Status != models.OutboxFailed || !strings.Contains(got.Error, "CAPTCHA") {
		t.Fatalf("a form behind a CAPTCHA must come back unsent, got %s: %s", got.Status, got.Error)
	}
	if got := stored(other.ID); got.Status != models.OutboxFailed || !strings.Contains(got.Error, "cannot send ashby forms") {
		t.Fatalf("a provider the sender cannot fill must come back unsent, got %s: %s", got.Status, got.Error)
	}
	if guarded.posted() != 0 {
		t.Fatal("nothing may be posted to a form behind a CAPTCHA")
	}
}
