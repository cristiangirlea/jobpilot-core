package httpapi

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/discovery"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/ratelimit"
)

// Find jobs for my profile runs once per account in its window: a second
// call, from a session or an agent token of the same account, gets 429 with
// Retry-After and scores nothing, while another account is not held up.
func TestFindJobsIsLimitedPerAccountAgainstPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	run := time.Now().Format("20060102150405.000000")
	first, err := st.CreateUser(ctx, "find-first-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.CreateUser(ctx, "find-second-"+run+"@example.test", "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	const secret = "find-test-secret"
	s := &Server{Store: st, Discovery: discovery.NewService(st), Secret: secret, TokenTTL: time.Hour, limits: newAuthLimits()}
	h := s.Handler()
	session := func(id, email string) string {
		t.Helper()
		tok, err := auth.Token(id, email, secret, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	firstSession := session(first.ID, first.Email)
	agent, _, err := st.CreateAgentToken(ctx, first.ID, "find-"+run, []string{auth.ScopeRead, auth.ScopeWrite}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if w := call(t, h, "POST", "/api/jobs/find", firstSession, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"scored"`) {
		t.Fatalf("first call = %d %s", w.Code, w.Body)
	}
	// A job discovered after the first call; the refused calls must leave it.
	job, err := st.CreateDiscoveredJob(ctx, second.ID, "", "", "", "", "find-"+run, models.JobInput{
		Title: "Backend Engineer", Company: "Find Limit Co", Location: "Remote",
		Description: "Build backend services in Go.", ApplyURL: "https://example.test/find/" + run,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(ctx, `UPDATE jobs SET discovered_at=now() WHERE id=$1`, job.ID); err != nil {
		t.Fatal(err)
	}
	matched := func() bool {
		t.Helper()
		var ok bool
		if err := st.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM job_matches WHERE job_id=$1 AND user_id=$2)`, job.ID, first.ID).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for name, tok := range map[string]string{"the same session": firstSession, "an agent token": agent} {
		w := call(t, h, "POST", "/api/jobs/find", tok, "")
		if w.Code != 429 {
			t.Fatalf("a second call from %s of the same account = %d %s", name, w.Code, w.Body)
		}
		wait, err := strconv.Atoi(w.Header().Get("Retry-After"))
		if err != nil || wait < 1 || wait > 30 {
			t.Fatalf("Retry-After = %q, want 1 to 30 seconds", w.Header().Get("Retry-After"))
		}
		if got := errorText(t, w); !strings.Contains(got, "Try again in") {
			t.Fatalf("429 message = %q", got)
		}
	}
	if matched() {
		t.Fatal("a refused call scored the new job")
	}
	if w := call(t, h, "POST", "/api/jobs/find", session(second.ID, second.Email), ""); w.Code != 200 {
		t.Fatalf("another account was held up: %d %s", w.Code, w.Body)
	}

	// Once the window is over, the next call scores what came in meanwhile.
	s.limits.findUser = ratelimit.New(1, time.Hour)
	if w := call(t, h, "POST", "/api/jobs/find", agent, ""); w.Code != 200 || strings.Contains(w.Body.String(), `"scored":0`) {
		t.Fatalf("the call after the window = %d %s", w.Code, w.Body)
	}
	if !matched() {
		t.Fatal("the call after the window did not score the new job")
	}
}
