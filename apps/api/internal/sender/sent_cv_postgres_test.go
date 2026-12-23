package sender

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// A sent entry records the very file the employer got.
func TestSentEntryNamesItsFilePostgres(t *testing.T) {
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
	ana, err := st.CreateUser(ctx, "sent-file-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProfile(ctx, ana.ID, models.Profile{GivenName: "Ana", Email: "ana@example.test", WorkAuthorization: "No sponsorship required"}); err != nil {
		t.Fatal(err)
	}
	data := []byte("%PDF-1.4 the file")
	cv, err := st.SaveCV(ctx, ana.ID, models.CVDocument{Kind: "base", Filename: "ana-cv.pdf", Format: "pdf", ContentType: "application/pdf", Approved: true, Fingerprint: "sent-file-" + run}, data)
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.CreateDiscoveredJob(ctx, ana.ID, "", "", "", "", "sent-file-"+run, models.JobInput{Title: "Backend Engineer", Company: "Sent File " + run, ApplyURL: "https://example.test/sent-file-" + run})
	if err != nil {
		t.Fatal(err)
	}
	entry, err := st.SaveOutboxEntry(ctx, ana.ID, models.OutboxEntry{JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, ATSProvider: "greenhouse",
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
	service := New(st, NewGreenhouse(e.server.URL), 0)
	service.onlyUser = ana.ID
	service.Sweep(ctx)
	got, err := st.OutboxEntry(ctx, ana.ID, entry.ID)
	if err != nil || got.Status != models.OutboxSent {
		t.Fatalf("expected sent, got %s %s, %v", got.Status, got.Error, err)
	}
	sum := sha256.Sum256(data)
	want := models.SentCV{DocumentID: cv.ID, Filename: "ana-cv.pdf", Fingerprint: hex.EncodeToString(sum[:])}
	if e.files["resume"] != "ana-cv.pdf:"+string(data) || got.SentCV == nil || *got.SentCV != want {
		t.Fatalf("posted %q, recorded %+v, want %+v", e.files["resume"], got.SentCV, want)
	}
}
