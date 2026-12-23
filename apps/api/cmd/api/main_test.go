package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jobpilot/core/api/internal/config"
	"jobpilot/core/api/internal/cv"
)

// Each configured origin has to reach the reader the server is given, or the
// end-to-end test's fake boards would be bypassed for the public services.
// Every provider gets its own origin, so a setting wired to the wrong provider fails.
func TestFormReaderUsesTheConfiguredOrigins(t *testing.T) {
	var mu sync.Mutex
	seen := map[string][]string{}
	origin := func(name string) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen[name] = append(seen[name], r.URL.Path)
			mu.Unlock()
			http.NotFound(w, r)
		}))
		t.Cleanup(server.Close)
		return server
	}
	greenhouse, ashby, recruitee := origin("greenhouse"), origin("ashby"), origin("recruitee")

	reader := formReader(config.Config{ATSGreenhouseURL: greenhouse.URL, ATSAshbyURL: ashby.URL, ATSRecruiteeURL: recruitee.URL})
	for _, tc := range []struct{ link, origin, path string }{
		{"https://boards.greenhouse.io/fakeco/jobs/12345", "greenhouse", "/v1/boards/fakeco/jobs/12345"},
		{"https://jobs.ashbyhq.com/fakeco/6afff2cc", "ashby", "/api/non-user-graphql"},
		{"https://fakeco.recruitee.com/o/backend-engineer", "recruitee", "/api/offers/backend-engineer"},
	} {
		mu.Lock()
		clear(seen)
		mu.Unlock()

		_, _ = reader.Fetch(context.Background(), tc.link)

		mu.Lock()
		for name, paths := range seen {
			if name != tc.origin {
				t.Errorf("%s reached the %s origin: %v", tc.link, name, paths)
			}
		}
		if !slices.Contains(seen[tc.origin], tc.path) {
			t.Errorf("%s did not request %s from the %s origin; saw %v", tc.link, tc.path, tc.origin, seen)
		}
		mu.Unlock()
	}
}

// Without SMTP_HOST nothing is sent and verification is not required; with
// it, a bad port or sender address stops startup.
func TestMailSenderFollowsTheConfiguration(t *testing.T) {
	if s, err := mailSender(config.MailConfig{}); err != nil || s.Enabled() {
		t.Fatalf("no host should give the disabled sender, got %T %v", s, err)
	}
	if s, err := mailSender(config.MailConfig{SMTPHost: "smtp-relay.example.test", SMTPPort: 587, From: "JobPilot <jobs@example.test>"}); err != nil || !s.Enabled() {
		t.Fatalf("a configured relay should send, got %T %v", s, err)
	}
	for _, c := range []config.MailConfig{
		{SMTPHost: "smtp-relay.example.test", SMTPPort: -1, From: "jobs@example.test"},
		{SMTPHost: "smtp-relay.example.test", SMTPPort: 587, From: "not an address"},
	} {
		if _, err := mailSender(c); err == nil {
			t.Errorf("%+v should be refused", c)
		}
	}
}

// Google sign-in is off without a client id, refuses to start with a client
// id but no secret or redirect URL, and starts with all three, without calling
// Google.
func TestGoogleSignInConfiguration(t *testing.T) {
	ctx := context.Background()
	if o, err := googleSignIn(ctx, config.Config{JWTSecret: "s"}); o != nil || err != nil {
		t.Fatalf("unset: %v, %v; want off", o, err)
	}
	full := config.GoogleConfig{ClientID: "id", ClientSecret: "secret", RedirectURL: "https://api.example.test/api/auth/google/callback"}
	for name, change := range map[string]func(*config.GoogleConfig){
		"no secret":       func(g *config.GoogleConfig) { g.ClientSecret = "" },
		"no redirect URL": func(g *config.GoogleConfig) { g.RedirectURL = "" },
	} {
		g := full
		change(&g)
		if _, err := googleSignIn(ctx, config.Config{JWTSecret: "s", Google: g}); err == nil {
			t.Errorf("%s: the API would start", name)
		}
	}
	if o, err := googleSignIn(ctx, config.Config{JWTSecret: "s", Google: full}); o == nil || err != nil {
		t.Fatalf("full configuration: %v, %v", o, err)
	}
}

// The test binary is the API binary for the one thing main does before it
// reads configuration, and for a whole start when a test asks for one.
func TestMain(m *testing.M) {
	if cv.IsPDFWorker(os.Args) || os.Getenv("JOBPILOT_TEST_RUN_API") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// Started with open sign-up, no email and an admin address no account has,
// the API refuses to start instead of listening.
func TestStartupRefusesAFreeAdminAddressOnAnOpenServerAgainstPostgres(t *testing.T) {
	db := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if db == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated test database")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = []string{
		"JOBPILOT_TEST_RUN_API=1",
		"DATABASE_URL=" + db,
		"JWT_SECRET=startup-test-not-a-real-secret-0123456789",
		"REGISTRATION=open",
		"ADMIN_EMAILS=startup-free-" + time.Now().Format("20060102150405.000000") + "@example.test",
		"LLM_PROVIDER=none",
		"API_ADDR=127.0.0.1:0",
	}
	for _, v := range []string{"SYSTEMROOT", "PATH", "TEMP", "TMP", "HOME"} {
		if x, ok := os.LookupEnv(v); ok {
			cmd.Env = append(cmd.Env, v+"="+x)
		}
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("the API was still running after a minute instead of refusing: %s", out.String())
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(out.String(), "refusing to start") || strings.Contains(out.String(), "listening") {
		t.Fatalf("err %v, output %s", err, out.String())
	}
}

// Started as the PDF worker, with nothing in its environment, the binary
// reads a PDF from standard input and never gets to its configuration.
func TestBinaryIsThePDFWorkerBeforeItReadsConfiguration(t *testing.T) {
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >> >> >> /Contents 4 0 R >>",
		"<< /Length 49 >>\nstream\nBT /F1 10 Tf 72 700 Td (Invented Person) Tj ET\n\nendstream",
	}
	var document bytes.Buffer
	document.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, object := range objects {
		offsets = append(offsets, document.Len())
		fmt.Fprintf(&document, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := document.Len()
	document.WriteString("xref\n0 5\n0000000000 65535 f \n")
	for _, offset := range offsets {
		fmt.Fprintf(&document, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&document, "trailer\n<< /Size 5 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(input []byte) (string, string, int) {
		var out, problems bytes.Buffer
		cmd := exec.Command(exe, "read-pdf")
		cmd.Env = []string{}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), &out, &problems
		err := cmd.Run()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		return out.String(), problems.String(), cmd.ProcessState.ExitCode()
	}
	if text, problems, code := run(document.Bytes()); code != 0 || !strings.Contains(text, "Invented Person") {
		t.Fatalf("exit %d, text %q, problems %q", code, text, problems)
	}
	if text, problems, code := run([]byte("%PDF-1.4\nnot a PDF at all")); code != 3 || text != "" || !strings.Contains(problems, "could not be read") {
		t.Fatalf("exit %d, text %q, problems %q", code, text, problems)
	}
}

// Queued emails get their time even when the requests before them used all of theirs.
func TestDrainGivesEachStepItsOwnTime(t *testing.T) {
	var order []string
	drain(50*time.Millisecond,
		func(ctx context.Context) error {
			order = append(order, "requests")
			<-ctx.Done()
			return ctx.Err()
		},
		func(ctx context.Context) error {
			if _, bounded := ctx.Deadline(); !bounded || ctx.Err() != nil {
				t.Errorf("the second step got a used-up or endless time limit: %v", ctx.Err())
			}
			order = append(order, "emails")
			return nil
		})
	if !slices.Equal(order, []string{"requests", "emails"}) {
		t.Fatalf("the steps ran as %v", order)
	}
}
