package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// Approving an application is the user's consent to send it, so the route
// refuses agent tokens whatever their scopes, while the same user's browser
// session approves. Cancelling stays open to a write-scoped token. This runs
// on a migrated database named by JOBPILOT_TEST_DATABASE_URL, and is skipped
// without one; CI's integration job provides it.
func TestApprovingNeedsABrowserSessionAgainstPostgres(t *testing.T) {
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
	email := "consent-" + run + "@example.test"
	user, err := st.CreateUser(ctx, email, "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.CreateDiscoveredJob(ctx, user.ID, "", "", "", "", "consent-"+run, models.JobInput{
		Title: "Backend Engineer", Company: "Consent Test " + run, Description: "Build services.", ApplyURL: "https://example.test/consent-" + run,
	})
	if err != nil {
		t.Fatal(err)
	}
	cv, err := st.SaveCV(ctx, user.ID, models.CVDocument{Kind: "tailored", Filename: "cv.pdf", Format: "pdf", Approved: true, Fingerprint: "consent-" + run, Parsed: map[string]any{"tailored": map[string]any{"summary": "", "skills": []string{}, "experiences": []any{}}}}, []byte("%PDF-1.4 test"))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := st.SaveOutboxEntry(ctx, user.ID, models.OutboxEntry{JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID})
	if err != nil {
		t.Fatal(err)
	}

	const secret = "consent-test-secret"
	agent, _, err := st.CreateAgentToken(ctx, user.ID, "consent-test", []string{auth.ScopeRead, auth.ScopeWrite}, nil)
	if err != nil {
		t.Fatal(err)
	}
	session, err := auth.Token(user.ID, email, secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sender := &kicks{}
	h := (&Server{Store: st, Secret: secret, FrontendURL: "http://localhost:3000", Sender: sender}).Handler()
	postBody := func(path, token, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		h.ServeHTTP(w, r)
		return w
	}
	// What a page showing the first version sends.
	post := func(path, token string) *httptest.ResponseRecorder { return postBody(path, token, `{"version":1}`) }
	status := func(body *httptest.ResponseRecorder) string {
		var x struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(body.Body.Bytes(), &x)
		return x.Status
	}

	w := post("/api/outbox/"+entry.ID+"/approve", agent)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "consent to send") {
		t.Fatalf("a write-scoped agent token must not approve, got %d %s", w.Code, w.Body.String())
	}
	if sender.n != 0 {
		t.Fatal("a refused approval must not wake the sender")
	}
	if stored, err := st.OutboxEntry(ctx, user.ID, entry.ID); err != nil || stored.Status != models.OutboxReady {
		t.Fatalf("a refused approval must leave the entry ready, got %+v, %v", stored, err)
	}

	for body, want := range map[string]int{"": 400, "null": 422, "{}": 422, `{"version":0}`: 422, `{"version":-1}`: 422, `{"version":"1"}`: 400, `{"version":1.5}`: 400, `{"version":1} x`: 400, `{"version":1}{"version":1}`: 400, `{"version":1,"approved":true}`: 400, `{"version":2}`: 409} {
		if w = postBody("/api/outbox/"+entry.ID+"/approve", session, body); w.Code != want {
			t.Fatalf("approving with %q = %d %s, want %d", body, w.Code, w.Body.String(), want)
		}
	}

	if w = post("/api/outbox/"+entry.ID+"/approve", session); w.Code != http.StatusOK || status(w) != models.OutboxApproved {
		t.Fatalf("the user's session must approve, got %d %s", w.Code, w.Body.String())
	}
	if sender.n != 1 {
		t.Fatalf("an approval should wake the sender once, got %d", sender.n)
	}

	// While it is being sent, the entry can be neither approved nor cancelled.
	if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='sending' WHERE id=$1`, entry.ID); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"approve", "cancel"} {
		if w = post("/api/outbox/"+entry.ID+"/"+action, session); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "being sent") {
			t.Fatalf("%s while sending must be a 409, got %d %s", action, w.Code, w.Body.String())
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE application_outbox SET status='approved' WHERE id=$1`, entry.ID); err != nil {
		t.Fatal(err)
	}
	if w = post("/api/outbox/00000000-0000-0000-0000-000000000000/approve", session); w.Code != http.StatusNotFound {
		t.Fatalf("a missing entry is a 404, got %d %s", w.Code, w.Body.String())
	}

	if w = post("/api/outbox/"+entry.ID+"/cancel", agent); w.Code != http.StatusOK || status(w) != models.OutboxCancelled {
		t.Fatalf("a write-scoped agent token may still cancel, got %d %s", w.Code, w.Body.String())
	}
	if w = post("/api/outbox/"+entry.ID+"/approve", session); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Prepare it again") {
		t.Fatalf("a cancelled entry's approval is a 409 saying what to do, got %d %s", w.Code, w.Body.String())
	}

	// A page still open on what was there before covers none of what is now,
	// whether the new content waits for approval or was approved elsewhere.
	again, err := st.SaveOutboxEntry(ctx, user.ID, models.OutboxEntry{JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: cv.ID, CoverLetter: "Another letter."})
	if err != nil || again.ID != entry.ID {
		t.Fatalf("prepare again: %+v, %v", again, err)
	}
	stale := func(what, want string) {
		t.Helper()
		w := post("/api/outbox/"+entry.ID+"/approve", session)
		var problem struct{ Error, Code string }
		if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || w.Code != http.StatusConflict || problem.Code != OutboxChangedCode || problem.Error == "" {
			t.Fatalf("%s: an approval of the older version is a 409 with its code, got %d %s", what, w.Code, w.Body.String())
		}
		if stored, err := st.OutboxEntry(ctx, user.ID, entry.ID); err != nil || stored.Status != want || stored.CoverLetter != "Another letter." {
			t.Fatalf("%s: the entry must stay %s, got %+v, %v", what, want, stored, err)
		}
	}
	woken := sender.n
	stale("prepared again", models.OutboxReady)
	var shown models.OutboxEntry
	w = httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/outbox/"+entry.ID, nil)
	r.Header.Set("Authorization", "Bearer "+session)
	h.ServeHTTP(w, r)
	if err := json.Unmarshal(w.Body.Bytes(), &shown); err != nil || shown.Version != 2 {
		t.Fatalf("the entry says its version, got %s", w.Body.String())
	}
	if w = postBody("/api/outbox/"+entry.ID+"/approve", session, `{"version":2}`); w.Code != http.StatusOK || status(w) != models.OutboxApproved {
		t.Fatalf("the version shown now approves, got %d %s", w.Code, w.Body.String())
	}
	stale("approved elsewhere", models.OutboxApproved)
	if sender.n != woken+1 {
		t.Fatalf("only the approval that stood wakes the sender, got %d", sender.n-woken)
	}
}
