package jobpilot

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// versionedDiscovery stores one object as an API at contract 38 does. Another
// edit, other, lands just before each of the first stale saves.
type versionedDiscovery struct {
	get, put string
	list     bool
	stored   map[string]any
	other    map[string]any
	stale    int
	sent     []any
}

func (d *versionedDiscovery) answer(route string, body map[string]any) (int, string) {
	switch route {
	case d.get:
		raw, _ := json.Marshal(d.stored)
		if d.list {
			return 200, "[" + string(raw) + "]"
		}
		return 200, string(raw)
	case d.put:
		d.sent = append(d.sent, body["version"])
		if d.stale > 0 {
			d.stale--
			d.save(d.other)
		}
		if body["version"] != d.stored["version"] {
			return 409, `{"error":"Changed since it was opened.","code":"discovery_changed"}`
		}
		delete(body, "version")
		d.save(body)
		raw, _ := json.Marshal(d.stored)
		return 200, string(raw)
	}
	return 0, ""
}

func (d *versionedDiscovery) save(body map[string]any) {
	maps.Copy(d.stored, body)
	d.stored["version"] = d.stored["version"].(float64) + 1
}

func versionedSettings(stale int) (string, map[string]any, *versionedDiscovery) {
	return "set_discovery_settings", map[string]any{"min_score": 90}, &versionedDiscovery{
		get: "GET /api/discovery/settings", put: "PUT /api/discovery/settings", stale: stale,
		stored: map[string]any{"enabled": false, "interval_minutes": 360.0, "auto_prepare": true, "min_score": 75.0, "max_jobs_per_run": 100.0, "version": 4.0},
		other:  map[string]any{"max_jobs_per_run": 7.0},
	}
}

func versionedSource(stale int) (string, map[string]any, *versionedDiscovery) {
	return "update_discovery_source", map[string]any{"id": "s-1", "name": "Renamed"}, &versionedDiscovery{
		get: "GET /api/discovery/sources", put: "PUT /api/discovery/sources/s-1", list: true, stale: stale,
		stored: map[string]any{"id": "s-1", "provider": "greenhouse", "name": "Example", "identifier": "example", "search_query": "Go", "excluded_search_query": "", "active": true, "version": 4.0},
		other:  map[string]any{"active": false},
	}
}

func runVersioned(t *testing.T, tool string, args map[string]any, d *versionedDiscovery) (*mcp.CallToolResult, string) {
	t.Helper()
	cs, f := session(t)
	f.mu.Lock()
	f.app = d.answer
	f.mu.Unlock()
	return call(t, cs, tool, args)
}

// The version read goes back with the edit. When another edit lands in
// between, the values are read again and only the named ones changed.
func TestDiscoveryEditsKeepAnEditMadeMeanwhile(t *testing.T) {
	for _, stale := range []int{0, 1, 2} {
		tool, args, d := versionedSettings(stale)
		if res, text := runVersioned(t, tool, args, d); res.IsError {
			t.Fatalf("%s: %s", tool, text)
		}
		want := map[bool]float64{true: 7, false: 100}[stale > 0]
		if d.stored["min_score"] != 90.0 || d.stored["max_jobs_per_run"] != want || len(d.sent) != stale+1 || d.sent[0] != 4.0 {
			t.Fatalf("%s after %d other edits: %+v", tool, stale, d)
		}
		tool, args, d = versionedSource(stale)
		if res, text := runVersioned(t, tool, args, d); res.IsError {
			t.Fatalf("%s: %s", tool, text)
		}
		if d.stored["name"] != "Renamed" || d.stored["active"] != (stale == 0) || len(d.sent) != stale+1 || d.sent[0] != 4.0 {
			t.Fatalf("%s after %d other edits: %+v", tool, stale, d)
		}
	}
}

func TestDiscoveryEditsGiveUpWhenTheValuesKeepChanging(t *testing.T) {
	for what, make := range map[string]func(int) (string, map[string]any, *versionedDiscovery){"the discovery settings": versionedSettings, "the source": versionedSource} {
		tool, args, d := make(9)
		res, text := runVersioned(t, tool, args, d)
		if !res.IsError || !strings.Contains(text, what+" kept changing") || !strings.Contains(text, "none of its changes were saved") {
			t.Fatalf("%s: %s", tool, text)
		}
		if len(d.sent) != 3 || d.stored["min_score"] == 90.0 || d.stored["name"] == "Renamed" {
			t.Fatalf("%s should stop after three tries with nothing saved: %+v", tool, d)
		}
	}
}

// Another conflict, such as a source that already exists, is not tried again.
func TestDiscoveryEditsReportAnotherConflictOnce(t *testing.T) {
	const duplicate = "a discovery source with the same provider, identifier, and query already exists"
	cs, f := session(t)
	puts := 0
	f.mu.Lock()
	f.app = func(route string, _ map[string]any) (int, string) {
		if !strings.HasPrefix(route, "PUT ") {
			return 0, ""
		}
		puts++
		return 409, `{"error":"` + duplicate + `"}`
	}
	f.mu.Unlock()
	if res, text := call(t, cs, "update_discovery_source", map[string]any{"id": "s-1", "search_query": "rust"}); !res.IsError || !strings.Contains(text, duplicate) || puts != 1 {
		t.Fatalf("%d saves: %s", puts, text)
	}
}
