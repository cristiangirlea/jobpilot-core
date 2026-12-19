package jobpilot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestClientReadsTheContractFromHealth(t *testing.T) {
	for _, c := range []struct {
		body     string
		contract int
		predates bool
	}{
		{`{"status":"ok","contract":1}`, 1, false},
		{`{"status":"ok","contract":7}`, 7, false},
		{`{"status":"ok"}`, 0, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				t.Errorf("health must be called without a token, got %q", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(c.body))
		}))
		client, err := NewClient(Options{BaseURL: srv.URL, Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		if client.PredatesContract() {
			t.Error("before any check the API must count as compatible")
		}
		h, err := client.CheckContract(context.Background())
		if err != nil || h.Contract != c.contract || client.PredatesContract() != c.predates {
			t.Errorf("%s: got contract %d predates=%v err=%v", c.body, h.Contract, client.PredatesContract(), err)
		}
		srv.Close()
	}
}

// An API whose version cannot be read does not support a contract, and the
// next call asks again, so an API that recovers is recognised.
func TestSupportsChecksUntilTheAPIAnswers(t *testing.T) {
	var up atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","contract":6}`))
	}))
	defer srv.Close()
	client, err := NewClient(Options{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if client.supports(context.Background(), scopesContract) {
		t.Fatal("an API that cannot be checked must not count as supporting a contract")
	}
	up.Store(true)
	if !client.supports(context.Background(), scopesContract) {
		t.Fatal("once the API answers, a current one supports the contract")
	}
}

// One --http server outlives the API it started against: once a read is older
// than contractTTL the next gate reads the contract again, so an upgrade is
// seen and a rollback is too, and a failed re-read keeps the last value.
func TestContractIsReadAgainAfterItsTTL(t *testing.T) {
	var contract atomic.Int64
	var down atomic.Bool
	contract.Store(6)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"status":"ok","contract":%d}`, contract.Load())
	}))
	defer srv.Close()
	client, err := NewClient(Options{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if !client.supports(ctx, scopesContract) {
		t.Fatal("contract 6 supports scopes")
	}
	contract.Store(0) // rolled back to an API that replaces notes
	if !client.supports(ctx, scopesContract) || client.predatesNow(ctx) {
		t.Fatal("within its TTL the last read stands")
	}
	old := contractTTL
	contractTTL = 0
	t.Cleanup(func() { contractTTL = old })
	if client.supports(ctx, scopesContract) || !client.predatesNow(ctx) {
		t.Fatal("after its TTL a rolled-back API must be seen")
	}
	contract.Store(7)
	if !client.supports(ctx, scopesContract) || client.predatesNow(ctx) {
		t.Fatal("after its TTL an upgraded API must be seen")
	}
	down.Store(true)
	if !client.supports(ctx, scopesContract) {
		t.Fatal("a failed re-read keeps the last contract")
	}
}

// Against an API that replaces notes on every update, a status-only call
// would erase them, so it is refused with instructions rather than sent.
func TestStatusOnlyUpdateIsRefusedAgainstAnOldAPI(t *testing.T) {
	cs, fake := sessionAgainstOldAPI(t)
	res, text := call(t, cs, "update_application_status", map[string]any{"application_id": "app-1", "status": "applied"})
	if !res.IsError || !strings.Contains(text, "notes") || !strings.Contains(text, "get_application") {
		t.Fatalf("expected a refusal that explains what to pass: %s", text)
	}
	if len(fake.patches) != 0 {
		t.Fatal("the refusal must happen before any request")
	}
	res, text = call(t, cs, "update_application_status", map[string]any{"application_id": "app-1", "status": "applied", "notes": "kept by hand"})
	if res.IsError {
		t.Fatalf("explicit notes must still work on an old API: %s", text)
	}
	if len(fake.patches) != 1 || fake.patches[0]["notes"] != "kept by hand" {
		t.Fatalf("explicit notes must be sent, got %v", fake.patches)
	}
}

func TestFilterGatesContract(t *testing.T) {
	for _, version := range []int{0, 6, 11, 12} {
		for _, field := range []string{"reject_eligibility_requirements", "reject_unlisted_languages"} {
			for _, enabled := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d/%s/%t", version, field, enabled), func(t *testing.T) {
					cs, fake := sessionUnchecked(t, false)
					fake.apiContract = version
					fake.noContract = version == 0
					res, message := call(t, cs, "set_filters", map[string]any{"name": "Gates", field: enabled})
					if res.IsError != (version < 12) {
						t.Fatal(message)
					}
					paths, _ := fake.savedFilters()
					if version < 12 && (len(paths) > 0 || !strings.Contains(message, "update the API") || !strings.Contains(message, field)) {
						t.Fatal(message, paths)
					}
				})
			}
		}
	}
}

func TestHistoryPolicyContract(t *testing.T) {
	for _, version := range []int{0, 14, 15} {
		for field, value := range map[string]string{"history_mode": "warn", "history_lookback": "all", "history_since": ""} {
			t.Run(fmt.Sprintf("%d/%s", version, field), func(t *testing.T) {
				cs, fake := sessionUnchecked(t, false)
				fake.apiContract = version
				fake.noContract = version == 0
				res, message := call(t, cs, "set_filters", map[string]any{"name": "History", field: value})
				if res.IsError != (version < historyPolicyContract) {
					t.Fatal(message)
				}
				paths, _ := fake.savedFilters()
				if version < historyPolicyContract && (len(paths) > 0 || !strings.Contains(message, "update the API to contract 15") || !strings.Contains(message, field)) {
					t.Fatal(message, paths)
				}
			})
		}
	}
}

func TestListJobsAppliedContract(t *testing.T) {
	for _, version := range []int{0, 16, 17} {
		for _, applied := range []string{"only", "hide"} {
			t.Run(fmt.Sprintf("%d/%s", version, applied), func(t *testing.T) {
				cs, fake := sessionUnchecked(t, false)
				fake.apiContract = version
				fake.noContract = version == 0
				fake.pages.Store(true)
				res, message := call(t, cs, "list_jobs", map[string]any{"state": "all", "applied": applied})
				if res.IsError != (version < appliedFilterContract) {
					t.Fatal(message)
				}
				if version < appliedFilterContract {
					if fake.lastJobQuery() != "" || !strings.Contains(message, "update the API to contract 17") || !strings.Contains(message, "applied") {
						t.Fatal(message, fake.lastJobQuery())
					}
					return
				}
				if want := "/api/jobs?applied=" + applied + "&fields=summary&limit=20&open=true&state=all"; fake.lastJobQuery() != want {
					t.Fatalf("asked for %s, want %s", fake.lastJobQuery(), want)
				}
			})
		}
	}
	// A failed health check leaves the contract unknown, which must refuse too.
	down, downFake := sessionUnchecked(t, false)
	downFake.healthDown = true
	downFake.pages.Store(true)
	if res, message := call(t, down, "list_jobs", map[string]any{"state": "all", "applied": "hide"}); !res.IsError || downFake.lastJobQuery() != "" {
		t.Fatal(message, downFake.lastJobQuery())
	}
	// Without applied, an older API is asked as before.
	cs, fake := sessionUnchecked(t, false)
	fake.apiContract = 16
	fake.pages.Store(true)
	if res, message := call(t, cs, "list_jobs", map[string]any{"state": "all"}); res.IsError || strings.Contains(fake.lastJobQuery(), "applied") {
		t.Fatal(message, fake.lastJobQuery())
	}
}
