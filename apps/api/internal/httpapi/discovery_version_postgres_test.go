package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
)

// An edit of the discovery settings or a source that changed since it was
// opened answers 409 with discovery_changed and keeps the other edit; without
// a version it saves as before.
func TestDiscoveryEditsRefuseAStaleVersionPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "discovery-stale-"+time.Now().Format("20060102150405.000000")+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = st.DB.Exec(ctx, `DELETE FROM users WHERE id=$1`, u.ID) })
	const secret = "discovery-stale-test-secret"
	token, err := auth.Token(u.ID, u.Email, secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{Store: st, Discovery: discovery.NewService(st), Secret: secret, TokenTTL: time.Hour}).Handler()
	send := func(method, path, body string, want int, into any) {
		t.Helper()
		w := call(t, h, method, path, token, body)
		if w.Code != want {
			t.Fatalf("%s %s %s: %d %s, want %d", method, path, body, w.Code, w.Body, want)
		}
		if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
			t.Fatalf("%s %s: %s", method, path, w.Body)
		}
	}
	refused := func(path, body, message string) {
		t.Helper()
		var problem struct{ Error, Code string }
		send(http.MethodPut, path, body, http.StatusConflict, &problem)
		if problem.Code != DiscoveryChangedCode || !strings.Contains(problem.Error, message) || !strings.Contains(problem.Error, "not saved") {
			t.Fatalf("PUT %s: %+v", path, problem)
		}
	}

	const settings = "/api/discovery/settings"
	var x models.DiscoverySettings
	send(http.MethodGet, settings, "", http.StatusOK, &x)
	if x.Version != 1 {
		t.Fatalf("settings nobody saved: %+v", x)
	}
	send(http.MethodPut, settings, `{"enabled":false,"interval_minutes":360,"auto_prepare":true,"min_score":90,"max_jobs_per_run":100,"version":1}`, http.StatusOK, &x)
	refused(settings, `{"enabled":true,"interval_minutes":360,"auto_prepare":true,"min_score":75,"max_jobs_per_run":100,"version":1}`, "The discovery settings were changed")
	send(http.MethodGet, settings, "", http.StatusOK, &x)
	if x.Enabled || x.MinScore != 90 || x.Version != 2 {
		t.Fatalf("the refused save must change nothing: %+v", x)
	}
	send(http.MethodPut, settings, `{"enabled":false,"interval_minutes":360,"auto_prepare":true,"min_score":60,"max_jobs_per_run":100}`, http.StatusOK, &x)
	if x.MinScore != 60 || x.Version != 3 {
		t.Fatalf("a save without a version: %+v", x)
	}

	var s models.DiscoverySource
	send(http.MethodPost, "/api/discovery/sources", `{"provider":"greenhouse","name":"Example","identifier":"example","active":true,"version":7}`, http.StatusCreated, &s)
	if s.Version != 1 {
		t.Fatalf("a new source starts at version 1 whatever it names: %+v", s)
	}
	if err := st.UpdateDiscoverySourceResult(ctx, u.ID, s.ID, "board not found"); err != nil {
		t.Fatal(err)
	}
	path := "/api/discovery/sources/" + s.ID
	send(http.MethodPut, path, `{"provider":"greenhouse","name":"Example","identifier":" example ","active":false,"version":1}`, http.StatusOK, &s)
	if s.Active || s.Version != 2 || s.LastError != "board not found" {
		t.Fatalf("pausing keeps the crawl error: %+v", s)
	}
	refused(path, `{"provider":"greenhouse","name":"Renamed","identifier":"example","active":true,"version":1}`, "This source was changed")
	var listed []models.DiscoverySource
	send(http.MethodGet, "/api/discovery/sources", "", http.StatusOK, &listed)
	if len(listed) != 1 || listed[0].Active || listed[0].Name != "Example" || listed[0].Version != 2 {
		t.Fatalf("the refused edit must change nothing: %+v", listed)
	}
	s = models.DiscoverySource{}
	send(http.MethodPut, path, `{"provider":"greenhouse","name":"Renamed","identifier":"example-two","active":true}`, http.StatusOK, &s)
	if s.Name != "Renamed" || s.Version != 3 || s.LastError != "" {
		t.Fatalf("another board, saved without a version: %+v", s)
	}
	var problem struct{ Error, Code string }
	send(http.MethodPut, "/api/discovery/sources/00000000-0000-0000-0000-000000000000", `{"provider":"greenhouse","name":"Example","identifier":"example","active":true,"version":1}`, http.StatusNotFound, &problem)
	send(http.MethodPost, "/api/discovery/sources", `{"provider":"greenhouse","name":"Second","identifier":"second","active":true}`, http.StatusCreated, &s)
	send(http.MethodPut, path, `{"provider":"greenhouse","name":"Second","identifier":"second","active":true,"version":3}`, http.StatusConflict, &problem)
	if problem.Code != "" {
		t.Fatalf("another source's rule is a different refusal: %+v", problem)
	}
}
