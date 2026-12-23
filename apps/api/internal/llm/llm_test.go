package llm

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type stubProvider struct {
	calls int
	reply string
	err   error
}

func (s *stubProvider) Name() string  { return "stub" }
func (s *stubProvider) Model() string { return "stub-1" }
func (s *stubProvider) Complete(context.Context, Request) (string, error) {
	s.calls++
	return s.reply, s.err
}

type memoryCache map[string]string

type stubBackup struct{ stubProvider }

func (*stubBackup) Name() string  { return "ollama" }
func (*stubBackup) Model() string { return "backup-model" }

func (m memoryCache) LookupCompletion(_ context.Context, key string) (string, bool, error) {
	v, ok := m[key]
	return v, ok, nil
}
func (m memoryCache) StoreCompletion(_ context.Context, key, _, _, _, _, response string) error {
	m[key] = response
	return nil
}

func TestDisabledClientFallsBack(t *testing.T) {
	client, err := Build(Options{Provider: "none"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if client.Enabled() {
		t.Fatal("expected a disabled client by default")
	}
	if _, err = client.Complete(context.Background(), Request{Prompt: "hi"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
}

func TestCacheHitSkipsProvider(t *testing.T) {
	provider := &stubProvider{reply: "cached answer"}
	client := New(provider, memoryCache{}, 0, time.Hour)
	request := Request{Task: "answer_question", Prompt: "Why us?"}

	first, err := client.Complete(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if first.Cached || first.Text != "cached answer" {
		t.Fatalf("unexpected first result: %+v", first)
	}
	second, err := client.Complete(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Cached || second.Text != "cached answer" {
		t.Fatalf("expected a cache hit, got %+v", second)
	}
	if provider.calls != 1 {
		t.Fatalf("expected the provider to be called once, got %d", provider.calls)
	}
}

func TestCacheKeyChangesWithModel(t *testing.T) {
	request := Request{Task: "t", Prompt: "p"}
	if CacheKey("", "cli", "opus", request) == CacheKey("", "cli", "haiku", request) {
		t.Fatal("a model switch must not reuse another model's cached answer")
	}
}

// ownedCache records the account each answer is stored for.
type ownedCache struct {
	memoryCache
	owners map[string]string
}

func (c ownedCache) StoreCompletion(ctx context.Context, key, user, task, provider, model, response string) error {
	c.owners[key] = user
	return c.memoryCache.StoreCompletion(ctx, key, user, task, provider, model, response)
}

// Two accounts that send the same request, or fall back on the backup for it,
// each get and store an answer of their own.
func TestAccountsShareNoCachedAnswer(t *testing.T) {
	ctx := context.Background()
	req := Request{Task: "t", System: "s", Prompt: "same prompt"}
	for _, failing := range []bool{false, true} {
		primary, backup := &stubProvider{reply: "for a"}, &stubBackup{stubProvider{reply: "for a"}}
		if failing {
			primary.err = errors.New("primary failed")
		}
		answering := primary
		if failing {
			answering = &backup.stubProvider
		}
		cache := ownedCache{memoryCache{}, map[string]string{}}
		client := New(primary, cache, 0, time.Hour).WithBackup(backup)
		for _, account := range []string{"a", "b", ""} {
			answering.reply = "for " + account
			if got, err := client.ForUser(account).Complete(ctx, req); err != nil || got.Cached || got.Text != strings.TrimSpace(answering.reply) {
				t.Fatalf("account %q, backup %v: got %+v (%v), want an answer of its own", account, failing, got, err)
			}
		}
		answering.reply = "called again"
		for _, account := range []string{"a", "b", ""} {
			if got, err := client.ForUser(account).Complete(ctx, req); err != nil || !got.Cached || got.Text != strings.TrimSpace("for "+account) {
				t.Fatalf("account %q, backup %v: got %+v (%v), want its own cached answer", account, failing, got, err)
			}
		}
		for key, owner := range cache.owners {
			if want := strings.TrimSpace("for " + owner); cache.memoryCache[key] != want {
				t.Errorf("the answer %q is stored for account %q", cache.memoryCache[key], owner)
			}
		}
		if len(cache.owners) != 3 {
			t.Errorf("want one stored answer an account, got %v", cache.owners)
		}
	}
}

func TestExpiredModelDeadlineSkipsCacheAndProviders(t *testing.T) {
	req := Request{Prompt: "cached"}
	primary := &stubProvider{reply: "fresh"}
	backup := &stubBackup{}
	cache := memoryCache{CacheKey("", primary.Name(), primary.Model(), req): "cached answer"}
	client := New(primary, cache, 1, time.Hour).WithBackup(backup)
	expired := WithDeadline(t.Context(), time.Now().Add(-time.Second))
	if _, err := client.Complete(expired, req); err != ErrNoTime || primary.calls != 0 || backup.calls != 0 {
		t.Fatalf("expired request: %v, primary calls=%d backup calls=%d", err, primary.calls, backup.calls)
	}
	live := WithDeadline(t.Context(), time.Now().Add(time.Minute))
	if got, err := client.Complete(live, req); err != nil || !got.Cached || got.Text != "cached answer" {
		t.Fatalf("live cache hit: %+v, %v", got, err)
	}
	if got, err := client.Complete(t.Context(), Request{Prompt: "uncached"}); err != nil || got.Text != "fresh" || primary.calls != 1 {
		t.Fatalf("request without a deadline should still have one budget unit: %+v, %v", got, err)
	}
}

type slowPrimary struct{ stubProvider }

func (p *slowPrimary) Complete(ctx context.Context, _ Request) (string, error) {
	p.calls++
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(time.Minute):
		return "finished", nil
	}
}

func TestCompletionsShareModelDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		primary := &slowPrimary{}
		backup := &stubBackup{}
		client := New(primary, nil, 0, 0).WithBackup(backup)
		ctx := WithDeadline(t.Context(), time.Now().Add(time.Second))
		if _, err := client.Complete(ctx, Request{}); err != context.DeadlineExceeded {
			t.Fatalf("slow primary: got %v, want deadline exceeded", err)
		}
		if _, err := client.Complete(ctx, Request{}); err != ErrNoTime {
			t.Fatalf("second completion: got %v, want ErrNoTime", err)
		}
		if ctx.Err() != nil || primary.calls != 1 || backup.calls != 0 {
			t.Fatalf("request error=%v primary calls=%d backup calls=%d", ctx.Err(), primary.calls, backup.calls)
		}
	})
}

func TestBackupCacheAndBudgetAfterPrimaryFailure(t *testing.T) {
	ctx := context.Background()
	req := Request{Prompt: "same question"}
	primary := &stubProvider{err: errors.New("primary failed")}
	backup := &stubBackup{stubProvider{reply: " backup answer "}}
	cache := memoryCache{}
	client := New(primary, cache, 2, time.Hour).WithBackup(backup)
	want := Result{Text: "backup answer", Provider: "ollama", Model: "backup-model", Backup: true}
	for i := 0; i < 2; i++ {
		want.Cached = i == 1
		got, err := client.Complete(ctx, req)
		if err != nil || got != want || primary.calls != i+1 || backup.calls != 1 {
			t.Fatalf("completion %d: %+v, %v; calls primary=%d backup=%d", i+1, got, err, primary.calls, backup.calls)
		}
	}
	if len(cache) != 1 || cache[CacheKey("", "backup:ollama", "backup-model", req)] != want.Text {
		t.Fatalf("backup answer cached under the wrong key: %v", cache)
	}
	if _, err := client.Complete(ctx, req); err != ErrBudget || primary.calls != 2 || backup.calls != 1 {
		t.Fatalf("exhausted budget: %v; calls primary=%d backup=%d", err, primary.calls, backup.calls)
	}
}

func TestPromotedBackupMissesPrimaryCache(t *testing.T) {
	cache := memoryCache{}
	req := Request{Prompt: "same request"}
	backup := &stubBackup{stubProvider{reply: "fallback"}}
	client := New(&stubProvider{err: ErrUnavailable}, cache, 0, 0).WithBackup(backup)
	if got, err := client.Complete(t.Context(), req); err != nil || !got.Backup || len(cache) != 1 {
		t.Fatalf("expected a stored backup answer, got %+v, %v", got, err)
	}
	backup.reply = "new primary answer"
	got, err := New(backup, cache, 0, 0).Complete(t.Context(), req)
	if err != nil || got.Cached || got.Backup || got.Text != backup.reply || backup.calls != 2 {
		t.Fatalf("promoted backup: %+v, %v; calls=%d", got, err, backup.calls)
	}
}

func TestPrimaryRecoveryTakesPrecedenceOverCachedBackup(t *testing.T) {
	req := Request{Prompt: "same question"}
	primary := &stubProvider{reply: " \n "}
	backup := &stubBackup{stubProvider{reply: "fallback"}}
	client := New(primary, memoryCache{}, 0, 0).WithBackup(backup)
	if got, err := client.Complete(t.Context(), req); err != nil || !got.Backup || got.Text != "fallback" {
		t.Fatalf("whitespace primary: %+v, %v", got, err)
	}
	primary.reply = "primary"
	for _, cached := range []bool{false, true} {
		got, err := client.Complete(t.Context(), req)
		if err != nil || got.Backup || got.Text != "primary" || got.Cached != cached || backup.calls != 1 {
			t.Fatalf("primary recovery: %+v, %v; backup calls=%d", got, err, backup.calls)
		}
	}
}

func TestBackupFailurePreservesBothErrors(t *testing.T) {
	primaryErr := errors.New("primary offline")
	for _, backupErr := range []error{errors.New("backup offline"), ErrEmpty} {
		t.Run(backupErr.Error(), func(t *testing.T) {
			backup := &stubBackup{stubProvider{err: backupErr}}
			if backupErr == ErrEmpty {
				backup.err, backup.reply = nil, "  "
			}
			client := New(&stubProvider{err: primaryErr}, nil, 0, 0).WithBackup(backup)
			_, err := client.Complete(t.Context(), Request{})
			for _, want := range []error{primaryErr, backupErr} {
				if !errors.Is(err, want) || !strings.Contains(err.Error(), want.Error()) {
					t.Fatalf("missing %v in %v", want, err)
				}
			}
		})
	}
}

func TestPrimaryErrorWithoutFallback(t *testing.T) {
	primaryErr := errors.New("primary offline")
	client := New(&stubProvider{err: primaryErr}, nil, 0, 0).WithBackup(nil)
	if _, err := client.Complete(t.Context(), Request{}); err != primaryErr {
		t.Fatalf("without backup got %v, want original error", err)
	}
}

type cancellingPrimary struct {
	stubProvider
	cancel context.CancelFunc
}

func (p *cancellingPrimary) Complete(ctx context.Context, _ Request) (string, error) {
	p.cancel()
	return "", ctx.Err()
}

func TestCancellationDuringPrimarySkipsBackup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	backup := &stubBackup{}
	client := New(&cancellingPrimary{cancel: cancel}, nil, 0, 0).WithBackup(backup)
	if _, err := client.Complete(ctx, Request{}); err != context.Canceled || backup.calls != 0 {
		t.Fatalf("cancelled request: %v; backup calls=%d", err, backup.calls)
	}
}

func TestDescribeBackup(t *testing.T) {
	var disabled *Client
	client := New(&stubProvider{}, nil, 0, 0)
	if enabled, provider, backup := disabled.Status(); enabled || provider != "disabled" || backup != "" {
		t.Fatalf("unexpected nil client status: %t %q %q", enabled, provider, backup)
	}
	if disabled.BackupDescribe() != "" || client.BackupDescribe() != "" || client.Describe() != "stub/stub-1" {
		t.Fatal("unexpected description without a backup")
	}
	client.WithBackup(&stubBackup{})
	if client.BackupDescribe() != "ollama/backup-model" || client.Describe() != "stub/stub-1" {
		t.Fatalf("unexpected descriptions: %q, %q", client.Describe(), client.BackupDescribe())
	}
}

func TestBuildBackupProvider(t *testing.T) {
	for _, disabled := range []string{"", "none", "off", "disabled"} {
		client, err := Build(Options{Provider: "cli", CLICommand: "claude", BackupProvider: disabled}, nil)
		if err != nil || !client.Enabled() || client.BackupDescribe() != "" {
			t.Fatalf("backup %q: %v, %v", disabled, client, err)
		}
	}
	client, err := Build(Options{Provider: "cli", CLICommand: "claude", BackupProvider: "ollama", BackupModel: "local-model"}, nil)
	if err != nil || client.BackupDescribe() != "ollama/local-model" {
		t.Fatalf("Ollama backup: %v, %v", client, err)
	}
	for _, tc := range []struct{ primary, backup, message string }{
		{"none", "ollama", "LLM_BACKUP_PROVIDER needs LLM_PROVIDER"},
		{"ollama", "ollama", "cannot both be ollama"},
		{"cli", "cli", "unknown LLM_BACKUP_PROVIDER"},
	} {
		_, err := Build(Options{Provider: tc.primary, CLICommand: "claude", BackupProvider: tc.backup}, nil)
		if err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("primary %q backup %q: %v", tc.primary, tc.backup, err)
		}
	}
}

func TestBudgetIsEnforced(t *testing.T) {
	provider := &stubProvider{reply: "ok"}
	client := New(provider, nil, 2, time.Hour)
	for i := 0; i < 2; i++ {
		if _, err := client.Complete(context.Background(), Request{Prompt: strings.Repeat("a", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.Complete(context.Background(), Request{Prompt: "third"}); !errors.Is(err, ErrBudget) {
		t.Fatalf("expected ErrBudget, got %v", err)
	}
}

// Each account spends its own share as well as the server's budget, a
// refused call spends neither, and a share comes back after its window.
func TestUserBudgetCountsPerAccountAndOverall(t *testing.T) {
	ctx := context.Background()
	provider := &stubProvider{reply: "ok"}
	client := New(provider, nil, 3, time.Hour).WithUserLimit(1)
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	client.meter.now = func() time.Time { return now }
	ask := func(c *Client, prompt string) error {
		_, err := c.Complete(ctx, Request{Prompt: prompt})
		return err
	}
	a, b, c := client.ForUser("a"), client.ForUser("b"), client.ForUser("c")
	if err := ask(a, "a1"); err != nil {
		t.Fatal(err)
	}
	if err := ask(a, "a2"); !errors.Is(err, ErrUserBudget) || !errors.Is(err, ErrBudget) {
		t.Fatalf("an account past its share: %v", err)
	}
	if err := ask(b, "b1"); err != nil {
		t.Fatalf("another account was refused: %v", err)
	}
	if err := ask(c, "c1"); err != nil {
		t.Fatalf("a refused call spent the server's budget: %v", err)
	}
	if err := ask(client.ForUser("d"), "d1"); err != ErrBudget {
		t.Fatalf("the server's budget was not enforced: %v", err)
	}
	if err := ask(client, "no account"); err != ErrBudget {
		t.Fatalf("a call for no account skipped the server's budget: %v", err)
	}
	if provider.calls != 3 {
		t.Fatalf("provider called %d times, want 3", provider.calls)
	}
	now = now.Add(time.Hour + time.Second)
	if err := ask(a, "a3"); err != nil {
		t.Fatalf("a share did not come back after its window: %v", err)
	}
	if err := ask(client.ForUser("e"), "e1"); err != nil {
		t.Fatal(err)
	}
	if got := len(client.meter.users); got != 2 {
		t.Fatalf("expired shares kept: %d accounts counted, want 2", got)
	}
}

// A call the server's budget refuses spends nothing of the account's share.
func TestServerRefusalKeepsTheAccountsShare(t *testing.T) {
	ctx := context.Background()
	client := New(&stubProvider{reply: "ok"}, nil, 1, time.Hour).WithUserLimit(1)
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	client.meter.now = func() time.Time { return now }
	if _, err := client.ForUser("b").Complete(ctx, Request{Prompt: "b"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(30 * time.Minute)
	if _, err := client.ForUser("a").Complete(ctx, Request{Prompt: "a1"}); err != ErrBudget {
		t.Fatalf("the server's budget did not refuse: %v", err)
	}
	now = now.Add(31 * time.Minute)
	if _, err := client.ForUser("a").Complete(ctx, Request{Prompt: "a2"}); err != nil {
		t.Fatalf("a refused call spent the account's share: %v", err)
	}
}

// A cached answer spends nothing, and a failed primary call that the backup
// answers spends the account's share once.
func TestAccountShareWithCacheAndBackup(t *testing.T) {
	ctx := context.Background()
	primary := &stubProvider{reply: "fresh"}
	cache := memoryCache{CacheKey("a", "stub", "stub-1", Request{Prompt: "cached"}): "from cache"}
	client := New(primary, cache, 10, time.Hour).WithUserLimit(1)
	a := client.ForUser("a")
	if got, err := a.Complete(ctx, Request{Prompt: "cached"}); err != nil || !got.Cached {
		t.Fatalf("cached answer: %+v, %v", got, err)
	}
	if _, err := a.Complete(ctx, Request{Prompt: "fresh"}); err != nil {
		t.Fatalf("a cached answer spent the share: %v", err)
	}

	failing := &stubProvider{err: errors.New("primary failed")}
	backup := &stubBackup{stubProvider{reply: "backup answer"}}
	client = New(failing, nil, 10, time.Hour).WithUserLimit(1).WithBackup(backup)
	b := client.ForUser("b")
	if got, err := b.Complete(ctx, Request{Prompt: "one"}); err != nil || !got.Backup {
		t.Fatalf("backup answer: %+v, %v", got, err)
	}
	if _, err := b.Complete(ctx, Request{Prompt: "two"}); !errors.Is(err, ErrUserBudget) || failing.calls != 1 || backup.calls != 1 {
		t.Fatalf("the backup path spent the share %v; calls primary=%d backup=%d", err, failing.calls, backup.calls)
	}
}

type countingProvider struct{ calls atomic.Int32 }

func (*countingProvider) Name() string  { return "counting" }
func (*countingProvider) Model() string { return "counting-1" }
func (p *countingProvider) Complete(context.Context, Request) (string, error) {
	p.calls.Add(1)
	return "ok", nil
}

// Accounts calling at once share one meter: the provider is reached exactly
// as often as the server's budget allows, and no account past its share.
func TestAccountsCallingAtOnceShareOneMeter(t *testing.T) {
	provider := &countingProvider{}
	client := New(provider, nil, 10, time.Hour).WithUserLimit(4)
	var mu sync.Mutex
	got := map[string]int{}
	var wg sync.WaitGroup
	for _, user := range []string{"a", "b", "c", "d"} {
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := client.ForUser(user).Complete(context.Background(), Request{Prompt: user + strconv.Itoa(i)}); err == nil {
					mu.Lock()
					got[user]++
					mu.Unlock()
				}
			}()
		}
	}
	wg.Wait()
	total := 0
	for user, n := range got {
		if n > 4 {
			t.Fatalf("account %s got %d calls past its share of 4", user, n)
		}
		total += n
	}
	if total != 10 || provider.calls.Load() != 10 {
		t.Fatalf("%d calls answered and %d reached the provider, want 10", total, provider.calls.Load())
	}
}

func TestBuildSetsTheAccountShare(t *testing.T) {
	client, err := Build(Options{Provider: "ollama", Model: "m", OllamaURL: "http://127.0.0.1:1", CallsPerHour: 7, UserCallsPerHour: 3}, nil)
	if err != nil || client.meter.limit != 7 || client.meter.userLimit != 3 {
		t.Fatalf("Build: %v, limit %d share %d", err, client.meter.limit, client.meter.userLimit)
	}
}

// Without a share of its own, an account spends only the server's budget.
func TestUserBudgetOffCountsOnlyOverall(t *testing.T) {
	provider := &stubProvider{reply: "ok"}
	client := New(provider, nil, 2, time.Hour)
	a := client.ForUser("a")
	for i := 0; i < 2; i++ {
		if _, err := a.Complete(context.Background(), Request{Prompt: strings.Repeat("a", i+1)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Complete(context.Background(), Request{Prompt: "third"}); err != ErrBudget {
		t.Fatalf("expected the server's ErrBudget, got %v", err)
	}
	if len(client.meter.users) != 0 || (*Client)(nil).ForUser("a") != nil {
		t.Fatal("an account was counted with no share set, or a nil client gained one")
	}
}

func TestEmptyResponseIsAnError(t *testing.T) {
	client := New(&stubProvider{reply: "   "}, nil, 0, time.Hour)
	if _, err := client.Complete(context.Background(), Request{Prompt: "p"}); !errors.Is(err, ErrEmpty) {
		t.Fatalf("expected ErrEmpty, got %v", err)
	}
}

func TestBuildRejectsCLIWithoutCommand(t *testing.T) {
	if _, err := Build(Options{Provider: "cli"}, nil); err == nil {
		t.Fatal("expected an error when LLM_CLI_COMMAND is missing")
	}
	if _, err := Build(Options{Provider: "wat"}, nil); err == nil {
		t.Fatal("expected an error for an unknown provider")
	}
}

// The CLI provider is exercised by re-running this test binary as the
// subprocess, which keeps the test cross-platform and dependency-free. The
// helper's mode travels as an argument, so the real environment filter applies.
func helperCLI(mode string, extra ...string) *CLI {
	args := append([]string{"-test.run=TestCLIHelperProcess", "--", "helper=" + mode}, extra...)
	return &CLI{Command: os.Args[0], Args: args, Timeout: 20 * time.Second}
}

func TestCLIProviderReadsStdin(t *testing.T) {
	out, err := helperCLI("echo").Complete(context.Background(), Request{System: "Be brief.", Prompt: "Hello"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Be brief.") || !strings.Contains(out, "Hello") {
		t.Fatalf("system and prompt should both reach the CLI, got %q", out)
	}
}

func TestCLIProviderSurfacesFailure(t *testing.T) {
	if _, err := helperCLI("fail").Complete(context.Background(), Request{Prompt: "Hello"}); err == nil {
		t.Fatal("expected a non-zero exit to surface as an error")
	}
}

func TestCLIProviderSubstitutesInlinePrompt(t *testing.T) {
	out, err := helperCLI("args", PromptPlaceholder, "").Complete(context.Background(), Request{Prompt: "inline prompt"})
	if err != nil {
		t.Fatal(err)
	}
	if out != "[inline prompt][]" {
		t.Fatalf("expected the prompt and an empty argument to arrive as separate arguments, got %q", out)
	}
}

func TestCLIProviderPassesOnlyAllowedEnvironment(t *testing.T) {
	t.Setenv("JWT_SECRET", "not-for-the-cli")
	t.Setenv("DATABASE_URL", "postgres://not-for-the-cli")
	t.Setenv("SMTP_PASSWORD", "not-for-the-cli")
	t.Setenv("GOOGLE_CLIENT_SECRET", "not-for-the-cli")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "for=the=cli")
	t.Setenv("HOME", "/home/jobpilot")
	t.Setenv("USE_BUILTIN_RIPGREP", "0")
	t.Setenv("DISABLE_AUTOUPDATER", "1")
	out, err := helperCLI("env").Complete(context.Background(), Request{Prompt: "Hello"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			got[strings.ToUpper(name)] = value
		}
	}
	for _, secret := range []string{"JWT_SECRET", "DATABASE_URL", "SMTP_PASSWORD", "GOOGLE_CLIENT_SECRET"} {
		if _, found := got[secret]; found {
			t.Fatalf("%s reached the CLI", secret)
		}
	}
	want := map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "for=the=cli", "HOME": "/home/jobpilot", "USE_BUILTIN_RIPGREP": "0", "DISABLE_AUTOUPDATER": "1"}
	for name, value := range want {
		if got[name] != value {
			t.Fatalf("%s should reach the CLI as %q, got %q", name, value, got[name])
		}
	}
	if got["PATH"] == "" {
		t.Fatal("PATH should reach the CLI")
	}
}

func TestCLIEnvFilter(t *testing.T) {
	got := cliEnv([]string{"Path=C:\bin", "=C:=C:\\", "noequals", "JWT_SECRET=x", "openai_api_key=k", "X=y"})
	if strings.Join(got, ";") != "Path=C:\bin;openai_api_key=k" {
		t.Fatalf("unexpected environment: %q", got)
	}
}

func TestCLIProviderRunsInAnEmptyFolderItRemoves(t *testing.T) {
	out, err := helperCLI("cwd").Complete(context.Background(), Request{Prompt: "Hello"})
	if err != nil {
		t.Fatal(err)
	}
	dir, count, _ := strings.Cut(out, "\n")
	here, _ := os.Getwd()
	if dir == "" || dir == here || count != "0" {
		t.Fatalf("the CLI should run in an empty folder of its own, got %q with %q entries", dir, count)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the CLI's folder %q should be removed after the call", dir)
	}
}

func TestCLIProviderRunsInAFolderOfItsOwnUnderDir(t *testing.T) {
	parent := t.TempDir()
	if err := os.WriteFile(parent+"/left-by-someone", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cli := helperCLI("cwd")
	cli.Dir = parent
	var dirs []string
	for range 2 {
		out, err := cli.Complete(context.Background(), Request{Prompt: "Hello"})
		if err != nil {
			t.Fatal(err)
		}
		dir, count, _ := strings.Cut(out, "\n")
		if count != "0" || !sameDir(t, filepath.Dir(dir), parent) {
			t.Fatalf("each call needs an empty folder of its own under %q, got %q with %q entries", parent, dir, count)
		}
		dirs = append(dirs, dir)
	}
	if dirs[0] == dirs[1] {
		t.Fatal("two calls shared a folder")
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the configured folder should keep only its own file, got %v (%v)", entries, err)
	}
}

func TestCLIProviderReportsAMissingFolder(t *testing.T) {
	cli := helperCLI("echo")
	cli.Dir = t.TempDir() + "/missing"
	if _, err := cli.Complete(context.Background(), Request{Prompt: "Hello"}); err == nil || !strings.Contains(err.Error(), "no working folder") {
		t.Fatalf("expected a working folder error, got %v", err)
	}
}

func TestCLIProviderRefusesOversizedOutput(t *testing.T) {
	if _, err := helperCLI("flood").Complete(context.Background(), Request{Prompt: "Hello"}); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("expected an oversized output error, got %v", err)
	}
}

func TestCLIProviderTimesOut(t *testing.T) {
	cli := helperCLI("sleep")
	cli.Timeout = 300 * time.Millisecond
	start := time.Now()
	_, err := cli.Complete(context.Background(), Request{Prompt: "Hello"})
	if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(start) > 10*time.Second {
		t.Fatalf("expected a prompt timeout, got %v after %s", err, time.Since(start))
	}
}

func TestCLIProviderRefusesOutputAChildKeptOpen(t *testing.T) {
	// The child holds the output until the test lets it go, so no runner is slow enough to pass.
	signals := t.TempDir()
	defer func() {
		// Let the child go and wait for it, so Windows can remove the test binary.
		if err := os.WriteFile(filepath.Join(signals, "release"), nil, 0o600); err != nil {
			t.Error(err)
			return
		}
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(signals, "gone")); err == nil {
				time.Sleep(500 * time.Millisecond)
				return
			}
		}
		t.Error("the child did not exit after its release")
	}()
	cli := helperCLI("orphan", signals)
	cli.Dir = t.TempDir() // the child still runs in the call's folder, so the test's cleanup removes it
	cli.waitDelay = 300 * time.Millisecond
	start := time.Now()
	_, err := cli.Complete(context.Background(), Request{Prompt: "Hello"})
	if err == nil || !strings.Contains(err.Error(), "kept its output open") || time.Since(start) > 10*time.Second {
		t.Fatalf("expected the cut-short output to be refused, got %v after %s", err, time.Since(start))
	}
}

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

func TestCLIHelperProcess(t *testing.T) {
	var mode string
	var rest []string
	for i, arg := range os.Args {
		if strings.HasPrefix(arg, "helper=") {
			mode, rest = strings.TrimPrefix(arg, "helper="), os.Args[i+1:]
		}
	}
	if mode == "" {
		t.Skip("helper process; not a real test")
	}
	switch mode {
	case "fail":
		os.Stderr.WriteString("simulated CLI failure\n")
		os.Exit(3)
	case "args":
		for _, arg := range rest {
			os.Stdout.WriteString("[" + arg + "]")
		}
	case "env":
		os.Stdout.WriteString(strings.Join(os.Environ(), "\n"))
	case "cwd":
		dir, err := os.Getwd()
		if err != nil {
			os.Exit(4)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			os.Exit(5)
		}
		os.Stdout.WriteString(dir + "\n" + strconv.Itoa(len(entries)))
	case "flood":
		chunk := []byte(strings.Repeat("x", 64<<10))
		for range 20 {
			os.Stdout.Write(chunk)
		}
	case "sleep":
		time.Sleep(time.Minute)
	case "linger":
		// Hold stdout until the test writes "release" in the signal folder, at most a minute.
		signals := rest[0]
		for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(signals, "release")); err == nil {
				break
			}
		}
		os.WriteFile(filepath.Join(signals, "gone"), nil, 0o600)
	case "orphan":
		// A child that keeps stdout open after this process exits.
		child := exec.Command(os.Args[0], "-test.run=TestCLIHelperProcess", "--", "helper=linger", rest[0])
		child.Stdout = os.Stdout
		if child.Start() != nil {
			os.Exit(6)
		}
		os.Stdout.WriteString("a draft cut sho")
	default:
		buf := make([]byte, 4096)
		n, _ := os.Stdin.Read(buf)
		os.Stdout.Write(buf[:n])
	}
	os.Exit(0)
}
