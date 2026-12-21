package sender

import (
	"context"
	"os"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// A sweep sends the next user's due application while the profile of the
// user whose application is oldest is being written, and sends that one once
// the write has ended. Runs on a migrated database named by
// JOBPILOT_TEST_DATABASE_URL, and is skipped without one.
func TestSweepPassesOverABusyProfilePostgres(t *testing.T) {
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
	// due is a user with an application approved that many hours ago.
	due := func(name string, hours int) (string, models.OutboxEntry) {
		t.Helper()
		user, err := st.CreateUser(ctx, "sweep-busy-"+name+"-"+run+"@example.test", "not a real hash")
		if err != nil {
			t.Fatal(err)
		}
		// What the profile answers in the entry come from.
		if err := st.SaveProfile(ctx, user.ID, models.Profile{GivenName: "Ana", Email: "ana@example.test", WorkAuthorization: "No sponsorship required"}); err != nil {
			t.Fatal(err)
		}
		cv, err := st.SaveCV(ctx, user.ID, models.CVDocument{Kind: "base", Filename: name + "-cv.pdf", Format: "pdf", ContentType: "application/pdf", Approved: true, Fingerprint: "sweep-busy-" + name + run}, []byte("%PDF-1.4 "+name))
		if err != nil {
			t.Fatal(err)
		}
		job, err := st.CreateDiscoveredJob(ctx, user.ID, "", "", "", "", "sweep-busy-"+name+"-"+run, models.JobInput{
			Title: "Backend Engineer", Company: "Sweep Busy Test " + run, Description: "Build services.", ApplyURL: "https://example.test/busy-" + name + "-" + run,
		})
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, user.ID, models.OutboxEntry{
			JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, ATSProvider: "greenhouse",
			CVDocumentID: cv.ID, CoverLetter: "Dear team,\nI would like to apply.",
			Form: map[string]any{"board": "fakeco", "job_id": "1"}, Answers: answers(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApproveOutboxEntry(ctx, user.ID, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE application_outbox SET approved_at=now()-make_interval(hours => $2) WHERE id=$1`, entry.ID, hours); err != nil {
			t.Fatal(err)
		}
		return user.ID, entry
	}
	status := func(user, id string) models.OutboxEntry {
		t.Helper()
		entry, err := st.OutboxEntry(ctx, user, id)
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}

	busy, oldest := due("oldest", 3)
	free, next := due("next", 1)

	// An open profile write holds the user's profile lock, as SaveProfile does.
	write, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer write.Rollback(ctx)
	if _, err := write.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('profile:' || $1::text, 0))`, busy); err != nil {
		t.Fatal(err)
	}

	e := newEmployer(t)
	service := New(st, NewGreenhouse(e.server.URL), 0)
	service.onlyUser = busy + "," + free
	service.Sweep(ctx)
	if got := status(free, next.ID); got.Status != models.OutboxSent || e.posted() != 1 || e.files["resume"] != "next-cv.pdf:%PDF-1.4 next" {
		t.Fatalf("want the next user's application sent while the oldest one's profile is being written, got %s %q, %d posts, %v", got.Status, got.Error, e.posted(), e.files)
	}
	if got := status(busy, oldest.ID); got.Status != models.OutboxApproved {
		t.Fatalf("the application passed over is %s %q, want it still approved", got.Status, got.Error)
	}

	if err := write.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	service.Sweep(ctx)
	if got := status(busy, oldest.ID); got.Status != models.OutboxSent || e.posted() != 2 || e.files["resume"] != "oldest-cv.pdf:%PDF-1.4 oldest" {
		t.Fatalf("want the application passed over sent once the write ended, got %s %q, %d posts, %v", got.Status, got.Error, e.posted(), e.files)
	}
}
