package sender

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// An account deleted while its application is being sent: before the post,
// nothing is sent; during it, the one post is the last. Either way the sweep
// goes on to the next user, and a later one finds nothing to send again. Runs
// on a migrated database named by JOBPILOT_TEST_DATABASE_URL, and is skipped
// without one.
func TestSweepCopesWithADeletedAccountPostgres(t *testing.T) {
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

	for _, tc := range []struct {
		name, during string
		posts        int
	}{
		{"before the post", http.MethodGet, 0},
		{"during the post", http.MethodPost, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := time.Now().Format("20060102150405.000000")
			// due is a user with an application approved that many hours ago.
			due := func(name string, hours int) (models.User, models.OutboxEntry) {
				t.Helper()
				user, err := st.CreateUser(ctx, "sweep-deleted-"+name+"-"+run+"@example.test", "not a real hash")
				if err != nil {
					t.Fatal(err)
				}
				if err := st.SaveProfile(ctx, user.ID, models.Profile{GivenName: "Ana", Email: "ana@example.test", WorkAuthorization: "No sponsorship required"}); err != nil {
					t.Fatal(err)
				}
				cv, err := st.SaveCV(ctx, user.ID, models.CVDocument{Kind: "base", Filename: name + "-cv.pdf", Format: "pdf", ContentType: "application/pdf", Approved: true, Fingerprint: "sweep-deleted-" + name + run}, []byte("%PDF-1.4 "+name))
				if err != nil {
					t.Fatal(err)
				}
				job, err := st.CreateDiscoveredJob(ctx, user.ID, "", "", "", "", "sweep-deleted-"+name+"-"+run, models.JobInput{
					Title: "Backend Engineer", Company: "Sweep Deleted Test " + run, Description: "Build services.", ApplyURL: "https://example.test/deleted-" + name + "-" + run,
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
				return user, entry
			}
			leaving, _ := due("leaving", 3)
			staying, next := due("staying", 1)

			fake := newEmployer(t)
			var deleted atomic.Bool
			var postsThen atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == tc.during && deleted.CompareAndSwap(false, true) {
					if err := st.DeleteAccount(ctx, leaving.ID, leaving.Email); err != nil {
						t.Errorf("deleting the account of an application being sent: %v", err)
					}
				} else if r.Method == http.MethodGet && deleted.Load() {
					postsThen.Store(int32(fake.posted()))
				}
				fake.server.Config.Handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			service := New(st, NewGreenhouse(server.URL), 0)
			service.onlyUser = leaving.ID + "," + staying.ID
			service.Sweep(ctx)
			if !deleted.Load() {
				t.Fatal("the employer's form was never reached, so nothing was deleted meanwhile")
			}
			if got := int(postsThen.Load()); got != tc.posts {
				t.Errorf("%d posts for the deleted account, want %d", got, tc.posts)
			}
			if got, err := st.OutboxEntry(ctx, staying.ID, next.ID); err != nil || got.Status != models.OutboxSent {
				t.Errorf("the next user's application: %s (%v), want it sent", got.Status, err)
			}
			posted := fake.posted()
			service.Sweep(ctx)
			if fake.posted() != posted || posted != tc.posts+1 {
				t.Errorf("%d posts after one sweep and %d after the second, want %d", posted, fake.posted(), tc.posts+1)
			}
		})
	}
}
