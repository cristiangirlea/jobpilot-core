package sender

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
