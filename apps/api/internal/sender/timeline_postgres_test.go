package sender

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// How the employer's form answered decides what the application's timeline
// says of the send.
func TestTheTimelineSaysHowTheFormAnsweredPostgres(t *testing.T) {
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
	ana, err := st.CreateUser(ctx, "sender-timeline-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProfile(ctx, ana.ID, models.Profile{GivenName: "Ana", Email: "ana@example.test", WorkAuthorization: "No sponsorship required"}); err != nil {
		t.Fatal(err)
	}
	cv, err := st.SaveCV(ctx, ana.ID, models.CVDocument{Kind: "base", Filename: "ana-cv.pdf", Format: "pdf", ContentType: "application/pdf", Approved: true, Fingerprint: "sender-timeline-" + run}, []byte("%PDF-1.4 ana"))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		answer    func(*employer)
		kind      string
		certainty string
		detail    string
	}{
		"accepted":       {func(*employer) {}, "sent", "accepted", ""},
		"the form again": {func(e *employer) { e.reply = formPage }, "not_sent", "failed", "came back without confirming"},
		"an error":       {func(e *employer) { e.status, e.reply = 500, "failed" }, "not_sent", "unconfirmed", "failed (500)"},
		"a question that holds a code": {func(e *employer) {
			e.page = strings.Replace(formPage, `<input name="email"`, `<input name="Your code 482913" required><input name="email"`, 1)
		}, "not_sent", "failed", "asks for “…”, which"},
	} {
		t.Run(name, func(t *testing.T) {
			job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "sender-timeline-"+name+run, models.JobInput{Title: "Backend Engineer", Company: "Sender Timeline " + name + run, ApplyURL: "https://example.test/sender-timeline-" + tc.kind + tc.certainty + run})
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
			entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{JobID: job.ID, ApplicationID: application.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, ATSProvider: "greenhouse",
				CVDocumentID: cv.ID, Form: map[string]any{"board": "fakeco", "job_id": "1"}, Answers: answers()})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE application_outbox SET approved_at=approved_at-interval '1 hour' WHERE id=$1`, entry.ID); err != nil {
				t.Fatal(err)
			}
			e := newEmployer(t)
			tc.answer(e)
			service := New(st, NewGreenhouse(e.server.URL), 0)
			service.onlyUser = ana.ID
			service.Sweep(ctx)
			got, err := st.ApplicationTimeline(ctx, ana.ID, application.ID, store.MaxTimeline)
			posts := 1
			if strings.Contains(e.page, "482913") {
				posts = 0
			}
			if err != nil || len(got.Events) < 4+posts || e.posted() != posts {
				t.Fatalf("%d posts, %+v, %v", e.posted(), got, err)
			}
			attempt, end := got.Events[3], got.Events[3+posts]
			if raw, err := json.Marshal(got); err != nil || strings.Contains(string(raw), "482913") || !strings.Contains(end.Detail, tc.detail) {
				t.Errorf("the timeline shows %s, %v", raw, err)
			}
			if posts == 0 {
				if end.Kind != tc.kind || end.Certainty != tc.certainty {
					t.Errorf("end %+v", end)
				}
				return
			}
			if attempt.Kind != "send_attempted" || attempt.CV == nil || attempt.CV.DocumentID != cv.ID || len(attempt.CV.Fingerprint) != 64 || end.Kind != tc.kind || end.Certainty != tc.certainty {
				t.Errorf("attempt %+v, end %+v", attempt, end)
			}
		})
	}
}
