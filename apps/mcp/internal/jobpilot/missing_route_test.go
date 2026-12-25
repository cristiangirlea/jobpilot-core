package jobpilot

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// toolArguments is what the tools that need arguments are called with below. A
// new tool with required arguments needs a line here.
var toolArguments = map[string]map[string]any{
	"add_discovery_source":        {"provider": "greenhouse", "name": "Example", "identifier": "example"},
	"add_to_blacklist":            {"company_name": "Example"},
	"approve_answer":              {"answer_id": "a-1"},
	"approve_cv":                  {"cv_id": "cv-1"},
	"cancel_outbox_entry":         {"outbox_id": "o-1"},
	"compose_application":         {"job_id": "job-1"},
	"create_application":          {"job_id": "job-1"},
	"detect_board":                {"url": "https://example.test/jobs/1"},
	"draft_follow_up":             {"application_id": "app-1"},
	"generate_documents":          {"job_id": "job-1"},
	"get_application":             {"application_id": "app-1"},
	"get_cv":                      {"cv_id": "cv-1"},
	"get_job":                     {"job_id": "job-1"},
	"get_outbox_entry":            {"outbox_id": "o-1"},
	"propose_outbox_correction":   {"outbox_id": "o-1", "version": 1, "cover_letter": "Example", "basis": "Example"},
	"add_external_outcome":        {"application_id": "a-1", "outcome": map[string]any{"event_key": "example-2", "status": "rejected", "source": "email", "evidence_ref": "example-2", "evidence_kind": "rejection"}},
	"import_external_application": {"record": map[string]any{"external_key": "example-1", "employer": "Example", "title": "Engineer", "status": "applied", "source": "email", "evidence_ref": "example-1", "evidence_kind": "email"}},
	"import_job":                  {"title": "Engineer", "company": "Example", "description": "An invented job.", "apply_url": "https://example.test/jobs/1"},
	"prepare_interview":           {"application_id": "app-1"},
	"propose_profile_repair":      {"source_cv_id": "cv-1"},
	"report_job_unavailable":      {"job_id": "job-1"},
	"resolve_screening_answers":   {"job_id": "job-1", "questions": []map[string]any{{"text": "Notice period"}}},
	"save_answer":                 {"question_text": "Notice period", "answer": "One month"},
	"set_discovery_settings":      {"interval_minutes": 720},
	"set_filters":                 {"name": "Example"},
	"tailor_cv_for_job":           {"job_id": "job-1"},
	"update_application_status":   {"application_id": "app-1", "status": "applied"},
	"update_discovery_source":     {"id": "s-1", "name": "Example"},
	"upload_cv":                   {"path": "example.pdf"},
	"validate_discovery_source":   {"provider": "greenhouse", "name": "Example", "identifier": "example"},
}

// connectTo starts the server against an API that answers everything but the
// health check with rest.
func connectTo(t *testing.T, rest http.Handler) *mcp.ClientSession {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "contract": keepApprovedContract})
	})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			mux.ServeHTTP(w, r)
			return
		}
		rest.ServeHTTP(w, r)
	}))
	t.Cleanup(api.Close)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "example.pdf"), []byte("%PDF-1.4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(Options{BaseURL: api.URL, Token: "test-token", CVDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err = NewServer(client, "test", slog.New(slog.DiscardHandler)).Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// callEveryTool returns what each tool says against that API.
func callEveryTool(t *testing.T, rest http.Handler) map[string]string {
	t.Helper()
	cs := connectTo(t, rest)
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) < 40 {
		t.Fatalf("expected every tool, got %d", len(tools.Tools))
	}
	said := map[string]string{}
	for _, tool := range tools.Tools {
		args := toolArguments[tool.Name]
		if args == nil {
			args = map[string]any{}
		}
		res, text := call(t, cs, tool.Name, args)
		if !res.IsError {
			t.Errorf("%s: expected an error, got %s", tool.Name, text)
		}
		said[tool.Name] = text
	}
	return said
}

var saysUpdateTheAPI = regexp.MustCompile(`(?i)(update|upgrade) the (JobPilot )?API`)

// Two tools name the feature the API lacks instead of its age.
func explainsTheMissingRoute(tool, text string) bool {
	why := map[string]string{"draft_follow_up": "does not support follow-up drafts", "prepare_interview": "does not offer interview preparation yet"}[tool]
	older := strings.Contains(text, "The JobPilot API is older than this tool")
	return saysUpdateTheAPI.MatchString(text) && (older || why != "" && strings.Contains(text, why))
}

// The router's own answers come from a real one, so this also notices if their
// text changes.
func TestEveryToolSaysTheAPIIsOlderWhenItsRouteIsMissing(t *testing.T) {
	otherMethod := http.NewServeMux()
	otherMethod.HandleFunc("OPTIONS /", func(http.ResponseWriter, *http.Request) {})
	for name, router := range map[string]http.Handler{"no such path": http.NewServeMux(), "no such method": otherMethod} {
		for tool, text := range callEveryTool(t, router) {
			if !explainsTheMissingRoute(tool, text) {
				t.Errorf("%s, %s: %s", name, tool, text)
			}
		}
	}
}

// A tool that reads first, or has a second route, says it for that one too.
func TestALaterRequestToAMissingRouteSaysTheAPIIsOlder(t *testing.T) {
	api := http.NewServeMux()
	for path, body := range map[string]string{
		"GET /api/discovery/settings": `{"interval_minutes":720,"min_score":50,"max_jobs_per_run":50}`,
		"GET /api/discovery/sources":  `[{"id":"s-1","provider":"greenhouse","name":"Example","identifier":"example"}]`,
		"GET /api/profile/repairs":    `[]`,
	} {
		api.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
	}
	cs := connectTo(t, api)
	for tool, args := range map[string]map[string]any{
		"set_discovery_settings":  toolArguments["set_discovery_settings"],
		"update_discovery_source": toolArguments["update_discovery_source"],
		"get_profile_repairs":     {"proposal_id": "p-1"},
	} {
		if res, text := call(t, cs, tool, args); !res.IsError || !explainsTheMissingRoute(tool, text) {
			t.Errorf("%s: %s", tool, text)
		}
	}
	if res, text := call(t, cs, "get_profile_repairs", map[string]any{}); res.IsError {
		t.Errorf("the routes the API has still work: %s", text)
	}
}

// The API's own refusals, and an answer from something in front of it, are not
// a missing route.
func TestAnAnswerThatIsNotTheRoutersDoesNotBlameTheAPIsAge(t *testing.T) {
	for name, body := range map[string]string{
		"missing record": `{"error":"Record not found."}`,
		"router's words": `{"error":"404 page not found"}`,
		"method's words": `{"error":"Method Not Allowed"}`,
		"proxy page":     "<html><body>404 page not found</body></html>",
		"empty":          "",
	} {
		for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
			rest := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			})
			for tool, text := range callEveryTool(t, rest) {
				if saysUpdateTheAPI.MatchString(text) {
					t.Errorf("%s with %d, %s: %s", name, status, tool, text)
				}
				if name == "missing record" && !strings.Contains(text, "Record not found") {
					t.Errorf("%d, %s dropped the API's message: %s", status, tool, text)
				}
			}
		}
	}
}
