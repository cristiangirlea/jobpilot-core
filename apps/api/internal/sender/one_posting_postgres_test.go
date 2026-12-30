package sender

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// One posting listed on its board and on the employer's own site, approved
// both times, is posted to the employer once, even when that one's outcome is
// not known.
func TestOnePostingIsPostedOncePostgres(t *testing.T) {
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
	for _, c := range []struct {
		name  string
		reply int
		first string
		want  string
	}{
		{"accepted", 200, models.OutboxSent, "You already applied to this same posting"},
		{"unknown", 500, models.OutboxFailed, "JobPilot already tried to send an application to this same posting"},
	} {
		run := c.name + time.Now().Format("20060102150405.000000")
		ana, err := st.CreateUser(ctx, "one-posting-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SaveProfile(ctx, ana.ID, models.Profile{GivenName: "Ana", Email: "ana@example.test", WorkAuthorization: "No sponsorship required"}); err != nil {
			t.Fatal(err)
		}
		cv, err := st.SaveCV(ctx, ana.ID, models.CVDocument{Kind: "base", Filename: "ana-cv.pdf", Format: "pdf", ContentType: "application/pdf", Approved: true, Fingerprint: "one-posting-" + run}, []byte("%PDF-1.4 the file"))
		if err != nil {
			t.Fatal(err)
		}
		var entries []models.OutboxEntry
		for i, address := range []string{"https://boards.greenhouse.io/fakeco/jobs/1", "https://careers.example.test/?gh_jid=1"} {
			job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", run+address, models.JobInput{Title: "Backend Engineer", Company: "One Posting " + run, ApplyURL: address})
			if err != nil {
				t.Fatal(err)
			}
			entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, ATSProvider: "greenhouse",
				CVDocumentID: cv.ID, Form: map[string]any{"provider": "greenhouse", "board": "fakeco", "job_id": "1"}, Answers: answers()})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.ApproveOutboxEntry(ctx, ana.ID, entry.ID, entry.Version); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `UPDATE application_outbox SET approved_at=now()-make_interval(hours => $2) WHERE id=$1`, entry.ID, 3-i); err != nil {
				t.Fatal(err)
			}
			entries = append(entries, entry)
		}
		e := newEmployer(t)
		e.status = c.reply
		service := New(st, NewGreenhouse(e.server.URL), 0)
		service.onlyUser = ana.ID
		for range entries {
			service.Sweep(ctx)
		}
		first, err := st.OutboxEntry(ctx, ana.ID, entries[0].ID)
		if err != nil || first.Status != c.first {
			t.Fatalf("%s: the first is %s %q, %v", c.name, first.Status, first.Error, err)
		}
		second, err := st.OutboxEntry(ctx, ana.ID, entries[1].ID)
		if err != nil || second.Status != models.OutboxFailed || !strings.Contains(second.Error, c.want) || !strings.Contains(second.EarlierApplication, c.want) {
			t.Errorf("%s: the second is %s %q %q, %v", c.name, second.Status, second.Error, second.EarlierApplication, err)
		}
		if e.posted() != 1 {
			t.Errorf("%s: the employer got %d applications, want 1", c.name, e.posted())
		}
	}
}
