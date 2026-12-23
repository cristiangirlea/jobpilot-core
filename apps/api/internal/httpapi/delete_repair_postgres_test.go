package httpapi

import (
	"context"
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

// A finished repair record can be deleted by its user in the web app, and by
// nobody else; one with a decision or a restore left cannot.
func TestDeleteProfileRepairPostgres(t *testing.T) {
	dsn := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated throwaway database")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const secret = "delete-repair-test-only"
	user := func(name string) (models.User, string) {
		u, err := st.CreateUser(ctx, fmt.Sprintf("delete-repair-%s-%d@example.test", name, time.Now().UnixNano()), "fake")
		must(err)
		token, err := auth.Token(u.ID, u.Email, secret, time.Hour)
		must(err)
		return u, token
	}
	ana, browser := user("ana")
	_, bob := user("bob")
	read, _, err := st.CreateAgentToken(ctx, ana.ID, "read", []string{auth.ScopeRead}, nil)
	must(err)
	agent, _, err := st.CreateAgentToken(ctx, ana.ID, "write", []string{auth.ScopeRead, auth.ScopeWrite}, nil)
	must(err)
	doc, err := st.SaveCV(ctx, ana.ID, models.CVDocument{Kind: "base", Filename: "synthetic.txt", Format: "text", Parsed: map[string]any{"summary": "Synthetic summary", "skills": []models.Skill{{Name: "Go"}}}}, []byte("Synthetic bytes"))
	must(err)

	// One repair of each status, by the real decisions.
	repair := func(decisions ...string) string {
		t.Helper()
		r, err := st.ProposeProfileRepair(ctx, ana.ID, doc.ID, store.RepairByBrowser)
		must(err)
		for _, decision := range decisions {
			expected := r.BeforeFingerprint
			if decision == "restore" {
				expected = r.AppliedFingerprint
			}
			r, err = st.DecideProfileRepair(ctx, ana.ID, r.ID, decision, expected)
			must(err)
		}
		return r.ID
	}
	rejected, restored := repair("reject"), repair("apply", "restore")
	applied, pending := repair("apply"), repair()
	before, err := st.Profile(ctx, ana.ID)
	must(err)

	h := (&Server{Store: st, Secret: secret}).Handler()
	remove := func(token, id string) (int, string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("DELETE", "/api/profile/repairs/"+id, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	left := func() string {
		t.Helper()
		all, err := st.ProfileRepairs(ctx, ana.ID)
		must(err)
		out := []string{}
		for _, r := range all {
			out = append(out, r.Status)
		}
		return strings.Join(out, " ")
	}

	for _, id := range []string{rejected, restored, applied, pending} {
		for _, c := range []struct {
			who, token string
			want       int
		}{{"nobody", "", 401}, {"a read token", read, 403}, {"a write token", agent, 403}, {"another user", bob, 404}} {
			if code, body := remove(c.token, id); code != c.want {
				t.Errorf("%s deleting: want %d, got %d %s", c.who, c.want, code, body)
			}
		}
	}
	if _, body := remove(agent, rejected); !strings.Contains(body, "deleting one is your decision") {
		t.Errorf("the refusal should say whose decision it is, got %s", body)
	}
	for _, id := range []string{applied, pending} {
		if code, body := remove(browser, id); code != 409 || !strings.Contains(body, "Only a rejected or restored repair can be deleted") {
			t.Errorf("one still needed: want 409 with the reason, got %d %s", code, body)
		}
	}
	for _, id := range []string{"not-a-uuid", "00000000-0000-0000-0000-000000000000", strings.ReplaceAll(rejected, "-", "x"), rejected + "'"} {
		if code, body := remove(browser, id); code != 404 {
			t.Errorf("%s: want 404, got %d %s", id, code, body)
		}
	}
	if got := left(); got != "pending applied restored rejected" {
		t.Fatalf("nothing may be gone yet, got %q", got)
	}

	// While something else holds the record, the wait is bounded and nobody else waits.
	tx, err := pool.Begin(ctx)
	must(err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `SELECT 1 FROM profile_repairs WHERE id=$1 FOR UPDATE`, rejected)
	must(err)
	held := make(chan string, 1)
	go func() {
		code, body := remove(browser, rejected)
		held <- fmt.Sprint(code, " ", body)
	}()
	waiting := false
	for deadline := time.Now().Add(3 * time.Second); !waiting && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		must(pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1::int=ANY(pg_blocking_pids(pid)))`, tx.Conn().PgConn().PID()).Scan(&waiting))
	}
	if !waiting {
		t.Fatal("the deletion did not wait for the held record")
	}
	started := time.Now()
	if code, body := remove(bob, rejected); code != 404 || time.Since(started) > time.Second {
		t.Errorf("another user meanwhile: want 404 at once, got %d %s after %v", code, body, time.Since(started))
	}
	select {
	case got := <-held:
		t.Fatalf("the deletion had ended before the other user was answered: %s", got)
	default:
	}
	select {
	case got := <-held:
		if !strings.HasPrefix(got, "503 ") || !strings.Contains(got, ProfileBusy) {
			t.Errorf("a held record: want 503 and a word to try again, got %s", got)
		}
	case <-time.After(20 * time.Second):
		t.Error("the deletion still waits after 20 seconds")
	}
	must(tx.Rollback(ctx))
	if got := left(); got != "pending applied restored rejected" {
		t.Fatalf("the held one must stay, got %q", got)
	}

	// The CV a record was made from may be gone; the record can still go.
	must(st.DeleteCV(ctx, ana.ID, doc.ID))
	if code, body := remove(browser, rejected); code != 204 || body != "" {
		t.Fatalf("the rejected one: want 204, got %d %s", code, body)
	}
	if got := left(); got != "pending applied restored" {
		t.Fatalf("only the rejected one should be gone, got %q", got)
	}
	if code, _ := remove(browser, rejected); code != 404 {
		t.Errorf("deleting it again: want 404, got %d", code)
	}
	// The same id in capitals names the same record.
	if code, body := remove(browser, strings.ToUpper(restored)); code != 204 {
		t.Fatalf("the restored one: want 204, got %d %s", code, body)
	}
	if got := left(); got != "pending applied" {
		t.Fatalf("the ones still needed stay, got %q", got)
	}
	after, err := st.Profile(ctx, ana.ID)
	must(err)
	if fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("deleting a record must not change the profile: %+v, was %+v", after, before)
	}
	// The applied one can still be restored.
	r, err := st.ProfileRepair(ctx, ana.ID, applied)
	must(err)
	if _, err = st.DecideProfileRepair(ctx, ana.ID, applied, "restore", r.AppliedFingerprint); err != nil {
		t.Errorf("the applied one should still restore: %v", err)
	}
}
