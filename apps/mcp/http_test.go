package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"jobpilot/core/mcp/internal/jobpilot"
)

const testHTTPToken = "http-token-0123456789abcdef0123456789"

func TestParseArgs(t *testing.T) {
	for _, tc := range []struct {
		argv    []string
		want    cliArgs
		wantErr string
	}{
		{argv: nil},
		{argv: []string{"--help"}, want: cliArgs{help: true}},
		{argv: []string{"help"}, want: cliArgs{help: true}},
		{argv: []string{"version"}, want: cliArgs{version: true}},
		{argv: []string{"--http", "127.0.0.1:8746", "--http-token-file", "t"}, want: cliArgs{httpAddr: "127.0.0.1:8746", tokenFile: "t"}},
		{argv: []string{"--http=127.0.0.1:8746", "--http-token-file=t"}, want: cliArgs{httpAddr: "127.0.0.1:8746", tokenFile: "t"}},
		{argv: []string{"--http", "127.0.0.1:8746"}, wantErr: "needs --http-token-file"},
		{argv: []string{"--http-token-file", "t"}, wantErr: "only with --http"},
		{argv: []string{"--http"}, wantErr: "needs a value"},
		{argv: []string{"--http="}, wantErr: "needs a value"},
		{argv: []string{"--htp", "127.0.0.1:1"}, wantErr: "unknown argument"},
		{argv: []string{"serve"}, wantErr: "unknown argument"},
	} {
		got, err := parseArgs(tc.argv)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("parseArgs(%q) error = %v, want %q", tc.argv, err, tc.wantErr)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("parseArgs(%q) = %+v, %v; want %+v", tc.argv, got, err, tc.want)
		}
	}
}

func TestReadHTTPToken(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, content, wantErr string
	}{
		{name: "LF", content: testHTTPToken + "\n"},
		{name: "CRLF", content: testHTTPToken + "\r\n"},
		{name: "bare", content: testHTTPToken},
		{name: "short", content: "short-token", wantErr: "32 to 4096"},
		{name: "empty", content: "", wantErr: "32 to 4096"},
		{name: "inner space", content: "abc def" + testHTTPToken, wantErr: "visible ASCII"},
		{name: "two lines", content: testHTTPToken + "\n" + testHTTPToken, wantErr: "visible ASCII"},
		{name: "non-ASCII", content: testHTTPToken + "é", wantErr: "visible ASCII"},
		{name: "too long", content: strings.Repeat("x", 4097), wantErr: "32 to 4096"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-"))
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readHTTPToken(path)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				if strings.Contains(err.Error(), testHTTPToken) {
					t.Fatal("the error exposed the token")
				}
				return
			}
			if err != nil || got != testHTTPToken {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
	if _, err := readHTTPToken(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing file must be refused")
	}
	if _, err := readHTTPToken(dir); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("a directory must be refused: %v", err)
	}
}

func TestListenLoopback(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "localhost:0", "LOCALHOST:0", "127.0.0.2:0"} {
		ln, err := listenLoopback(addr)
		if err != nil {
			if strings.Contains(err.Error(), "loopback only") {
				t.Errorf("%s was refused: %v", addr, err)
			}
			continue // 127.0.0.2 is not bound on every system
		}
		host, _, _ := net.SplitHostPort(ln.Addr().String())
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			t.Errorf("%s listened on %s", addr, ln.Addr())
		}
		ln.Close()
	}
	if ln, err := listenLoopback("[::1]:0"); err == nil {
		ln.Close()
	} else if strings.Contains(err.Error(), "loopback only") {
		t.Errorf("[::1] was refused: %v", err)
	}
	for _, addr := range []string{"0.0.0.0:0", ":0", "[::]:0", "192.0.2.1:0", "example.com:0", "[fe80::1%1]:0", "[::ffff:192.0.2.1]:0", "127.0.0.1"} {
		ln, err := listenLoopback(addr)
		if err == nil {
			ln.Close()
			t.Errorf("%s was accepted", addr)
		}
	}
}

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1:8746": true, "localhost": true, "LocalHost:1": true, "[::1]:8746": true, "::1": true, "127.9.9.9": true,
		"": false, "example.com": false, "localhost.example.com:1": false, "0.0.0.0": false, "192.0.2.1:8746": false, "[fe80::1%25eth0]:1": false,
	} {
		if got := isLoopbackHost(host); got != want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}

// fakeProfileAPI answers the profile endpoint and records the token each request carried.
func fakeProfileAPI(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path != "/api/profile" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"name":"Test Candidate","current_title":"Backend Engineer"}`)
	}))
	t.Cleanup(api.Close)
	return api, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

func connectHTTP(t *testing.T, ctx context.Context, endpoint, token string) (*mcp.ClientSession, error) {
	t.Helper()
	transport := &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: &http.Client{Transport: bearer{token: token, next: http.DefaultTransport}},
		MaxRetries: -1,
	}
	return mcp.NewClient(&mcp.Implementation{Name: "http-test", Version: "0"}, nil).Connect(ctx, transport, nil)
}

func profileText(t *testing.T, ctx context.Context, cs *mcp.ClientSession) string {
	t.Helper()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_profile"})
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	if res.IsError {
		t.Fatalf("get_profile failed: %s", text.String())
	}
	return text.String()
}

func TestHTTPHandlerServesSessionsAndRefusesStrangers(t *testing.T) {
	api, seen := fakeProfileAPI(t)
	client, err := jobpilot.NewClient(jobpilot.Options{BaseURL: api.URL, Token: "jpat_api-token"})
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(httpHandler(jobpilot.NewServer(client, "test", logger), testHTTPToken))
	defer srv.Close()
	endpoint := srv.URL + httpPath
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	// Two sessions at once share the one server.
	var sessions []*mcp.ClientSession
	for range 2 {
		cs, err := connectHTTP(t, ctx, endpoint, testHTTPToken)
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		sessions = append(sessions, cs)
	}
	tools, err := sessions[0].ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) < 30 {
		t.Fatalf("the full catalog should be listed, got %d tools", len(tools.Tools))
	}
	var wg sync.WaitGroup
	for _, cs := range sessions {
		wg.Go(func() {
			if text := profileText(t, ctx, cs); !strings.Contains(text, "Test Candidate") {
				t.Errorf("profile through HTTP: %s", text)
			}
		})
	}
	wg.Wait()
	for _, auth := range seen() {
		if auth != "Bearer jpat_api-token" {
			t.Fatalf("the API must see only its own token, got %q", auth)
		}
	}

	if _, err := connectHTTP(t, ctx, endpoint, "wrong-token-0123456789abcdef0123456789"); err == nil {
		t.Fatal("a wrong token must not open a session")
	}

	post := func(mutate func(*http.Request)) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer "+testHTTPToken)
		mutate(req)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res
	}
	for name, tc := range map[string]struct {
		mutate func(*http.Request)
		status int
	}{
		"no token":             {func(r *http.Request) { r.Header.Del("Authorization") }, http.StatusUnauthorized},
		"wrong token":          {func(r *http.Request) { r.Header.Set("Authorization", "Bearer x"+testHTTPToken) }, http.StatusUnauthorized},
		"token without Bearer": {func(r *http.Request) { r.Header.Set("Authorization", testHTTPToken) }, http.StatusUnauthorized},
		"foreign host":         {func(r *http.Request) { r.Host = "jobpilot.example" }, http.StatusForbidden},
		"rebinding host":       {func(r *http.Request) { r.Host = "localhost.example:80" }, http.StatusForbidden},
		"foreign origin":       {func(r *http.Request) { r.Header.Set("Origin", "https://jobpilot.example") }, http.StatusForbidden},
		"opaque origin":        {func(r *http.Request) { r.Header.Set("Origin", "null") }, http.StatusForbidden},
		"other path":           {func(r *http.Request) { r.URL.Path = "/api/profile" }, http.StatusNotFound},
	} {
		if res := post(tc.mutate); res.StatusCode != tc.status {
			t.Errorf("%s: status %d, want %d", name, res.StatusCode, tc.status)
		} else if tc.status == http.StatusUnauthorized && res.Header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: 401 without WWW-Authenticate: Bearer", name)
		}
	}
	// A loopback origin, such as a local inspector, passes the origin check.
	if res := post(func(r *http.Request) { r.Header.Set("Origin", "http://localhost:6274") }); res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnauthorized {
		t.Errorf("a loopback origin was refused: %d", res.StatusCode)
	}
}

func TestServeHTTPStopsWhenTheContextEnds(t *testing.T) {
	ln, err := listenLoopback("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := jobpilot.NewServer(jobpilot.Unconfigured(errors.New("test")), "test", logger)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveHTTP(ctx, server, ln, testHTTPToken, logger) }()
	callCtx, callCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer callCancel()
	cs, err := connectHTTP(t, callCtx, "http://"+ln.Addr().String()+httpPath, testHTTPToken)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("a cancelled server should stop cleanly: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the server did not stop after its context ended")
	}
	if conn, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second); err == nil {
		conn.Close()
		t.Fatal("the listener is still open")
	}
}

// The built binary, started the way the gateway starts it, serves tools over HTTP.
func TestBinaryServesOverHTTP(t *testing.T) {
	bin := buildMCP(t)
	api, seen := fakeProfileAPI(t)
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "http.token")
	if err := os.WriteFile(tokenFile, []byte(testHTTPToken+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.Command(bin, "--http", "127.0.0.1:0", "--http-token-file", tokenFile)
	cmd.Env = append(os.Environ(), "JOBPILOT_API_URL="+api.URL, "JOBPILOT_TOKEN=jpat_api-token", "JOBPILOT_TOKEN_FILE=", "JOBPILOT_EMAIL=", "JOBPILOT_PASSWORD=", "JOBPILOT_PASSWORD_FILE=", "JOBPILOT_CV_DIR=")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	ready := regexp.MustCompile(`transport=http url=(http://127\.0\.0\.1:\d+/mcp)`)
	endpoint := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stderr)
		sent := false
		for scanner.Scan() {
			line := scanner.Text()
			if strings.Contains(line, testHTTPToken) || strings.Contains(line, "jpat_api-token") {
				t.Errorf("a log line exposed a token: %s", line)
			}
			if m := ready.FindStringSubmatch(line); m != nil && !sent {
				endpoint <- m[1]
				sent = true
			}
		}
	}()
	var url string
	select {
	case url = <-endpoint:
	case <-time.After(30 * time.Second):
		t.Fatal("the server never reported its address")
	}
	cs, err := connectHTTP(t, ctx, url, testHTTPToken)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if text := profileText(t, ctx, cs); !strings.Contains(text, "Test Candidate") {
		t.Fatalf("profile through the binary: %s", text)
	}
	if len(seen()) == 0 {
		t.Fatal("the fake API was never called")
	}
}

func TestBinaryRefusesUnsafeHTTPSetups(t *testing.T) {
	bin := buildMCP(t)
	dir := t.TempDir()
	good := filepath.Join(dir, "good.token")
	short := filepath.Join(dir, "short.token")
	if err := os.WriteFile(good, []byte(testHTTPToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(short, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args []string
		want string
		code int
	}{
		"every interface": {[]string{"--http", "0.0.0.0:0", "--http-token-file", good}, "loopback only", 1},
		"short token":     {[]string{"--http", "127.0.0.1:0", "--http-token-file", short}, "32 to 4096", 1},
		"no token file":   {[]string{"--http", "127.0.0.1:0"}, "needs --http-token-file", 2},
		"misspelt flag":   {[]string{"--htp", "127.0.0.1:0"}, "unknown argument", 2},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, tc.args...)
			cmd.Env = append(os.Environ(), "JOBPILOT_API_URL=http://127.0.0.1:1", "JOBPILOT_TOKEN=", "JOBPILOT_TOKEN_FILE=")
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.code {
				t.Fatalf("want exit %d, got %v\n%s", tc.code, err, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("output should say %q:\n%s", tc.want, out)
			}
			if strings.Contains(string(out), testHTTPToken) {
				t.Fatal("the output exposed the token")
			}
		})
	}
}
