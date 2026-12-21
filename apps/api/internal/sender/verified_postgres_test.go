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

// An application approved while the server sent no email is not sent once it
// does, until its account's address is verified. Nothing reaches the employer,
// the entry says why, and a verified account's later entry still goes.
func TestSweepSendsOnlyForVerifiedAccountsPostgres(t *testing.T) {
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

	approved := func(userID, name string) models.OutboxEntry {
		t.Helper()
		key := "sweep-verified-" + name + "-" + run
		job, err := st.CreateDiscoveredJob(ctx, userID, "", "", "", "", key, models.JobInput{Title: "Engineer", Company: "Sweep Verified " + run, Description: "Build.", ApplyURL: "https://example.test/" + key})
		if err != nil {
			t.Fatal(err)
		}
		cv, err := st.SaveCV(ctx, userID, models.CVDocument{Kind: "base", Filename: "ana-cv.pdf", Format: "pdf", ContentType: "application/pdf", Approved: true, Fingerprint: "sweep-verified-" + run}, []byte("%PDF-1.4 ana"))
		if err != nil {
			t.Fatal(err)
		}
		entry, err := st.SaveOutboxEntry(ctx, userID, models.OutboxEntry{
			JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, ATSProvider: "greenhouse", CVDocumentID: cv.ID,
			Form: map[string]any{"board": "fakeco", "job_id": "1"}, Answers: answers(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.ApproveOutboxEntry(ctx, userID, entry.ID, entry.Version); err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(ctx, `UPDATE application_outbox SET approved_at=approved_at-interval '1 hour' WHERE id=$1`, entry.ID); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	for _, tc := range []struct {
		name                  string
		verified, mailOn, out bool
	}{
		{"unverified with email on", false, true, false},
		{"verified with email on", true, true, true},
		{"unverified with email off", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user, err := st.CreateUser(ctx, "sweep-verified-"+time.Now().Format("150405.000000000")+"@example.test", "not a real hash")
			if err != nil {
				t.Fatal(err)
			}
			// What the profile answers in the entry come from.
			if err := st.SaveProfile(ctx, user.ID, models.Profile{GivenName: "Ana", Email: "ana@example.test", WorkAuthorization: "No sponsorship required"}); err != nil {
				t.Fatal(err)
			}
			if tc.verified {
				if _, err = pool.Exec(ctx, `UPDATE users SET email_verified_at=now() WHERE id=$1`, user.ID); err != nil {
					t.Fatal(err)
				}
			}
			entry := approved(user.ID, user.ID)
			employer := newEmployer(t)
			service := New(st, NewGreenhouse(employer.server.URL), 0)
			service.onlyUser, service.VerifiedOnly = user.ID, tc.mailOn
			service.Sweep(ctx)
			service.Sweep(ctx)
			got, err := st.OutboxEntry(ctx, user.ID, entry.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.out {
				if got.Status != models.OutboxSent || employer.posted() != 1 {
					t.Fatalf("want it sent once, got %s %q and %d posts", got.Status, got.Error, employer.posted())
				}
				return
			}
			if got.Status != models.OutboxFailed || got.Error != store.SendUnverified || employer.posted() != 0 {
				t.Fatalf("want it refused unsent, got %s %q and %d posts", got.Status, got.Error, employer.posted())
			}

			// Verified and prepared again, it can be approved and sent.
			if _, err = pool.Exec(ctx, `UPDATE users SET email_verified_at=now() WHERE id=$1`, user.ID); err != nil {
				t.Fatal(err)
			}
			entry.Status = models.OutboxReady
			if entry, err = st.SaveOutboxEntry(ctx, user.ID, entry); err != nil {
				t.Fatal(err)
			}
			if _, err = st.ApproveOutboxEntry(ctx, user.ID, entry.ID, entry.Version); err != nil {
				t.Fatal(err)
			}
			if _, err = pool.Exec(ctx, `UPDATE application_outbox SET approved_at=approved_at-interval '1 hour' WHERE id=$1`, entry.ID); err != nil {
				t.Fatal(err)
			}
			service.Sweep(ctx)
			if got, err = st.OutboxEntry(ctx, user.ID, entry.ID); err != nil || got.Status != models.OutboxSent || employer.posted() != 1 {
				t.Fatalf("want it sent after verifying, got %s %q (%v)", got.Status, got.Error, err)
			}
		})
	}
}
