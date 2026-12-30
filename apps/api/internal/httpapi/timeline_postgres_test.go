package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/models"
)

// The timeline names who did what, is read with the read scope, and is
// nobody else's.
func TestApplicationTimelinePostgres(t *testing.T) {
	e := newComposeEnv(t, "timeline", nil)
	ana, bob := e.applicant("timeline-ana"), e.applicant("timeline-bob")
	token := func(scopes ...string) string {
		t.Helper()
		out, _, err := e.st.CreateAgentToken(e.ctx, ana.user.ID, fmt.Sprint("timeline-", len(scopes)), scopes, nil)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	reader, writer := token(auth.ScopeRead), token(auth.ScopeRead, auth.ScopeWrite)
	code, entry := ana.compose(ana.posting("Backend Engineer"))
	if code != http.StatusCreated {
		t.Fatalf("compose: %d %+v", code, entry)
	}
	path := "/api/applications/" + entry.ApplicationID
	for _, by := range []string{writer, ana.session} {
		status := map[string]string{writer: "ready", ana.session: "withdrawn"}[by]
		if w := call(t, e.h, http.MethodPatch, path, by, `{"status":"`+status+`"}`); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", status, w.Code, w.Body)
		}
	}
	read := func(by, query string) models.Timeline {
		t.Helper()
		w := call(t, e.h, http.MethodGet, path+"/timeline"+query, by, "")
		var out models.Timeline
		if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || err != nil {
			t.Fatalf("%d %s %v", w.Code, w.Body, err)
		}
		return out
	}
	did := []string{}
	for _, x := range read(reader, "").Events {
		did = append(did, x.Kind+" by "+x.Actor)
	}
	if got, want := strings.Join(did, ", "), "created by user, prepared by user, status_changed by agent, status_changed by user"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got := read(ana.session, "?limit=1"); len(got.Events) != 1 || got.Total != 4 || got.Events[0].Summary != "Status changed from ready to withdrawn" {
		t.Errorf("the newest: %+v", got)
	}
	for _, query := range []string{"0", "201", "-1", "many"} {
		if w := call(t, e.h, http.MethodGet, path+"/timeline?limit="+query, ana.session, ""); w.Code != http.StatusBadRequest {
			t.Errorf("limit %s: %d %s", query, w.Code, w.Body)
		}
	}
	for by, want := range map[string]int{bob.session: http.StatusNotFound, "": http.StatusUnauthorized} {
		if w := call(t, e.h, http.MethodGet, path+"/timeline", by, ""); w.Code != want || strings.Contains(w.Body.String(), "events") {
			t.Errorf("want %d, got %d %s", want, w.Code, w.Body)
		}
	}
}
