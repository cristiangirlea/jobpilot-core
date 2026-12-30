package jobpilot

import (
	"net/http"
	"strings"
	"testing"
)

func TestGetApplicationTellsItsTimeline(t *testing.T) {
	const events = `{"events":[{"id":"application_event:1","kind":"not_sent","occurred_at":"2026-09-13T00:00:00Z","recorded_at":"2026-09-13T00:00:00Z","actor":"sender","certainty":"unconfirmed","summary":"It may have arrived.","detail":"No answer."}],"total":31}`
	asked, status, body := []string{}, http.StatusOK, events
	api := http.NewServeMux()
	api.HandleFunc("GET /api/applications/{id}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"application":` + application + `,"documents":` + documents + `,"blocked":false,"block_reasons":[]}`))
	})
	older := connectTo(t, api)
	newer := http.NewServeMux()
	newer.Handle("/", api)
	newer.HandleFunc("GET /api/applications/{id}/timeline", func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.PathValue("id")+" "+r.URL.RawQuery)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
	cs := connectTo(t, newer)

	res, text := call(t, cs, "get_application", map[string]any{"application_id": "app-1"})
	if res.IsError {
		t.Fatal(text)
	}
	if got := structured[ApplicationView](t, res); got.Timeline == nil || got.Total != 31 || len(got.Events) != 1 || got.Events[0].Certainty != "unconfirmed" || got.Application.ID != "app-1" {
		t.Fatalf("lost the timeline: %s", text)
	}
	if res, text = call(t, cs, "get_application", map[string]any{"application_id": "app-1", "timeline": 200}); res.IsError {
		t.Fatal(text)
	}
	if got := strings.Join(asked, ", "); got != "app-1 limit=20, app-1 limit=200" {
		t.Errorf("asked %s", got)
	}
	for _, n := range []int{-1, 201} {
		if res, text = call(t, cs, "get_application", map[string]any{"application_id": "app-1", "timeline": n}); !res.IsError || !strings.Contains(text, "1 to 200") {
			t.Errorf("timeline %d: %s", n, text)
		}
	}
	body = `{"events":[],"total":0}`
	if _, text = call(t, cs, "get_application", map[string]any{"application_id": "app-1"}); !strings.Contains(text, `"timeline":[]`) {
		t.Errorf("an empty timeline: %s", text)
	}
	// A timeline that failed is not told as one without events.
	for _, answer := range []struct {
		status int
		body   string
	}{{http.StatusInternalServerError, `{"error":"Unavailable."}`}, {http.StatusOK, `{}`}, {http.StatusOK, `{"events":null,"total":0}`}} {
		status, body = answer.status, answer.body
		if res, text = call(t, cs, "get_application", map[string]any{"application_id": "app-1"}); !res.IsError {
			t.Errorf("%d %s: %s", status, body, text)
		}
	}
	if res, text = call(t, older, "get_application", map[string]any{"application_id": "app-1"}); res.IsError || strings.Contains(text, "timeline") {
		t.Errorf("an API without timelines: %s", text)
	}
}
