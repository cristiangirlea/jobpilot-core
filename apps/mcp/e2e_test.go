package main

// TestEndToEnd drives the built binary over stdio against a live JobPilot API,
// the way Claude Code would. It seeds a fresh user through the REST API, then
// exercises every read tool and every write tool, including the rejection
// lock. It skips unless an API origin is supplied:
//
//	go test -run TestEndToEnd -v . -args -api http://localhost:8080

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var apiFlag = flag.String("api", os.Getenv("JOBPILOT_E2E_API_URL"), "JobPilot API origin for the end-to-end test; empty skips it")

type rest struct {
	t     *testing.T
	ctx   context.Context
	http  *http.Client
	base  string
	token string
}

func (r *rest) call(method, path string, body, out any) {
	r.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			r.t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(r.ctx, method, r.base+path, reader)
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if r.token != "" {
		req.Header.Set("Authorization", "Bearer "+r.token)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		r.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		r.t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, data)
	}
	if out != nil {
		if err = json.Unmarshal(data, out); err != nil {
			r.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

// approve releases an application as the outbox page does: for the version it
// was shown at.
func (r *rest) approve(id string, out any) {
	r.t.Helper()
	var shown struct {
		Version int64 `json:"version"`
	}
	r.call("GET", "/api/outbox/"+id, nil, &shown)
	r.call("POST", "/api/outbox/"+id+"/approve", shown, out)
}

type jobResult struct {
	Job struct {
		ID string `json:"id"`
	} `json:"job"`
	Match struct {
		Rejected bool `json:"rejected"`
		Score    int  `json:"score"`
	} `json:"match"`
}

func TestEndToEnd(t *testing.T) {
	api := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(*apiFlag), "/"), "/api")
	if api == "" {
		t.Skip("pass -api <origin> or set JOBPILOT_E2E_API_URL to run against a live API")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Seed a fresh, isolated user the same way scripts/smoke.ps1 does.
	email := fmt.Sprintf("mcp-e2e-%d@example.test", time.Now().UnixNano())
	password := "mcp-e2e-password"
	r := &rest{t: t, ctx: ctx, http: &http.Client{Timeout: 30 * time.Second}, base: api}
	var registered struct {
		Token string `json:"token"`
	}
	r.call("POST", "/api/auth/register", map[string]string{"email": email, "password": password}, &registered)
	r.token = registered.Token
	r.call("PUT", "/api/profile", map[string]any{
		"name": "MCP Candidate", "email": email, "phone": "+400000000", "location": "Bucharest, Romania",
		"linkedin": "", "github": "", "portfolio": "", "current_title": "Senior Backend Engineer",
		"desired_titles": []string{"Backend Engineer"}, "seniorities": []string{"mid", "senior"}, "years_experience": 7,
		"certifications": []string{}, "languages": []string{"English"}, "salary_expectation": 90000, "rate_expectation": 0, "currency": "EUR",
		"work_preference": []string{"remote"}, "preferred_countries": []string{"Romania"}, "preferred_timezones": []string{"EET"},
		"work_authorization": "EU citizen", "notice_period": "30 days", "industry_preferences": []string{"Software"}, "summary": "",
		"experiences": []any{}, "skills": []any{}, "projects": []any{},
	}, nil)
	r.call("POST", "/api/experiences", map[string]any{"company": "CurrentCo", "company_domain": "current.example", "title": "Senior Backend Engineer", "start_date": "2022", "end_date": "", "current": true, "description": "Built backend services."}, nil)
	r.call("POST", "/api/skills", map[string]any{"name": "Go", "level": "advanced", "years": 5}, nil)
	r.call("POST", "/api/skills", map[string]any{"name": "PostgreSQL", "level": "advanced", "years": 5}, nil)
	r.call("POST", "/api/filters", map[string]any{
		"name": "MCP filter", "active": true, "included_titles": []string{"Backend Engineer"}, "excluded_title_words": []string{"unpaid"},
		"locations": []string{"Romania"}, "remote_types": []string{"remote"}, "min_salary": 90000, "currency": "EUR",
		"employment_types": []string{"full-time"}, "excluded_industries": []string{"Gambling"}, "required_skills": []string{"Go", "PostgreSQL"},
		"included_technologies": []string{"Go"}, "excluded_technologies": []string{"PHP"}, "max_age_days": 30,
	}, nil)
	// The accepted job is this run's own: one stored by an earlier run keeps
	// the date it was posted, and the filter turns it down after 30 days.
	var rejected, accepted jobResult
	r.call("POST", "/api/jobs", map[string]any{
		"title": "Backend Engineer", "company": "CurrentCo LLC", "company_domain": "", "location": "Romania", "remote_type": "remote",
		"salary_min": 90000, "salary_max": 110000, "currency": "EUR", "employment_type": "full-time", "industry": "Software",
		"description": "Build services with Go and PostgreSQL.", "apply_url": "https://example.test/apply-rejected",
	}, &rejected)
	r.call("POST", "/api/jobs", map[string]any{
		"title": "Senior Backend Engineer", "company": "Fresh Systems GmbH", "company_domain": "fresh.example", "location": "Bucharest, Romania", "remote_type": "remote",
		"salary_min": 95000, "salary_max": 110000, "currency": "EUR", "employment_type": "full-time", "industry": "Software",
		"description": "Build reliable backend services with Go and PostgreSQL.", "apply_url": fmt.Sprintf("https://example.test/apply-accepted-%d", time.Now().UnixNano()),
		"posted_at": time.Now().UTC().Format(time.RFC3339),
	}, &accepted)
	if !rejected.Match.Rejected || accepted.Match.Rejected || accepted.Match.Score < 70 {
		t.Fatalf("seed did not produce one rejected and one strong job: %+v %+v", rejected, accepted)
	}

	// Build the real binary and talk to it over stdio, logging in with
	// email and password so the lazy-login path is exercised too.
	bin := filepath.Join(t.TempDir(), "jobpilot-mcp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	// Run the server the recommended way: a scoped agent token, not the
	// user's password.
	var agent struct {
		Token string `json:"token"`
	}
	r.call("POST", "/api/tokens", map[string]any{"name": "mcp-e2e", "scopes": []string{"read", "write"}}, &agent)
	if !strings.HasPrefix(agent.Token, "jpat_") {
		t.Fatalf("expected an agent token, got %q", agent.Token)
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "JOBPILOT_API_URL="+api, "JOBPILOT_TOKEN="+agent.Token, "JOBPILOT_EMAIL=", "JOBPILOT_PASSWORD=")
	cmd.Stderr = os.Stderr
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e", Version: "0"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	// The live API must report a contract at least as new as this server
	// requires, or the notes guard would refuse status-only updates.
	var health struct {
		Contract int `json:"contract"`
	}
	r.call("GET", "/api/health", nil, &health)
	if health.Contract < 1 {
		t.Fatalf("the API reports contract %d; this server needs at least 1", health.Contract)
	}

	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	descriptions := map[string]string{}
	for _, tool := range tools.Tools {
		descriptions[tool.Name] = tool.Description
	}
	// Compare the set, not the count, so adding a tool is a deliberate edit
	// here rather than a number nobody can interpret.
	want := map[string]bool{
		"get_profile": true, "list_jobs": true, "get_job": true, "import_external_application": true, "add_external_outcome": true, "list_external_applications": true, "list_applications": true,
		"get_application": true, "get_dashboard": true, "list_discovery_runs": true,
		"get_filters": true, "list_discovery_sources": true, "validate_discovery_source": true,
		"generate_documents": true, "create_application": true, "update_application_status": true,
		"draft_follow_up": true,
		"run_discovery":   true, "import_job": true, "add_discovery_source": true,
		"get_ai_status": true, "list_answers": true, "resolve_screening_answers": true,
		"save_answer": true, "approve_answer": true, "list_cvs": true, "get_cv": true,
		"upload_cv": true, "approve_cv": true, "tailor_cv_for_job": true, "compose_application": true,
		"propose_profile_repair": true, "get_profile_repairs": true, "list_outbox": true, "get_outbox_entry": true, "cancel_outbox_entry": true, "propose_outbox_correction": true,
		"detect_board": true, "list_board_suggestions": true,
		"report_job_unavailable": true, "set_filters": true, "list_pending_decisions": true,
		"prepare_interview": true,
		"list_blacklist":    true, "add_to_blacklist": true,
		"get_discovery_settings": true, "set_discovery_settings": true,
		"update_discovery_source": true, "find_jobs_for_profile": true, "get_catalog_summary": true,
	}
	for _, tool := range tools.Tools {
		if !want[tool.Name] {
			t.Errorf("unexpected tool %q", tool.Name)
		}
		delete(want, tool.Name)
	}
	for name := range want {
		t.Errorf("missing tool %q", name)
	}
	if prompts, err := cs.ListPrompts(ctx, nil); err != nil || len(prompts.Prompts) != 3 {
		t.Fatalf("expected the three prompts, got %v (%v)", prompts, err)
	}

	call := func(name string, args map[string]any) (map[string]any, string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var text strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text.WriteString(tc.Text)
			}
		}
		out, _ := res.StructuredContent.(map[string]any)
		return out, text.String(), res.IsError
	}
	ids := func(out map[string]any, key string) []string {
		var found []string
		items, _ := out[key].([]any)
		for _, item := range items {
			m, _ := item.(map[string]any)
			job, _ := m["job"].(map[string]any)
			if id, ok := job["id"].(string); ok {
				found = append(found, id)
			}
		}
		return found
	}
	contains := func(list []string, want string) bool {
		for _, x := range list {
			if x == want {
				return true
			}
		}
		return false
	}

	// Historical receipts need no posting text and do not create catalog jobs.
	historyRecord := map[string]any{"external_key": "synthetic:closed-receipt", "employer": "CurrentCo LLC", "requisition": "OLD-2024", "canonical_url": "https://example.test/closed-role", "status": "applied", "applied_at": "2024-01-12", "source": "synthetic archive", "evidence_kind": "application_receipt", "evidence_ref": "archive:receipt-2024", "cv_version": "sha256:synthetic-old-cv"}
	hp, ht, he := call("import_external_application", map[string]any{"record": historyRecord})
	if he || hp["action"] != "create" {
		t.Fatalf("history preview: %s", ht)
	}
	empty, ht, he := call("list_external_applications", nil)
	if he || len(empty["items"].([]any)) != 0 {
		t.Fatalf("preview wrote history: %s", ht)
	}
	commit := map[string]any{"record": historyRecord, "mode": "commit", "preview_token": hp["preview_token"]}
	hp, ht, he = call("import_external_application", commit)
	if he || hp["record"] == nil {
		t.Fatalf("history commit: %s", ht)
	}
	hp, ht, he = call("import_external_application", commit)
	if he || hp["action"] != "unchanged" {
		t.Fatalf("history retry: %s", ht)
	}
	historyRecord["status"] = "rejected"
	historyRecord["evidence_kind"] = "rejection"
	historyRecord["evidence_ref"] = "archive:rejection"
	historyRecord["outcome_at"] = "2024-01-20"
	_, ht, he = call("import_external_application", commit)
	if !he || !strings.Contains(ht, "reconciliation") {
		t.Fatalf("history overwrote outcome: %s", ht)
	}
	historyRecord["external_key"] = "ambiguous:receipt"
	historyRecord["evidence_kind"] = "generic_receipt"
	_, ht, he = call("import_external_application", map[string]any{"record": historyRecord})
	if !he || !strings.Contains(ht, "unknown") {
		t.Fatalf("ambiguous receipt accepted: %s", ht)
	}
	hp, ht, he = call("list_external_applications", map[string]any{"limit": 1})
	if he || !strings.Contains(ht, "2024-01-12") || !strings.Contains(ht, "synthetic-old-cv") || !strings.Contains(ht, "archive:receipt-2024") || strings.Contains(ht, "archive:rejection") {
		t.Fatalf("history readback: %s", ht)
	}
	outcome := map[string]any{"application_id": hp["items"].([]any)[0].(map[string]any)["id"], "outcome": map[string]any{
		"event_key": "synthetic:rejection", "status": "rejected", "occurred_at": "2024-01-20", "source": "synthetic archive", "evidence_kind": "rejection", "evidence_ref": "archive:rejection"}}
	hp, ht, he = call("add_external_outcome", outcome)
	if he || hp["action"] != "create" || hp["latest_status"] != "rejected" {
		t.Fatalf("outcome preview: %s", ht)
	}
	outcome["mode"], outcome["preview_token"] = "commit", hp["preview_token"]
	for _, want := range []string{"create", "unchanged"} {
		if hp, ht, he = call("add_external_outcome", outcome); he || hp["action"] != want {
			t.Fatalf("outcome commit, want %s: %s", want, ht)
		}
	}
	hp, ht, he = call("list_external_applications", nil)
	read, _ := hp["items"].([]any)[0].(map[string]any)
	if he || read["status"] != "applied" || read["evidence_ref"] != "archive:receipt-2024" || read["latest_status"] != "rejected" || !strings.Contains(ht, "synthetic:rejection") {
		t.Fatalf("outcome readback: %s", ht)
	}

	out, text, isErr := call("get_profile", nil)
	if isErr || out["name"] != "MCP Candidate" {
		t.Fatalf("get_profile: %s", text)
	}

	out, text, isErr = call("list_jobs", map[string]any{"min_score": 70})
	if isErr || !contains(ids(out, "jobs"), accepted.Job.ID) || contains(ids(out, "jobs"), rejected.Job.ID) {
		t.Fatalf("list_jobs accepted: %s", text)
	}
	if strings.Contains(text, "Build reliable backend services") {
		t.Fatal("list_jobs must not carry descriptions")
	}
	out, text, isErr = call("list_jobs", map[string]any{"state": "rejected"})
	if isErr || !contains(ids(out, "jobs"), rejected.Job.ID) || !strings.Contains(strings.ToLower(text), "employer") {
		t.Fatalf("list_jobs rejected: %s", text)
	}
	// The API pages: one job comes back, and the total still counts both.
	out, text, isErr = call("list_jobs", map[string]any{"state": "all", "limit": 1})
	if jobs, _ := out["jobs"].([]any); isErr || len(jobs) != 1 || out["total"] != float64(2) {
		t.Fatalf("list_jobs should return one job of two: %s", text)
	}

	out, text, isErr = call("get_job", map[string]any{"job_id": accepted.Job.ID})
	if isErr || !strings.Contains(text, "Build reliable backend services") {
		t.Fatalf("get_job: %s", text)
	}
	evaluation, _ := out["match"].(map[string]any)
	breakdown, _ := evaluation["breakdown"].(map[string]any)
	if len(breakdown) == 0 {
		t.Fatalf("get_job must include the breakdown: %s", text)
	}
	// The description names the components by hand, because this module
	// cannot import the API's matching package; the real API is the check.
	for component := range breakdown {
		if !strings.Contains(descriptions["get_job"], component) {
			t.Errorf("the API returns breakdown component %q, which the get_job description does not name", component)
		}
	}

	_, text, isErr = call("generate_documents", map[string]any{"job_id": rejected.Job.ID})
	if !isErr || !strings.Contains(text, "blocked") {
		t.Fatalf("generate_documents must be refused for the rejected job: %s", text)
	}
	out, text, isErr = call("generate_documents", map[string]any{"job_id": accepted.Job.ID})
	if isErr || !strings.Contains(fmt.Sprint(out["cover_letter"]), "Fresh Systems") {
		t.Fatalf("generate_documents: %s", text)
	}

	_, text, isErr = call("create_application", map[string]any{"job_id": rejected.Job.ID})
	if !isErr || !strings.Contains(text, "blocked") {
		t.Fatalf("create_application must be refused for the rejected job: %s", text)
	}
	out, text, isErr = call("create_application", map[string]any{"job_id": accepted.Job.ID})
	if isErr || out["status"] != "draft" {
		t.Fatalf("create_application: %s", text)
	}
	appID, _ := out["id"].(string)

	out, text, isErr = call("update_application_status", map[string]any{"application_id": appID, "status": "ready", "notes": "Prepared via MCP"})
	if isErr || out["status"] != "ready" || out["notes"] != "Prepared via MCP" {
		t.Fatalf("update to ready: %s", text)
	}
	out, text, isErr = call("update_application_status", map[string]any{"application_id": appID, "status": "applied"})
	if isErr || out["status"] != "applied" || out["notes"] != "Prepared via MCP" {
		t.Fatalf("update to applied must keep notes: %s", text)
	}

	out, text, isErr = call("get_application", map[string]any{"application_id": appID})
	if isErr {
		t.Fatalf("get_application: %s", text)
	}
	application, _ := out["application"].(map[string]any)
	documents, _ := out["documents"].(map[string]any)
	if application["status"] != "applied" || documents["cover_letter"] == "" || out["blocked"] != false {
		t.Fatalf("get_application: %s", text)
	}

	out, text, isErr = call("list_applications", map[string]any{"status": "applied"})
	if isErr {
		t.Fatalf("list_applications: %s", text)
	}
	if apps, _ := out["applications"].([]any); len(apps) != 1 {
		t.Fatalf("expected one applied application: %s", text)
	}

	// The apply engine, end to end with no AI provider configured.
	out, text, isErr = call("get_ai_status", nil)
	if isErr || out["enabled"] != false {
		t.Fatalf("the AI adapter should be disabled by default: %s", text)
	}

	if _, text, isErr = call("compose_application", map[string]any{"job_id": accepted.Job.ID}); !isErr || !strings.Contains(text, "already applied to this job") {
		t.Fatalf("compose_application must be refused for a job already applied to: %s", text)
	}
	if _, text, isErr = call("update_application_status", map[string]any{"application_id": appID, "status": "draft"}); isErr {
		t.Fatalf("back to draft: %s", text)
	}
	out, text, isErr = call("compose_application", map[string]any{"job_id": accepted.Job.ID})
	if isErr {
		t.Fatalf("compose_application: %s", text)
	}
	// example.test is not a readable ATS, so the entry must hold for review.
	if out["status"] != "needs_review" {
		t.Fatalf("expected needs_review for an unreadable form, got %v", out["status"])
	}
	if blockers, _ := out["blockers"].([]any); len(blockers) == 0 {
		t.Fatalf("an entry that cannot be sent must say why: %s", text)
	}
	if out["cover_letter"] == "" {
		t.Fatal("a cover letter must be written even with no AI provider")
	}
	outboxID, _ := out["id"].(string)

	out, text, isErr = call("get_outbox_entry", map[string]any{"outbox_id": outboxID})
	if isErr || out["status"] != "needs_review" {
		t.Fatalf("get_outbox_entry: %s", text)
	}

	out, text, isErr = call("resolve_screening_answers", map[string]any{
		"job_id": accepted.Job.ID,
		"questions": []any{
			map[string]any{"text": "Tell us about yourself", "kind": "textarea"},
			map[string]any{"text": "What is your gender?", "kind": "select", "options": []any{"Male", "Female", "Prefer not to say"}},
		},
	})
	if isErr {
		t.Fatalf("resolve_screening_answers: %s", text)
	}
	resolutions, _ := out["resolutions"].([]any)
	if len(resolutions) != 2 {
		t.Fatalf("expected one resolution per question: %s", text)
	}
	// A protected-characteristic question must never be answered.
	for _, r := range resolutions {
		m, _ := r.(map[string]any)
		if strings.Contains(fmt.Sprint(m["question"]), "gender") && m["answer"] != "" {
			t.Fatalf("a protected question must be left unanswered: %s", text)
		}
	}

	// The notification feed: the held entry waits for the user, a drafted
	// answer joins it, and each leaves the list once resolved.
	pending := func(kind, subject string) map[string]any {
		t.Helper()
		out, text, isErr := call("list_pending_decisions", nil)
		if isErr {
			t.Fatalf("list_pending_decisions: %s", text)
		}
		items, _ := out["items"].([]any)
		if open, _ := out["open"].(float64); int(open) < len(items) {
			t.Fatalf("open must count every open item: %s", text)
		}
		for _, item := range items {
			m, _ := item.(map[string]any)
			if m["kind"] == kind && m["subject_id"] == subject {
				return m
			}
		}
		return nil
	}
	if item := pending("outbox", outboxID); item == nil || !strings.Contains(fmt.Sprint(item["how_to_resolve"]), "only in the web app") {
		t.Fatalf("the held entry should wait for the user, with approval left to the web app: %v", item)
	}
	out, text, isErr = call("save_answer", map[string]any{"question_text": "What is your notice period?", "answer": "One month."})
	if isErr || out["approved"] != false {
		t.Fatalf("save_answer: %s", text)
	}
	draftID, _ := out["id"].(string)
	if item := pending("answer", draftID); item == nil || !strings.Contains(fmt.Sprint(item["how_to_resolve"]), "approve_answer") {
		t.Fatalf("an unapproved answer should wait for the user: %v", item)
	}
	if out, text, isErr = call("approve_answer", map[string]any{"answer_id": draftID}); isErr || out["approved"] != true {
		t.Fatalf("approve_answer: %s", text)
	}
	if item := pending("answer", draftID); item != nil {
		t.Fatalf("an approved answer must leave the list: %v", item)
	}

	_, text, isErr = call("cancel_outbox_entry", map[string]any{"outbox_id": outboxID})
	if isErr {
		t.Fatalf("cancel_outbox_entry: %s", text)
	}
	if item := pending("outbox", outboxID); item != nil {
		t.Fatalf("a cancelled entry must leave the list: %v", item)
	}
	if _, text, isErr = call("update_application_status", map[string]any{"application_id": appID, "status": "applied"}); isErr {
		t.Fatalf("applied again: %s", text)
	}
	if out, text, isErr = call("list_pending_decisions", map[string]any{"include_resolved": true}); isErr || !strings.Contains(text, draftID) {
		t.Fatalf("the resolved answer should stay in the history: %s", text)
	}

	out, text, isErr = call("detect_board", map[string]any{"url": "https://job-boards.greenhouse.io/grafanalabs"})
	if isErr || out["provider"] != "greenhouse" || out["identifier"] != "grafanalabs" {
		t.Fatalf("detect_board: %s", text)
	}

	// A readable employer form. The smoke flow composes against an apply URL
	// no reader supports, so its entries always carry a blocker and can never
	// be approved. Serving the form here reaches the approval path, and the
	// rule that rebuilding an approved entry withdraws the approval out loud.
	atsPort := os.Getenv("JOBPILOT_E2E_ATS_PORT")
	sent, chosenCV, chosenFile := false, "", "" // whether the API sent the approved application, and the CV chosen for it with its SHA-256
	if atsPort == "" {
		t.Log("JOBPILOT_E2E_ATS_PORT not set; skipping the employer-form section, which CI runs")
	} else {
		fake := serveFakeATS(t, atsPort)

		out, text, isErr = call("import_job", map[string]any{
			"title": "Senior Backend Engineer", "company": "Fake Greenhouse Co",
			"description": "Build reliable backend services with Go and PostgreSQL.",
			"apply_url":   "https://boards.greenhouse.io/fakeco/jobs/12345", "remote_type": "remote",
			"location": "Bucharest, Romania", "employment_type": "full-time",
			"salary_min": 95000, "salary_max": 120000, "currency": "EUR",
			"posted_at": time.Now().UTC().Format(time.RFC3339),
		})
		if isErr {
			t.Fatalf("import_job (greenhouse): %s", text)
		}
		ghJob, _ := out["job"].(map[string]any)
		if ghMatch, _ := out["match"].(map[string]any); ghMatch["rejected"] != false {
			t.Fatalf("the greenhouse job should be accepted: %s", text)
		}
		ghJobID, _ := ghJob["id"].(string)

		out, text, isErr = call("compose_application", map[string]any{"job_id": ghJobID})
		if isErr {
			t.Fatalf("compose_application (greenhouse): %s", text)
		}
		if out["ats_provider"] != "greenhouse" {
			t.Fatalf("the form was not read from the fake; is the API's ATS_GREENHOUSE_URL pointing at port %s? %s", atsPort, text)
		}
		if paths := fake.paths(); len(paths) == 0 || paths[0] != "/v1/boards/fakeco/jobs/12345" {
			t.Fatalf("the apply URL should route to board fakeco job 12345 on the fake, got %v", paths)
		}
		// This user has no CV, so compose prepares a tailored one from the
		// profile and holds the entry until it is approved. That is the one
		// blocker expected here, and approving content is an agent tool.
		blockers, _ := out["blockers"].([]any)
		if out["status"] != "needs_review" || len(blockers) != 1 || !strings.Contains(fmt.Sprint(blockers[0]), "tailored CV") {
			t.Fatalf("expected exactly the tailored-CV blocker, got status %v with blockers %v", out["status"], blockers)
		}
		ghCV, _ := out["cv_document_id"].(string)
		if ghCV == "" {
			t.Fatalf("the prepared CV should be referenced: %s", text)
		}
		if item := pending("cv", ghCV); item == nil || !strings.Contains(fmt.Sprint(item["how_to_resolve"]), "approve_cv") {
			t.Fatalf("the prepared CV should wait for the user: %v", item)
		}
		if out, text, isErr = call("approve_cv", map[string]any{"cv_id": ghCV}); isErr || out["approved"] != true {
			t.Fatalf("approve_cv: %s", text)
		}
		if item := pending("cv", ghCV); item != nil {
			t.Fatalf("an approved CV must leave the list: %v", item)
		}

		// With the CV approved, a rebuild reuses it and nothing blocks.
		out, text, isErr = call("compose_application", map[string]any{"job_id": ghJobID})
		if isErr {
			t.Fatalf("compose_application after approving the CV: %s", text)
		}
		if out["status"] != "ready" {
			t.Fatalf("expected no blockers once the CV is approved, got status %v with blockers %v", out["status"], out["blockers"])
		}
		if out["cv_decision"] == "generated" {
			t.Fatalf("an approved tailored CV should be reused, not written again: %s", text)
		}
		ghOutbox, _ := out["id"].(string)
		formAnswers, _ := out["answers"].([]any)
		if len(formAnswers) != 5 {
			t.Fatalf("expected all five form fields answered: %s", text)
		}
		for _, a := range formAnswers {
			m, _ := a.(map[string]any)
			if (m["source"] != "profile" && m["source"] != "cv") || m["answer"] == "" {
				t.Fatalf("every field on this form is answerable from the profile or the CV, got %v", m)
			}
		}

		// Approval is consent to send and stays with the user; this REST
		// call stands in for that click in the web app. It is deliberately
		// not an MCP tool.
		var approval struct {
			Status     string  `json:"status"`
			ApprovedAt *string `json:"approved_at"`
		}
		r.approve(ghOutbox, &approval)
		if approval.Status != "approved" || approval.ApprovedAt == nil {
			t.Fatalf("an entry with no blockers should approve, got %+v", approval)
		}

		out, text, isErr = call("compose_application", map[string]any{"job_id": ghJobID})
		if isErr {
			t.Fatalf("recompose: %s", text)
		}
		if out["status"] != "ready" {
			t.Fatalf("a rebuilt entry must wait for approval again, got %v", out["status"])
		}
		if !strings.Contains(text, "withdrew that approval") {
			t.Fatalf("rebuilding an approved entry must say the approval was withdrawn: %s", text)
		}
		if _, text, isErr = call("get_outbox_entry", map[string]any{"outbox_id": ghOutbox}); isErr || !strings.Contains(text, "withdrew that approval") {
			t.Fatalf("the notice must still be readable afterwards: %s", text)
		}
		// A proposed wording is read back and changes nothing; using it is the user's.
		read, text, isErr := call("get_outbox_entry", map[string]any{"outbox_id": ghOutbox})
		if isErr {
			t.Fatalf("get_outbox_entry: %s", text)
		}
		if _, text, isErr = call("propose_outbox_correction", map[string]any{"outbox_id": ghOutbox, "version": read["version"], "cover_letter": "Dear team, a proposed letter.", "basis": "The end-to-end test."}); isErr {
			t.Fatalf("propose_outbox_correction: %s", text)
		}
		now, text, isErr := call("get_outbox_entry", map[string]any{"outbox_id": ghOutbox})
		proposed, _ := now["corrections"].([]any)
		if isErr || len(proposed) != 1 || now["cover_letter"] != read["cover_letter"] || now["version"] != read["version"] || now["status"] != "ready" {
			t.Fatalf("a proposal must wait beside an unchanged entry: %s", text)
		}
		if x, _ := proposed[0].(map[string]any); x["text"] != "Dear team, a proposed letter." || x["proposed_by"] != "agent" || x["status"] != "pending" {
			t.Fatalf("the proposal reads back as %v", x)
		}
		// The user uploads and chooses another CV in the web app. A rebuild asked
		// for through MCP keeps that choice, and both show it, up to the file
		// that is sent.
		otherCV := r.uploadCV("another.txt", "MCP Candidate\n"+email+"\n\nSummary\nBackend engineer, seven years.\n\nSkills\nGo, PostgreSQL\n")
		if _, text, isErr = call("approve_cv", map[string]any{"cv_id": otherCV}); isErr {
			t.Fatalf("approve_cv (chosen): %s", text)
		}
		var shown, picked struct {
			Version      int64  `json:"version"`
			CVDocumentID string `json:"cv_document_id"`
			CVDecision   string `json:"cv_decision"`
			CV           struct {
				Fingerprint string `json:"fingerprint"`
			} `json:"cv"`
		}
		r.call("GET", "/api/outbox/"+ghOutbox, nil, &shown)
		r.call("POST", "/api/outbox/"+ghOutbox+"/cv", map[string]any{"cv_document_id": otherCV, "version": shown.Version}, &picked)
		if picked.CVDecision != "chosen" || picked.CVDocumentID != otherCV || picked.CV.Fingerprint == "" || picked.CV.Fingerprint == shown.CV.Fingerprint {
			t.Fatalf("the other CV should be recorded as the user's choice, got %+v after %+v", picked, shown)
		}
		chosenCV, chosenFile = otherCV, picked.CV.Fingerprint
		sameOutboxCV(t, r, call, ghOutbox, "cv", "id", "filename", "fingerprint", "kind", "approved")
		if out, text, isErr = call("compose_application", map[string]any{"job_id": ghJobID}); isErr || out["cv_decision"] != "chosen" || out["cv_document_id"] != otherCV {
			t.Fatalf("a rebuild must keep the CV the user chose: %s", text)
		}
		// The notice belongs to the transition: a rebuild of an entry that
		// was not approved has nothing to withdraw.
		if _, text, isErr = call("compose_application", map[string]any{"job_id": ghJobID}); isErr || strings.Contains(text, "withdrew that approval") {
			t.Fatalf("a second rebuild has no approval to withdraw: %s", text)
		}
		r.approve(ghOutbox, &approval)
		if approval.Status != "approved" {
			t.Fatalf("a rebuilt entry should be approvable again, got %+v", approval)
		}

		sameOutboxCV(t, r, call, ghOutbox, "cv", "id", "filename", "fingerprint", "kind", "approved")
		composeOtherBoards(t, call, fake, atsPort, email)
		sent = sendThroughForms(t, r, call, fake, ghOutbox, chosenCV, chosenFile)
	}

	// The employer-form section imports five more jobs when it runs: the
	// Greenhouse one, and an open and a gone posting on Ashby and Recruitee.
	// Sending imports one more, behind a CAPTCHA, and marks the sent one applied.
	expectedJobs, expectedApplied := float64(2), float64(1)
	if atsPort != "" {
		expectedJobs += 5
	}
	if sent {
		expectedJobs, expectedApplied = expectedJobs+1, expectedApplied+1
	}
	out, text, isErr = call("get_dashboard", nil)
	if isErr || out["applications_applied"] != expectedApplied || out["jobs_imported"] != expectedJobs {
		t.Fatalf("get_dashboard: %s", text)
	}

	_, text, isErr = call("list_discovery_runs", nil)
	if isErr {
		t.Fatalf("list_discovery_runs: %s", text)
	}

	// A read-only token must be refused a write tool, with a message that
	// tells the model this is a permission limit rather than a product rule.
	var readOnly struct {
		Token string `json:"token"`
	}
	r.call("POST", "/api/tokens", map[string]any{"name": "mcp-e2e-read", "scopes": []string{"read"}}, &readOnly)
	limited := exec.Command(bin)
	limited.Env = append(os.Environ(), "JOBPILOT_API_URL="+api, "JOBPILOT_TOKEN="+readOnly.Token, "JOBPILOT_EMAIL=", "JOBPILOT_PASSWORD=")
	limited.Stderr = os.Stderr
	limitedSession, err := mcp.NewClient(&mcp.Implementation{Name: "e2e-read", Version: "0"}, nil).Connect(ctx, &mcp.CommandTransport{Command: limited}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer limitedSession.Close()
	readRes, err := limitedSession.CallTool(ctx, &mcp.CallToolParams{Name: "get_profile"})
	if err != nil || readRes.IsError {
		t.Fatalf("a read token must still read: %v", err)
	}
	writeRes, err := limitedSession.CallTool(ctx, &mcp.CallToolParams{Name: "create_application", Arguments: map[string]any{"job_id": accepted.Job.ID}})
	if err != nil {
		t.Fatal(err)
	}
	var refusal strings.Builder
	for _, c := range writeRes.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			refusal.WriteString(tc.Text)
		}
	}
	if !writeRes.IsError || !strings.Contains(refusal.String(), "scope") {
		t.Fatalf("a read token must be refused a write tool with a scope message: %s", refusal.String())
	}
	if res, err := limitedSession.CallTool(ctx, &mcp.CallToolParams{Name: "list_pending_decisions"}); err != nil || res.IsError {
		t.Fatalf("a read token must read what waits for the user: %v", err)
	}

	out, text, isErr = call("get_filters", nil)
	if isErr {
		t.Fatalf("get_filters: %s", text)
	}
	if filters, _ := out["filters"].([]any); len(filters) != 1 {
		t.Fatalf("expected the seeded filter: %s", text)
	}

	// A manual import lands in the shared catalog and is evaluated. Its link is
	// this run's own: a second report on one posting closes it for everyone.
	out, text, isErr = call("import_job", map[string]any{
		"title": "Staff Backend Engineer", "company": "Imported Systems BV",
		"description": "Build reliable backend services with Go and PostgreSQL.",
		"apply_url":   fmt.Sprintf("https://example.test/apply-imported-%d", time.Now().UnixNano()), "remote_type": "remote",
		"location": "Bucharest, Romania", "employment_type": "full-time",
		"salary_min": 95000, "salary_max": 120000, "currency": "EUR",
		"posted_at": time.Now().UTC().Format(time.RFC3339),
	})
	if isErr {
		t.Fatalf("import_job: %s", text)
	}
	job, _ := out["job"].(map[string]any)
	match, _ := out["match"].(map[string]any)
	if job["id"] == "" || match["rejected"] != false {
		t.Fatalf("the imported job should be accepted: %s", text)
	}
	if strings.Contains(text, "Build reliable backend services with Go and PostgreSQL.") {
		t.Fatal("import_job must not echo the description back")
	}

	// Reported gone: its example.test link cannot confirm it, and nobody else
	// has reported it, so it leaves this user's lists and stays open.
	importedID, _ := job["id"].(string)
	out, text, isErr = call("report_job_unavailable", map[string]any{"job_id": importedID})
	if isErr || out["closed"] != false || out["hidden_for_you"] != true {
		t.Fatalf("one unconfirmed report should hide the job from this user only: %s", text)
	}
	out, text, isErr = call("list_jobs", map[string]any{"state": "all", "limit": 100})
	if isErr || contains(ids(out, "jobs"), importedID) {
		t.Fatalf("a reported job should leave the reporter's list: %s", text)
	}

	// Importing a job at an excluded employer still succeeds, but rejected.
	out, text, isErr = call("import_job", map[string]any{
		"title": "Backend Engineer", "company": "CurrentCo",
		"description": "Build services.", "apply_url": "https://example.test/apply-excluded",
	})
	if isErr {
		t.Fatalf("import_job for an excluded employer should still return a result: %s", text)
	}
	match, _ = out["match"].(map[string]any)
	job, _ = out["job"].(map[string]any)
	if match["rejected"] != true {
		t.Fatalf("an excluded employer must be rejected: %s", text)
	}
	if job["apply_url"] != nil && job["apply_url"] != "" {
		t.Fatalf("a rejected import must not carry an apply URL: %s", text)
	}

	if atsPort != "" {
		boardTermsChooseTitles(t, call)
		// A board's name is its postings' company, so this run's own name keeps
		// an earlier run's postings in the shared catalog from being these.
		prefix := fmt.Sprintf("Board %d ", time.Now().UnixNano())
		discoveryShareAndCounters(t, r, call, prefix)
		discoveryRecognisesReposts(t, r, call, prefix)
	}
	remainingAppTools(t, call)
	filterPresetsFromTheAgent(t, call, accepted.Job.ID)
}

// remainingAppTools uses only this test's invented account. The extra job is
// imported after the dashboard count assertions and has its own company, so
// blacklisting it cannot affect the earlier application flow.
func remainingAppTools(t *testing.T, call func(string, map[string]any) (map[string]any, string, bool)) {
	t.Helper()
	settings, text, isErr := call("get_discovery_settings", nil)
	if isErr {
		t.Fatalf("get_discovery_settings: %s", text)
	}
	changed, text, isErr := call("set_discovery_settings", map[string]any{"enabled": false, "interval_minutes": 720, "max_jobs_per_run": 6})
	if isErr || changed["enabled"] != false || changed["interval_minutes"] != float64(720) || changed["max_jobs_per_run"] != float64(6) || changed["min_score"] != settings["min_score"] || changed["auto_prepare"] != settings["auto_prepare"] {
		t.Fatalf("settings merge: %s", text)
	}
	source, text, isErr := call("add_discovery_source", map[string]any{"provider": "arbeitnow", "name": "MCP paused source", "search_query": "Go", "excluded_search_query": "PHP", "active": false})
	if isErr {
		t.Fatalf("add source for edits: %s", text)
	}
	id, _ := source["id"].(string)
	if id == "" {
		t.Fatal("added source has no id")
	}
	source, text, isErr = call("update_discovery_source", map[string]any{"id": id, "name": "MCP renamed source", "active": true})
	if isErr || source["name"] != "MCP renamed source" || source["active"] != true || source["provider"] != "arbeitnow" || source["search_query"] != "Go" || source["excluded_search_query"] != "PHP" {
		t.Fatalf("source rename/resume must keep queries: %s", text)
	}
	source, text, isErr = call("update_discovery_source", map[string]any{"id": id, "search_query": "Rust", "excluded_search_query": "Sales", "active": false})
	if isErr || source["active"] != false || source["search_query"] != "Rust" || source["excluded_search_query"] != "Sales" || source["name"] != "MCP renamed source" {
		t.Fatalf("source pause/query edit must keep name: %s", text)
	}
	// Restore the schedule after pausing our source. Pass only editable fields.
	restore := map[string]any{}
	for _, key := range []string{"enabled", "interval_minutes", "auto_prepare", "min_score", "max_jobs_per_run"} {
		restore[key] = settings[key]
	}
	if _, text, isErr = call("set_discovery_settings", restore); isErr {
		t.Fatalf("restore settings: %s", text)
	}
	if _, text, isErr = call("update_discovery_source", map[string]any{"id": "00000000-0000-0000-0000-000000000000", "active": false}); !isErr || !strings.Contains(text, "404") {
		t.Fatalf("unknown source: %s", text)
	}

	before, text, isErr := call("get_catalog_summary", nil)
	if isErr {
		t.Fatalf("get_catalog_summary: %s", text)
	}
	for _, key := range []string{"last_job_at", "jobs_last_24h", "jobs_last_7d", "open_jobs", "open_matches"} {
		if _, ok := before[key]; !ok {
			t.Fatalf("catalog summary missing %s: %s", key, text)
		}
	}
	found, text, isErr := call("find_jobs_for_profile", nil)
	if isErr {
		t.Fatalf("find_jobs_for_profile: %s", text)
	}
	if _, ok := found["scored"].(float64); !ok {
		t.Fatalf("missing scored count: %s", text)
	}
	if summary, ok := found["summary"].(map[string]any); !ok || summary["open_jobs"] != before["open_jobs"] {
		t.Fatalf("find jobs freshness: %s", text)
	}

	imported, text, isErr := call("import_job", map[string]any{
		"title": "Senior Backend Engineer", "company": "MCP Blacklist Fixture Ltd", "location": "Romania", "remote_type": "remote",
		"description": "Build backend services with Go and PostgreSQL.", "salary_min": 95000, "salary_max": 110000, "currency": "EUR",
		"employment_type": "full-time", "industry": "Software", "posted_at": time.Now().UTC().Format(time.RFC3339),
	})
	if isErr {
		t.Fatalf("blacklist fixture import: %s", text)
	}
	job := imported["job"].(map[string]any)
	jobID := job["id"]
	listed, text, isErr := call("list_jobs", map[string]any{"limit": 100})
	contains := func(out map[string]any) bool {
		items, _ := out["jobs"].([]any)
		for _, item := range items {
			if item.(map[string]any)["job"].(map[string]any)["id"] == jobID {
				return true
			}
		}
		return false
	}
	if isErr || !contains(listed) {
		t.Fatalf("blacklist fixture must start accepted: %s", text)
	}
	entry, text, isErr := call("add_to_blacklist", map[string]any{"company_name": "MCP Blacklist Fixture Ltd", "reason": "E2E exclusion"})
	if isErr || entry["id"] == nil {
		t.Fatalf("add_to_blacklist: %s", text)
	}
	blacklist, text, isErr := call("list_blacklist", nil)
	if isErr || !strings.Contains(text, "MCP Blacklist Fixture Ltd") || len(blacklist["entries"].([]any)) == 0 {
		t.Fatalf("list_blacklist: %s", text)
	}
	listed, text, isErr = call("list_jobs", map[string]any{"limit": 100})
	if isErr || contains(listed) {
		t.Fatalf("blacklisted job must leave accepted list: %s", text)
	}
	detail, text, isErr := call("get_job", map[string]any{"job_id": jobID})
	if isErr || detail["match"].(map[string]any)["rejected"] != true {
		t.Fatalf("blacklisted job must be rejected: %s", text)
	}
}

// TestEndToEndUploadCV sends a generated DOCX through upload_cv to the live
// API's CV route, as its own user so the CV cannot change what the main test
// composes. The fixture is generated here; no real CV is ever used.
func TestEndToEndUploadCV(t *testing.T) {
	api := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(*apiFlag), "/"), "/api")
	if api == "" {
		t.Skip("pass -api <origin> or set JOBPILOT_E2E_API_URL to run against a live API")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r := &rest{t: t, ctx: ctx, http: &http.Client{Timeout: 30 * time.Second}, base: api}
	var registered struct {
		Token string `json:"token"`
	}
	email := fmt.Sprintf("mcp-e2e-cv-%d@example.test", time.Now().UnixNano())
	r.call("POST", "/api/auth/register", map[string]string{"email": email, "password": "mcp-e2e-password"}, &registered)
	r.token = registered.Token
	var agent struct {
		Token string `json:"token"`
	}
	r.call("POST", "/api/tokens", map[string]any{"name": "mcp-e2e-cv", "scopes": []string{"read", "write"}}, &agent)

	dir := t.TempDir()
	var docx bytes.Buffer
	z := zip.NewWriter(&docx)
	w, err := z.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:r><w:t>Test Candidate</w:t></w:r></w:p><w:p><w:r><w:t>Platform Engineer</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>` + email + `</w:t></w:r></w:p><w:p><w:r><w:t>Skills: Go, Kubernetes, PostgreSQL</w:t></w:r></w:p>` +
		`</w:body></w:document>`))
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "generated.docx"), docx.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(t.TempDir(), "jobpilot-mcp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "JOBPILOT_API_URL="+api, "JOBPILOT_TOKEN="+agent.Token, "JOBPILOT_EMAIL=", "JOBPILOT_PASSWORD=", "JOBPILOT_CV_DIR="+dir)
	cmd.Stderr = os.Stderr
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e-cv", Version: "0"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "upload_cv", Arguments: map[string]any{"path": "generated.docx", "label": "Platform"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	if res.IsError {
		raw, _ = json.Marshal(res.Content)
	}
	var uploaded struct {
		ID       string         `json:"id"`
		Label    string         `json:"label"`
		Format   string         `json:"format"`
		Approved bool           `json:"approved"`
		Parsed   map[string]any `json:"parsed"`
	}
	if res.IsError || json.Unmarshal(raw, &uploaded) != nil {
		t.Fatalf("upload_cv: %v %s", res.IsError, raw)
	}
	if uploaded.ID == "" || uploaded.Label != "Platform" || uploaded.Format != "docx" || uploaded.Approved {
		t.Fatalf("the upload should be a new, unapproved DOCX labelled Platform: %s", raw)
	}
	if uploaded.Parsed["email"] != email {
		t.Fatalf("the API should have parsed the generated CV: %s", raw)
	}
	var stored []struct {
		ID       string `json:"id"`
		Approved bool   `json:"approved"`
	}
	r.call("GET", "/api/cv", nil, &stored)
	if len(stored) != 1 || stored[0].ID != uploaded.ID || stored[0].Approved {
		t.Fatalf("the API should hold exactly the uploaded CV, unapproved: %+v", stored)
	}

	// Outside the folder is refused before anything reaches the API.
	outside := filepath.Join(t.TempDir(), "elsewhere.docx")
	if err = os.WriteFile(outside, docx.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "upload_cv", Arguments: map[string]any{"path": outside}}); err != nil || !res.IsError {
		t.Fatalf("a file outside JOBPILOT_CV_DIR must be refused: %v", err)
	}
	r.call("GET", "/api/cv", nil, &stored)
	if len(stored) != 1 {
		t.Fatalf("a refused upload reached the API: %+v", stored)
	}

	// Once approved, the same file again is refused, which keeps the approval
	// the API would otherwise clear.
	if res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "approve_cv", Arguments: map[string]any{"cv_id": uploaded.ID}}); err != nil || res.IsError {
		t.Fatalf("approve_cv: %v %+v", err, res)
	}
	if res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "upload_cv", Arguments: map[string]any{"path": "generated.docx"}}); err != nil || !res.IsError {
		t.Fatalf("uploading the file of an approved CV must be refused: %v", err)
	}
	if raw, _ = json.Marshal(res.Content); !strings.Contains(string(raw), "already stored and approved as CV "+uploaded.ID) {
		t.Fatalf("the refusal must name the approved CV: %s", raw)
	}
	r.call("GET", "/api/cv", nil, &stored)
	if len(stored) != 1 || !stored[0].Approved {
		t.Fatalf("the approved CV should stand, unchanged: %+v", stored)
	}
	profileRepairFromTheAgent(t, ctx, cs, r, agent.Token, uploaded.ID)
}

// profileRepairFromTheAgent proposes a repair of the profile from the uploaded
// CV through the MCP server, checks that proposing changed nothing and that the
// agent's token cannot decide, then applies it as the browser session would.
func profileRepairFromTheAgent(t *testing.T, ctx context.Context, cs *mcp.ClientSession, r *rest, agentToken, cvID string) {
	t.Helper()
	type profile struct {
		Email  string `json:"email"`
		Skills []struct {
			Name string `json:"name"`
		} `json:"skills"`
	}
	var before profile
	r.call("GET", "/api/profile", nil, &before)

	tool := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, _ := json.Marshal(res.StructuredContent)
		if res.IsError {
			raw, _ = json.Marshal(res.Content)
		}
		return string(raw), res.IsError
	}
	text, isErr := tool("propose_profile_repair", map[string]any{"source_cv_id": cvID})
	var proposed struct {
		Proposal struct {
			ID       string `json:"id"`
			Status   string `json:"status"`
			ReviewAt string `json:"review_at"`
			Changes  []struct {
				Field string   `json:"field"`
				Added []string `json:"added"`
			} `json:"changes"`
		} `json:"proposal"`
	}
	if isErr || json.Unmarshal([]byte(text), &proposed) != nil || proposed.Proposal.ID == "" || proposed.Proposal.Status != "pending" || proposed.Proposal.ReviewAt != "/profile/repairs" {
		t.Fatalf("propose_profile_repair: %s", text)
	}
	added := ""
	for _, c := range proposed.Proposal.Changes {
		if c.Field == "skills" {
			added = strings.Join(c.Added, ",")
		}
	}
	for _, skill := range []string{"Go", "Kubernetes", "PostgreSQL"} {
		if !strings.Contains(added, skill) {
			t.Fatalf("the proposal should add the CV's skill %s: %s", skill, text)
		}
	}
	if strings.Contains(text, "extracted_text") || strings.Contains(text, `"before":{"profile"`) {
		t.Fatalf("the tool must return a summary, not the CV text or the snapshots: %s", text)
	}
	var unchanged profile
	r.call("GET", "/api/profile", nil, &unchanged)
	if len(unchanged.Skills) != len(before.Skills) {
		t.Fatalf("proposing must not change the profile: %+v", unchanged)
	}
	if text, isErr = tool("get_profile_repairs", nil); isErr || !strings.Contains(text, proposed.Proposal.ID) || !strings.Contains(text, "pending") {
		t.Fatalf("get_profile_repairs: %s", text)
	}
	if text, isErr = tool("get_profile_repairs", map[string]any{"proposal_id": proposed.Proposal.ID}); isErr || !strings.Contains(text, "Kubernetes") {
		t.Fatalf("get_profile_repairs by id: %s", text)
	}

	// A correction without a CV is a proposal of its own, with only what it names.
	text, isErr = tool("propose_profile_repair", map[string]any{"changes": map[string]any{"notice_period": "An invented notice"}})
	if isErr || !strings.Contains(text, "notice_period") || strings.Contains(text, `"skills"`) || strings.Contains(text, proposed.Proposal.ID) {
		t.Fatalf("propose_profile_repair with changes: %s", text)
	}
	if text, isErr = tool("propose_profile_repair", map[string]any{"changes": map[string]any{"user_id": "x"}}); !isErr {
		t.Fatalf("an unknown profile field was proposed: %s", text)
	}

	// The decision belongs to the browser session: the agent's token is refused.
	var full struct {
		BeforeFingerprint string `json:"before_fingerprint"`
	}
	r.call("GET", "/api/profile/repairs/"+proposed.Proposal.ID, nil, &full)
	decision := map[string]string{"decision": "apply", "expected_fingerprint": full.BeforeFingerprint}
	raw, _ := json.Marshal(decision)
	req, err := http.NewRequestWithContext(ctx, "POST", r.base+"/api/profile/repairs/"+proposed.Proposal.ID+"/decision", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+agentToken)
	resp, err := r.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("an agent token applied a profile repair: %d", resp.StatusCode)
	}
	r.call("GET", "/api/profile", nil, &unchanged)
	if len(unchanged.Skills) != len(before.Skills) {
		t.Fatalf("a refused decision changed the profile: %+v", unchanged)
	}

	r.call("POST", "/api/profile/repairs/"+proposed.Proposal.ID+"/decision", decision, nil)
	var after profile
	r.call("GET", "/api/profile", nil, &after)
	names := ""
	for _, skill := range after.Skills {
		names += skill.Name + ","
	}
	if len(after.Skills) != 3 || !strings.Contains(names, "Kubernetes") {
		t.Fatalf("the applied repair should leave exactly the CV's three skills: %s", names)
	}
	if text, isErr = tool("get_profile_repairs", nil); isErr || !strings.Contains(text, "applied") {
		t.Fatalf("get_profile_repairs after apply: %s", text)
	}
}

// filterPresetsFromTheAgent creates a preset, changes one rule of it, and
// activates it, which re-scores the user's jobs: the job accepted at the
// start mentions PostgreSQL, which the new preset excludes. It runs last, so
// the stricter filter cannot change what the earlier steps see.
func filterPresetsFromTheAgent(t *testing.T, call func(string, map[string]any) (map[string]any, string, bool), acceptedID string) {
	activeName := func() string {
		out, text, isErr := call("get_filters", nil)
		if isErr {
			t.Fatalf("get_filters: %s", text)
		}
		name := ""
		filters, _ := out["filters"].([]any)
		for _, raw := range filters {
			if f, _ := raw.(map[string]any); f["active"] == true {
				if name != "" {
					t.Fatalf("more than one preset is active: %s", text)
				}
				name, _ = f["name"].(string)
			}
		}
		return name
	}
	rejectedFor := func() (bool, string) {
		out, text, isErr := call("get_job", map[string]any{"job_id": acceptedID})
		if isErr {
			t.Fatalf("get_job: %s", text)
		}
		match, _ := out["match"].(map[string]any)
		return match["rejected"] == true, text
	}

	out, text, isErr := call("set_filters", map[string]any{
		"name": "Agent draft", "included_titles": []string{"Backend Engineer"}, "remote_types": []string{"remote"},
		"excluded_technologies": []string{"PHP"},
	})
	if isErr || out["active"] != false {
		t.Fatalf("set_filters should create an inactive preset: %s", text)
	}
	id, _ := out["id"].(string)
	if id == "" || activeName() != "MCP filter" {
		t.Fatalf("creating a preset must not change the active one: %s", text)
	}

	out, text, isErr = call("set_filters", map[string]any{"id": id, "name": "Agent strict", "excluded_technologies": []string{"PostgreSQL"}})
	if isErr || out["name"] != "Agent strict" {
		t.Fatalf("set_filters should update the preset: %s", text)
	}
	if titles, _ := out["included_titles"].([]any); len(titles) != 1 {
		t.Fatalf("an update must keep the rules it does not name: %s", text)
	}
	if rejected, text := rejectedFor(); rejected {
		t.Fatalf("an inactive preset must not reject anything: %s", text)
	}

	out, text, isErr = call("set_filters", map[string]any{"id": id, "active": true})
	if isErr || out["active"] != true || activeName() != "Agent strict" {
		t.Fatalf("set_filters should activate the preset: %s", text)
	}
	rejected, text := rejectedFor()
	if !rejected || !strings.Contains(text, "excluded technology: PostgreSQL") {
		t.Fatalf("activating the preset must re-score the jobs: %s", text)
	}

	for _, bad := range []map[string]any{
		{"id": id, "remote_types": []string{"anywhere"}},
		{"id": "00000000-0000-0000-0000-000000000000", "active": true},
		{"active": true},
	} {
		if _, text, isErr = call("set_filters", bad); !isErr {
			t.Fatalf("set_filters should refuse %v: %s", bad, text)
		}
	}
	if activeName() != "Agent strict" {
		t.Fatal("a refused change must leave the active preset alone")
	}
}

// boardJobs lists this run's discovered jobs. It asks for accepted and rejected
// ones apart: a list stops at 100, and in one list the accepted postings of
// earlier runs would push the rejected ones out.
func boardJobs(t *testing.T, call func(string, map[string]any) (map[string]any, string, bool), prefix string) []map[string]any {
	t.Helper()
	var found []map[string]any
	for _, state := range []string{"accepted", "rejected"} {
		out, text, isErr := call("list_jobs", map[string]any{"state": state, "limit": 100})
		if isErr {
			t.Fatalf("list_jobs: %s", text)
		}
		jobs, _ := out["jobs"].([]any)
		for _, j := range jobs {
			m, _ := j.(map[string]any)
			job, _ := m["job"].(map[string]any)
			if company, _ := job["company"].(string); strings.HasPrefix(company, prefix) {
				found = append(found, job)
			}
		}
	}
	return found
}

// discoveryRecognisesReposts adds board fair-c, which lists one opening twice,
// the second time under a new link. The fingerprint includes the link, so the
// repost used to become a second job. It is one job, carrying the newer link.
// The two boards from the previous step are all known by now, so with a
// budget of ten they fill eight places and fair-c gives both its postings.
func discoveryRecognisesReposts(t *testing.T, r *rest, call func(string, map[string]any) (map[string]any, string, bool), prefix string) {
	t.Helper()
	r.call("PUT", "/api/discovery/settings", map[string]any{"enabled": false, "interval_minutes": 360, "auto_prepare": false, "min_score": 75, "max_jobs_per_run": 10}, nil)
	if _, text, isErr := call("add_discovery_source", map[string]any{"provider": "greenhouse", "name": prefix + "fair-c", "identifier": "fair-c"}); isErr {
		t.Fatalf("add_discovery_source fair-c: %s", text)
	}
	out, text, isErr := call("run_discovery", nil)
	if isErr {
		t.Fatalf("run_discovery: %s", text)
	}
	got := fmt.Sprintf("seen %v, added %v, rejected %v, known %v", out["jobs_seen"], out["jobs_added"], out["jobs_rejected"], out["duplicates_skipped"])
	if want := "seen 10, added 1, rejected 0, known 9"; got != want {
		t.Fatalf("a repost should be known, not added: got %s, want %s: %s", got, want, text)
	}
	var links []string
	for _, job := range boardJobs(t, call, prefix) {
		if job["company"] == prefix+"fair-c" {
			link, _ := job["apply_url"].(string)
			links = append(links, link)
		}
	}
	if len(links) != 1 || !strings.HasSuffix(links[0], "/fair-c/302") {
		t.Fatalf("the reposted opening should be one job with the newer link, got %v", links)
	}
}

// boardTermsChooseTitles validates an employer board with title terms. A
// board lists every open role, so its source's terms choose the titles: none
// of fair-a's titles mention sales, and four of five are backend roles other
// than the excluded fifth. Validation only reads, so nothing is stored.
func boardTermsChooseTitles(t *testing.T, call func(string, map[string]any) (map[string]any, string, bool)) {
	t.Helper()
	for _, c := range []struct {
		terms, excluded string
		want            float64
	}{{"sales", "", 0}, {"backend", "fair-a 5", 4}} {
		out, text, isErr := call("validate_discovery_source", map[string]any{"provider": "greenhouse", "name": "Board fair-a", "identifier": "fair-a", "search_query": c.terms, "excluded_search_query": c.excluded})
		if isErr || out["count"] != c.want {
			t.Fatalf("board fair-a with terms %q, not %q: want %v postings: %s", c.terms, c.excluded, c.want, text)
		}
	}
}

// discoveryShareAndCounters runs discovery over two fake boards of five
// postings with a budget of four. The budget used to be spent source by
// source, so the first board took all four and the second was never read.
// Shared, each board gives two per run, new postings before known ones, and a
// known posting is re-scored without counting as a new rejection. Board fair-b
// is rejected by the filter, so every one of its new jobs is a rejection.
func discoveryShareAndCounters(t *testing.T, r *rest, call func(string, map[string]any) (map[string]any, string, bool), prefix string) {
	t.Helper()
	r.call("PUT", "/api/discovery/settings", map[string]any{"enabled": false, "interval_minutes": 360, "auto_prepare": false, "min_score": 75, "max_jobs_per_run": 4}, nil)
	for _, board := range []string{"fair-a", "fair-b"} {
		if _, text, isErr := call("add_discovery_source", map[string]any{"provider": "greenhouse", "name": prefix + board, "identifier": board}); isErr {
			t.Fatalf("add_discovery_source %s: %s", board, text)
		}
	}
	perBoard := func() map[string]int {
		counts := map[string]int{}
		for _, job := range boardJobs(t, call, prefix) {
			counts[strings.TrimPrefix(job["company"].(string), prefix)]++
		}
		return counts
	}

	for i, want := range []struct{ counts, why string }{
		{"seen 4, added 4, rejected 2, known 0", "both boards share the budget"},
		{"seen 4, added 4, rejected 2, known 0", "new postings come before the two known ones on each board"},
		{"seen 4, added 2, rejected 1, known 2", "one new posting left per board; the known ones are re-scored, not new rejections"},
	} {
		out, text, isErr := call("run_discovery", nil)
		if isErr {
			t.Fatalf("run %d: %s", i+1, text)
		}
		got := fmt.Sprintf("seen %v, added %v, rejected %v, known %v", out["jobs_seen"], out["jobs_added"], out["jobs_rejected"], out["duplicates_skipped"])
		if got != want.counts {
			t.Fatalf("run %d (%s): got %s, want %s", i+1, want.why, got, want.counts)
		}
		if boards := perBoard(); boards["fair-a"] != boards["fair-b"] {
			t.Fatalf("run %d: the boards should have contributed equally, got %v", i+1, boards)
		}
	}
	if boards := perBoard(); boards["fair-a"] != 5 || boards["fair-b"] != 5 {
		t.Fatalf("three runs should have reached every posting on both boards, got %v", boards)
	}
}

// composeOtherBoards composes against the fake Ashby and Recruitee boards. On
// each, the form is read from the fake and answered from the profile, a
// required question nothing stored answers is reported as a blocker in the
// API's words, and a posting the board reports gone is refused as closed.
// Every posting's path carries a per-run token: the job fingerprint ignores
// the query string, so a fixed path would reuse an earlier run's job, already
// closed, against the same database without the fake ever being asked.
func composeOtherBoards(t *testing.T, call func(string, map[string]any) (map[string]any, string, bool), fake *fakeATS, atsPort, email string) {
	t.Helper()
	run := fmt.Sprint(time.Now().UnixNano())
	boards := []struct {
		provider, setting, open, gone, openRequest, goneRequest string
		// profile maps each field the profile answers to the value the test
		// seeded; unanswered names the question nothing stored answers.
		profile    map[string]string
		unanswered string
	}{
		{
			"ashby", "ATS_ASHBY_URL",
			"https://jobs.ashbyhq.com/fakeco/ashby-open-" + run, "https://jobs.ashbyhq.com/fakeco/ashby-gone-" + run,
			"ashby fakeco/ashby-open-" + run, "ashby fakeco/ashby-gone-" + run,
			map[string]string{"_systemfield_name": "MCP Candidate", "_systemfield_email": email, "phone-1": "+400000000"}, "talk-1",
		},
		{
			"recruitee", "ATS_RECRUITEE_URL",
			"https://fakeco.recruitee.com/o/backend-engineer-" + run, "https://fakeco.recruitee.com/o/closed-role-" + run,
			"/api/offers/backend-engineer-" + run, "/api/offers/closed-role-" + run,
			map[string]string{"name": "MCP Candidate", "email": email, "phone": "+400000000"}, "question_1",
		},
	}
	importJob := func(provider, applyURL string) string {
		out, text, isErr := call("import_job", map[string]any{
			"title": "Senior Backend Engineer", "company": "Fake " + provider + " Co",
			"description": "Build reliable backend services with Go and PostgreSQL.",
			"apply_url":   applyURL, "remote_type": "remote",
			"location": "Bucharest, Romania", "employment_type": "full-time",
			"salary_min": 95000, "salary_max": 120000, "currency": "EUR",
			"posted_at": time.Now().UTC().Format(time.RFC3339),
		})
		if isErr {
			t.Fatalf("import_job (%s): %s", provider, text)
		}
		if match, _ := out["match"].(map[string]any); match["rejected"] != false {
			t.Fatalf("the %s job should be accepted: %s", provider, text)
		}
		job, _ := out["job"].(map[string]any)
		id, _ := job["id"].(string)
		return id
	}
	unanswered := fmt.Sprintf("A required question has no answer yet: %q", fakeUnansweredQuestion)
	for _, board := range boards {
		out, text, isErr := call("compose_application", map[string]any{"job_id": importJob(board.provider, board.open)})
		if isErr {
			t.Fatalf("compose_application (%s): %s", board.provider, text)
		}
		if out["ats_provider"] != board.provider || out["channel"] != "ats_form" {
			t.Fatalf("the %s form was not read from the fake; is the API's %s pointing at port %s? %s", board.provider, board.setting, atsPort, text)
		}
		if !slices.Contains(fake.paths(), board.openRequest) {
			t.Fatalf("the %s apply URL should route to %q on the fake, got %v", board.provider, board.openRequest, fake.paths())
		}
		// Name, email and phone come from the profile as the test seeded
		// them, the CV upload takes the composed CV, and the last question
		// is left for the user with no answer.
		sources, seen := map[string]int{}, map[string]int{}
		formAnswers, _ := out["answers"].([]any)
		for _, a := range formAnswers {
			m, _ := a.(map[string]any)
			field := fmt.Sprint(m["field"])
			sources[fmt.Sprint(m["source"])]++
			seen[field]++
			if want, ok := board.profile[field]; ok && (m["source"] != "profile" || m["answer"] != want) {
				t.Fatalf("%s field %s should be answered from the profile with %q, got %v", board.provider, field, want, m)
			}
			if field == board.unanswered && (m["source"] != "unanswered" || m["answer"] != "") {
				t.Fatalf("%s field %s should be left unanswered and empty, got %v", board.provider, field, m)
			}
		}
		if len(formAnswers) != 5 || sources["profile"] != 3 || sources["cv"] != 1 || sources["unanswered"] != 1 {
			t.Fatalf("expected three profile answers, the CV and one unanswered question on %s, got %v: %s", board.provider, sources, text)
		}
		// Each expected field exactly once, so a renamed or repeated field
		// cannot keep the counts above while skipping the checks in the loop.
		for field := range board.profile {
			if seen[field] != 1 {
				t.Fatalf("%s field %s should be answered exactly once, got %d: %s", board.provider, field, seen[field], text)
			}
		}
		if seen[board.unanswered] != 1 {
			t.Fatalf("%s field %s should appear exactly once, got %d: %s", board.provider, board.unanswered, seen[board.unanswered], text)
		}
		blockers, _ := out["blockers"].([]any)
		if out["status"] != "needs_review" || !slices.Contains(blockers, any(unanswered)) {
			t.Fatalf("the unanswered required question should block the %s entry, got status %v with blockers %v", board.provider, out["status"], blockers)
		}

		_, text, isErr = call("compose_application", map[string]any{"job_id": importJob(board.provider, board.gone)})
		if !isErr || !strings.Contains(text, "This posting has closed: the employer's board no longer shows it.") {
			t.Fatalf("a posting %s reports gone must be refused as closed: %s", board.provider, text)
		}
		if !slices.Contains(fake.paths(), board.goneRequest) {
			t.Fatalf("the gone %s posting should be refused because the fake was asked for %q, got %v", board.provider, board.goneRequest, fake.paths())
		}
	}
}

// uploadCV stores a CV as the web app does and returns its id.
func (r *rest) uploadCV(filename, text string) string {
	r.t.Helper()
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	part, err := writer.CreateFormFile("file", filename)
	if err == nil {
		_, err = part.Write([]byte(text))
	}
	if err == nil {
		err = writer.Close()
	}
	if err != nil {
		r.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(r.ctx, "POST", r.base+"/api/cv", &form)
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+r.token)
	res, err := r.http.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer res.Body.Close()
	var stored struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&stored); err != nil || stored.ID == "" {
		r.t.Fatalf("the upload should store a CV: %d %v", res.StatusCode, err)
	}
	return stored.ID
}

// sameOutboxCV checks that MCP names the CV of an entry exactly as the API
// does for the web app, with these fields filled.
func sameOutboxCV(t *testing.T, r *rest, call func(string, map[string]any) (map[string]any, string, bool), id, field string, filled ...string) {
	t.Helper()
	var web map[string]any
	r.call("GET", "/api/outbox/"+id, nil, &web)
	agent, text, isErr := call("get_outbox_entry", map[string]any{"outbox_id": id})
	if isErr {
		t.Fatalf("get_outbox_entry: %s", text)
	}
	cv, _ := web[field].(map[string]any)
	for _, key := range filled {
		if cv[key] == nil || cv[key] == "" {
			t.Fatalf("the API's %s should carry %s: %v", field, key, cv)
		}
	}
	if !reflect.DeepEqual(web[field], agent[field]) || web["cv_decision"] != agent["cv_decision"] || web["cv_document_id"] != agent["cv_document_id"] {
		t.Fatalf("the web app and MCP must name the same CV: %v and %v", web[field], agent[field])
	}
}

// sendThroughForms follows the approved Greenhouse entry to the employer's
// form, where the API sends it when sending is on (CI turns it on with a
// short delay): it arrives once, with the profile's answers and the CV. A
// second job, whose form page loads a CAPTCHA, is approved and comes back
// unsent. It reports whether sending ran.
func sendThroughForms(t *testing.T, r *rest, call func(string, map[string]any) (map[string]any, string, bool), fake *fakeATS, ghOutbox, chosenCV, chosenFile string) bool {
	t.Helper()
	var health struct {
		Sending bool `json:"sending"`
	}
	r.call("GET", "/api/health", nil, &health)
	if !health.Sending {
		t.Log("the API does not send approved applications (OUTBOX_SENDER_ENABLED); skipping the sending section, which CI runs")
		return false
	}
	type entry struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		SentAt string `json:"sent_at"`
	}
	settled := func(id string) entry {
		t.Helper()
		deadline := time.Now().Add(90 * time.Second)
		for {
			var e entry
			r.call("GET", "/api/outbox/"+id, nil, &e)
			if e.Status != "approved" && e.Status != "sending" {
				return e
			}
			if time.Now().After(deadline) {
				t.Fatalf("the approved entry was not sent within 90 seconds; is OUTBOX_SEND_DELAY_SECONDS short? status %s", e.Status)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}

	if e := settled(ghOutbox); e.Status != "sent" || e.SentAt == "" {
		t.Fatalf("the approved entry should have been sent, got %+v", e)
	}
	sameOutboxCV(t, r, call, ghOutbox, "sent_cv", "document_id", "filename", "fingerprint")
	var went struct {
		CVDocumentID string `json:"cv_document_id"`
		CVDecision   string `json:"cv_decision"`
		SentCV       struct {
			DocumentID  string `json:"document_id"`
			Fingerprint string `json:"fingerprint"`
		} `json:"sent_cv"`
	}
	if r.call("GET", "/api/outbox/"+ghOutbox, nil, &went); went.CVDecision != "chosen" || went.CVDocumentID != chosenCV || went.SentCV.DocumentID != chosenCV || went.SentCV.Fingerprint != chosenFile {
		t.Fatalf("the chosen CV should be the one on record, got %+v", went)
	}
	posts := fake.submissions("/fakeco/jobs/12345/applications")
	if len(posts) != 1 {
		t.Fatalf("the application should reach the employer's form exactly once, got %d", len(posts))
	}
	post := posts[0]
	if post["first_name"] == "" || post["email"] == "" || post["phone"] == "" || post["source"] != "board" || !strings.HasPrefix(post["resume"], "file ") {
		t.Fatalf("the post should carry the answers, the page's hidden value and the CV, got %v", post)
	}
	if post["resume sha256"] != chosenFile {
		t.Fatalf("the employer should get the very file the user chose, %s, got %s", chosenFile, post["resume sha256"])
	}

	out, text, isErr := call("import_job", map[string]any{
		"title": "Senior Backend Engineer", "company": "Fake Guarded Co",
		"description": "Build reliable backend services with Go and PostgreSQL.",
		"apply_url":   "https://boards.greenhouse.io/fakeco/jobs/" + fakeCaptchaJob, "remote_type": "remote",
		"location": "Bucharest, Romania", "employment_type": "full-time",
		"salary_min": 95000, "salary_max": 120000, "currency": "EUR",
		"posted_at": time.Now().UTC().Format(time.RFC3339),
	})
	if isErr {
		t.Fatalf("import_job (captcha): %s", text)
	}
	job, _ := out["job"].(map[string]any)
	jobID, _ := job["id"].(string)
	out, text, isErr = call("compose_application", map[string]any{"job_id": jobID})
	if isErr {
		t.Fatalf("compose_application (captcha): %s", text)
	}
	if out["status"] != "ready" {
		// A CV tailored for this role waits for approval first.
		cvID, _ := out["cv_document_id"].(string)
		if _, text, isErr = call("approve_cv", map[string]any{"cv_id": cvID}); isErr {
			t.Fatalf("approve_cv (captcha): %s", text)
		}
		if out, text, isErr = call("compose_application", map[string]any{"job_id": jobID}); isErr || out["status"] != "ready" {
			t.Fatalf("the guarded job's entry should be ready to approve: %s", text)
		}
	}
	guarded, _ := out["id"].(string)
	r.approve(guarded, nil)
	if e := settled(guarded); e.Status != "failed" || !strings.Contains(e.Error, "CAPTCHA") {
		t.Fatalf("a form behind a CAPTCHA must come back to the user unsent, got %+v", e)
	}
	if posts := fake.submissions("/fakeco/jobs/" + fakeCaptchaJob + "/applications"); len(posts) != 0 {
		t.Fatalf("nothing may be posted to a form behind a CAPTCHA, got %v", posts)
	}
	if _, text, isErr = call("get_outbox_entry", map[string]any{"outbox_id": guarded}); isErr || !strings.Contains(text, "CAPTCHA") {
		t.Fatalf("the agent must see why the entry came back: %s", text)
	}
	var items []any
	for after := ""; ; {
		out, text, isErr = call("list_pending_decisions", map[string]any{"after": after})
		if isErr {
			t.Fatalf("list_pending_decisions: %s", text)
		}
		page, _ := out["items"].([]any)
		items = append(items, page...)
		if after, _ = out["next"].(string); after == "" {
			break
		}
	}
	backWithYou := 0
	for _, item := range items {
		m, _ := item.(map[string]any)
		detail, _ := m["detail"].(map[string]any)
		if m["kind"] != "handed_back" || m["subject_id"] != guarded {
			continue
		}
		backWithYou++
		if !strings.Contains(fmt.Sprint(m["title"]), "Finish the application to Senior Backend Engineer at Fake Guarded Co") ||
			!strings.Contains(fmt.Sprint(detail["reason"]), "CAPTCHA") || detail["employer_url"] != "https://boards.greenhouse.io/fakeco/jobs/"+fakeCaptchaJob ||
			!strings.Contains(fmt.Sprint(m["how_to_resolve"]), "update_application_status") {
			t.Fatalf("the feed should say what to finish, why and where: %v", m)
		}
	}
	if backWithYou != 1 {
		t.Fatalf("an application that came back should wait in the feed once, got %d in %v", backWithYou, items)
	}
	return true
}

// fakeUnansweredQuestion is a required question on the fake Ashby and
// Recruitee forms that nothing in the profile answers.
const fakeUnansweredQuestion = "Which conference talk did you enjoy most this year?"

// serveFakeATS answers the Greenhouse board API: a listing of five postings
// for any board, and for any job one form of four required text fields the
// profile can answer and the CV upload, so the composed entry carries no
// blockers, and the hosted page of that form, where the sender posts it (job
// fakeCaptchaJob's page loads a CAPTCHA). On the same
// port, told apart by path, it answers Ashby's posting query and Recruitee's
// offer API: on board fakeco every posting whose id starts ashby-open- or
// whose slug starts backend-engineer- is open, with a form holding one
// required question the profile cannot answer, and every other posting is
// gone. It listens on every interface, because an API running in a container
// reaches it through host.docker.internal.
func serveFakeATS(t *testing.T, port string) *fakeATS {
	t.Helper()
	ln, err := net.Listen("tcp", ":"+port)
	if err != nil {
		t.Fatalf("cannot listen on port %s for the fake ATS; set JOBPILOT_E2E_ATS_PORT to a free port and the API's ATS_GREENHOUSE_URL, ATS_ASHBY_URL and ATS_RECRUITEE_URL to match: %v", port, err)
	}
	fake := &fakeATS{}
	mux := http.NewServeMux()
	// Board listings for the discovery steps, in the shape of Greenhouse's
	// jobs?content=true: five postings per board, except fair-c's repost.
	// Board fair-b's titles say "Unpaid", which the seeded filter excludes, so
	// its jobs are rejected. They score like fair-a's: fresh ones stay ahead of
	// an earlier run's, rejected once they are over 30 days old.
	mux.HandleFunc("GET /v1/boards/{board}/jobs", func(w http.ResponseWriter, r *http.Request) {
		board := r.PathValue("board")
		w.Header().Set("Content-Type", "application/json")
		if board == "fair-c" {
			// One opening listed twice: the second is a repost under a new
			// link two days later, as Arbeitnow reposts.
			posting := `{"id":%d,"title":"Backend Engineer fair-c","first_published":%q,"absolute_url":"https://example.test/fair-c/%d","content":"Build services with Go and PostgreSQL.","location":{"name":"Remote, Romania"}}`
			older, newer := time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339)
			_, _ = w.Write([]byte(`{"jobs":[` + fmt.Sprintf(posting, 301, older, 301) + "," + fmt.Sprintf(posting, 302, newer, 302) + `]}`))
			return
		}
		title, first := "Backend Engineer", 100
		if board == "fair-b" {
			title, first = "Unpaid Backend Engineer", 200
		}
		var jobs []string
		for i := 1; i <= 5; i++ {
			jobs = append(jobs, fmt.Sprintf(`{"id":%d,"title":"%s %s %d","first_published":%q,"absolute_url":"https://example.test/%s/%d","content":"Build services with Go and PostgreSQL.","location":{"name":"Remote, Romania"}}`,
				first+i, title, board, i, time.Now().UTC().Format(time.RFC3339), board, i))
		}
		_, _ = w.Write([]byte(`{"jobs":[` + strings.Join(jobs, ",") + `]}`))
	})
	mux.HandleFunc("GET /v1/boards/{board}/jobs/{job}", func(w http.ResponseWriter, r *http.Request) {
		fake.record(r.URL.Path)
		if r.URL.Query().Get("questions") != "true" {
			http.Error(w, "questions=true is required", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"title":"Senior Backend Engineer","company_name":"Fake Greenhouse Co","questions":[` +
			`{"label":"First Name","required":true,"fields":[{"name":"first_name","type":"input_text","values":[]}]},` +
			`{"label":"Last Name","required":true,"fields":[{"name":"last_name","type":"input_text","values":[]}]},` +
			`{"label":"Email","required":true,"fields":[{"name":"email","type":"input_text","values":[]}]},` +
			`{"label":"Phone","required":true,"fields":[{"name":"phone","type":"input_text","values":[]}]},` +
			`{"label":"Resume/CV","required":true,"fields":[{"name":"resume","type":"input_file","values":[]},{"name":"resume_text","type":"textarea","values":[]}]}]}`))
	})
	// The hosted form page the sender fills, beside the board API as
	// ATS_GREENHOUSE_URL makes it. Job fakeCaptchaJob's page loads a CAPTCHA.
	mux.HandleFunc("GET /{board}/jobs/{job}", func(w http.ResponseWriter, r *http.Request) {
		fake.record("page " + r.URL.Path)
		guard := ""
		if r.PathValue("job") == fakeCaptchaJob {
			guard = `<script src="https://www.recaptcha.net/recaptcha/enterprise.js"></script>`
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><html><body><form method="post" action="` + r.URL.Path + `/applications" enctype="multipart/form-data">` +
			`<input type="hidden" name="source" value="board">` +
			`<input name="first_name" required><input name="last_name" required><input name="email" type="email" required><input name="phone" required>` +
			`<input type="file" name="resume" required><textarea name="resume_text"></textarea>` + guard +
			`<button type="submit">Submit application</button></form></body></html>`))
	})
	mux.HandleFunc("POST /{board}/jobs/{job}/applications", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		submission := map[string]string{}
		for name, values := range r.MultipartForm.Value {
			submission[name] = values[0]
		}
		for name, files := range r.MultipartForm.File {
			submission[name] = "file " + files[0].Filename
			if file, err := files[0].Open(); err == nil {
				sum := sha256.New()
				_, _ = io.Copy(sum, file)
				_ = file.Close()
				submission[name+" sha256"] = hex.EncodeToString(sum.Sum(nil))
			}
		}
		fake.submit(r.URL.Path, submission)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<p>Thank you for applying.</p>`))
	})
	// Ashby's public job page reads a posting through one GraphQL query, and
	// answers a posting it no longer has with null.
	mux.HandleFunc("POST /api/non-user-graphql", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Variables struct {
				Board string `json:"organizationHostedJobsPageName"`
				Job   string `json:"jobPostingId"`
			} `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "unreadable query", http.StatusBadRequest)
			return
		}
		fake.record("ashby " + request.Variables.Board + "/" + request.Variables.Job)
		w.Header().Set("Content-Type", "application/json")
		if request.Variables.Board != "fakeco" || !strings.HasPrefix(request.Variables.Job, "ashby-open-") {
			_, _ = w.Write([]byte(`{"data":{"jobPosting":null}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"jobPosting":{"title":"Senior Backend Engineer","applicationForm":{"sections":[{"fieldEntries":[` +
			`{"isRequired":true,"field":{"path":"_systemfield_name","title":"Name","type":"String"}},` +
			`{"isRequired":true,"field":{"path":"_systemfield_email","title":"Email","type":"Email"}},` +
			`{"isRequired":true,"field":{"path":"phone-1","title":"Phone number","type":"Phone"}},` +
			`{"isRequired":true,"field":{"path":"_systemfield_resume","title":"Resume","type":"File"}},` +
			`{"isRequired":true,"field":{"path":"talk-1","title":` + fmt.Sprintf("%q", fakeUnansweredQuestion) + `,"type":"LongText"}}` +
			`]}]},"surveyForms":[]}}}`))
	})
	// Recruitee serves each careers site's offers beside its pages, and
	// answers an offer it no longer has with 404.
	mux.HandleFunc("GET /api/offers/{slug}", func(w http.ResponseWriter, r *http.Request) {
		fake.record(r.URL.Path)
		slug := r.PathValue("slug")
		if !strings.HasPrefix(slug, "backend-engineer-") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"offer":{"id":101,"slug":` + fmt.Sprintf("%q", slug) + `,"title":"Senior Backend Engineer","company_name":"Fake recruitee Co",` +
			`"options_cv":"required","options_cover_letter":"off","options_phone":"required","options_photo":"off","options_salutation":"off","options_title":"off",` +
			`"open_questions":[{"id":1,"kind":"text","required":true,"body":` + fmt.Sprintf("%q", fakeUnansweredQuestion) + `,"position":1,"open_question_options":[]}]}}`))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return fake
}

// fakeCaptchaJob is the Greenhouse job whose form page loads a CAPTCHA.
const fakeCaptchaJob = "12346"

// fakeATS remembers which forms were requested, so the flow can prove the
// apply URL was routed to the right board and job, not merely to a form, and
// what was posted to each form.
type fakeATS struct {
	mu        sync.Mutex
	requested []string
	submitted map[string][]map[string]string
}

func (f *fakeATS) submit(path string, fields map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.submitted == nil {
		f.submitted = map[string][]map[string]string{}
	}
	f.submitted[path] = append(f.submitted[path], fields)
}

func (f *fakeATS) submissions(path string) []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]string(nil), f.submitted[path]...)
}

func (f *fakeATS) record(path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requested = append(f.requested, path)
}

func (f *fakeATS) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requested...)
}
