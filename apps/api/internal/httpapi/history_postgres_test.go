package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

func TestHistoryAuthorizationPostgres(t *testing.T) {
	dsn := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated throwaway database")
	}
	ctx := context.Background()
	pool, e := database.Open(ctx, dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	st := store.New(pool)
	run := fmt.Sprint(time.Now().UnixNano())
	ana, e := st.CreateUser(ctx, "history-api-ana-"+run+"@example.test", "fake")
	if e != nil {
		t.Fatal(e)
	}
	bob, e := st.CreateUser(ctx, "history-api-bob-"+run+"@example.test", "fake")
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Exec(ctx, `DELETE FROM users WHERE id IN ($1,$2)`, ana.ID, bob.ID)
	read, _, e := st.CreateAgentToken(ctx, ana.ID, "read", []string{auth.ScopeRead}, nil)
	if e != nil {
		t.Fatal(e)
	}
	rw, _, e := st.CreateAgentToken(ctx, ana.ID, "write", []string{auth.ScopeRead, auth.ScopeWrite}, nil)
	if e != nil {
		t.Fatal(e)
	}
	const secret = "history-test-only"
	bobSession, e := auth.Token(bob.ID, bob.Email, secret, time.Hour)
	if e != nil {
		t.Fatal(e)
	}
	sender := &kicks{}
	h := (&Server{Store: st, Secret: secret, Sender: sender}).Handler()
	request := func(method, path, token string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		h.ServeHTTP(w, r)
		return w
	}
	in := models.HistoryImport{Mode: "preview", Record: models.ExternalApplicationInput{ExternalKey: "history-api:1", Employer: "Synthetic Closed Ltd", Status: "rejected", AppliedAt: "2023-02-01", OutcomeAt: "2023-03-01", Source: "synthetic", EvidenceKind: "rejection", EvidenceRef: "archive:1"}}
	for _, token := range []string{"", read} {
		w := request("POST", "/api/application-history/import", token, in)
		if w.Code != 401 && w.Code != 403 {
			t.Fatal("write scope", w.Code, w.Body.String())
		}
	}
	w := request("POST", "/api/application-history/import", rw, in)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var p models.HistoryPreview
	if e = json.Unmarshal(w.Body.Bytes(), &p); e != nil {
		t.Fatal(e)
	}
	in.Mode = "commit"
	in.PreviewToken = p.PreviewToken
	w = request("POST", "/api/application-history/import", rw, in)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var committed models.HistoryPreview
	if e = json.Unmarshal(w.Body.Bytes(), &committed); e != nil {
		t.Fatal(e)
	}
	in.Record.EvidenceRef = "changed"
	w = request("POST", "/api/application-history/import", rw, in)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "reconciliation") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("GET", "/api/application-history", read, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "2023-02-01") {
		t.Fatal(w.Code, w.Body.String())
	}
	later := models.OutcomeImport{Outcome: models.ExternalOutcomeInput{EventKey: "history-api:2", Status: "interview", OccurredAt: "2023-02-20", Source: "synthetic", EvidenceKind: "interview", EvidenceRef: "archive:2"}}
	outcomes := "/api/application-history/" + committed.Record.ID + "/outcomes"
	for _, token := range []string{"", read} {
		if w = request("POST", outcomes, token, later); w.Code != 401 && w.Code != 403 {
			t.Fatal("write scope of an outcome", w.Code, w.Body.String())
		}
	}
	for _, target := range []string{outcomes, "/api/application-history/not-an-id/outcomes"} {
		if w = request("POST", target, bobSession, later); w.Code != 404 || strings.Contains(w.Body.String(), "Synthetic") {
			t.Fatal("an outcome on another account's application", w.Code, w.Body.String())
		}
	}
	var shown models.OutcomePreview
	if w = request("POST", outcomes, rw, later); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &shown) != nil || shown.Action != "create" || shown.LatestStatus != "rejected" {
		t.Fatal("an older outcome previewed", w.Code, w.Body.String())
	}
	later.Mode = "commit"
	if w = request("POST", outcomes, rw, later); w.Code != 409 || !strings.Contains(w.Body.String(), "preview_token") {
		t.Fatal("committed without its preview", w.Code, w.Body.String())
	}
	later.PreviewToken = shown.PreviewToken
	if w = request("POST", outcomes, rw, later); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	later.Outcome.EvidenceKind = "alert"
	if w = request("POST", outcomes, rw, later); w.Code != 422 || !strings.Contains(w.Body.String(), "prove no outcome") {
		t.Fatal("an alert as an outcome", w.Code, w.Body.String())
	}
	if w = request("POST", outcomes, rw, map[string]any{"outcome": later.Outcome, "body": "Dear applicant"}); w.Code != 400 {
		t.Fatal("an unknown field", w.Code, w.Body.String())
	}
	if w = request("GET", "/api/application-history", read, nil); w.Code != 200 || !strings.Contains(w.Body.String(), "archive:2") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("GET", "/api/application-history?after=not-a-cursor", read, nil)
	if w.Code != 400 {
		t.Fatal("unknown cursor", w.Code, w.Body.String())
	}
	w = request("GET", "/api/application-history", bobSession, nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "archive:1") {
		t.Fatal("tenant leak", w.Code, w.Body.String())
	}
	if sender.n != 0 {
		t.Fatal("history kicked sender", sender.n)
	}
}
