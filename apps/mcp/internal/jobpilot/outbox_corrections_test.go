package jobpilot

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// An agent reads an entry, proposes wording for what it read and reads the
// proposal back; accepting it is the user's.
func TestProposeOutboxCorrection(t *testing.T) {
	const pending = `{"id":"co-1","target":"answer","field":"first_name","label":"First name","before":"Octavian","text":"Octav","basis":"The profile's name","proposed_by":"agent","status":"pending","version":7,"created_at":"2026-09-21T00:00:00Z"}`
	used := strings.NewReplacer(`"co-1"`, `"co-0"`, `"pending"`, `"replaced"`, `"created_at"`, `"accepted_at":"2026-09-20T00:00:00Z","decided_at":"2026-09-21T00:00:00Z","created_at"`).Replace(pending)
	stored := strings.Replace(outboxEntry, `"id":"ob-1",`, `"id":"ob-1","version":7,"form":{"skipped":["Gender","Disability status"]},`, 1)
	corrected := strings.Replace(stored, `"id":"ob-1",`, `"id":"ob-1","corrections":[`+pending+`,`+used+`],`, 1)
	var sent map[string]any
	api := http.NewServeMux()
	api.HandleFunc("GET /api/outbox/{id}", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, stored) })
	api.HandleFunc("POST /api/outbox/{id}/corrections", func(w http.ResponseWriter, r *http.Request) {
		sent = nil
		if json.NewDecoder(r.Body).Decode(&sent) != nil || r.PathValue("id") != "ob-1" {
			t.Errorf("unexpected request: %v", sent)
		}
		if sent["version"] != 7.0 {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"This application changed since you read it, so nothing was changed. Read it again.","code":"outbox_changed"}`)
			return
		}
		stored = corrected
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, stored)
	})
	cs := connectTo(t, api)

	res, text := call(t, cs, "get_outbox_entry", map[string]any{"outbox_id": "ob-1"})
	read := structured[OutboxDetail](t, res)
	if !reflect.DeepEqual(read.LeftBlank, []string{"Gender", "Disability status"}) {
		t.Errorf("the questions left to the user: %q", read.LeftBlank)
	}
	if read.Version != 7 || len(read.Corrections) != 0 {
		t.Fatalf("the entry to correct: %s", text)
	}
	args := map[string]any{"outbox_id": "ob-1", "version": read.Version, "field": "first_name", "answer": "Octav", "basis": "The profile's name"}
	if res, text = call(t, cs, "propose_outbox_correction", args); res.IsError {
		t.Fatal(text)
	}
	want := map[string]any{"proposed_by": "agent", "version": 7.0, "field": "first_name", "answer": "Octav", "basis": "The profile's name"}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %v, want %v", sent, want)
	}
	holds := func(where string) {
		t.Helper()
		got := structured[OutboxDetail](t, res)
		if len(got.Corrections) != 2 || got.Corrections[1].AcceptedAt == nil || got.Corrections[1].Status != "replaced" || got.Corrections[1].AcceptedAt.Format(time.RFC3339) != "2026-09-20T00:00:00Z" || got.Corrections[1].DecidedAt == nil || got.Corrections[1].DecidedAt.Format(time.RFC3339) != "2026-09-21T00:00:00Z" || got.Corrections[0].Text != "Octav" || got.Corrections[0].Status != "pending" || got.Corrections[0].Basis == "" || got.Answers[0].Answer != "Octavian" {
			t.Errorf("%s: %s", where, text)
		}
	}
	holds("proposing")
	res, text = call(t, cs, "get_outbox_entry", map[string]any{"outbox_id": "ob-1"})
	holds("reading back")

	args["version"] = 6
	if res, text = call(t, cs, "propose_outbox_correction", args); !res.IsError || !strings.Contains(text, "Read it again") {
		t.Errorf("a changed entry: %s", text)
	}
	args["outbox_id"] = " "
	if res, text = call(t, cs, "propose_outbox_correction", args); !res.IsError || !strings.Contains(text, "outbox_id is required") {
		t.Errorf("no entry named: %s", text)
	}
}
