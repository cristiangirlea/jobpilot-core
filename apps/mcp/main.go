// Command jobpilot-mcp serves the JobPilot REST API to an MCP host such as
// Claude Code over stdio, or with --http to every local session from one
// process over Streamable HTTP on loopback. It is a client of a running API;
// it holds no state and never touches the database directly.
//
// Configuration is environment only:
//
//	JOBPILOT_API_URL   API origin, default http://localhost:8080
//	JOBPILOT_TOKEN     agent token created in Settings (preferred), or a
//	                   short-lived token from /api/auth/login
//	JOBPILOT_TOKEN_FILE path to a file containing JOBPILOT_TOKEN
//	JOBPILOT_EMAIL     with JOBPILOT_PASSWORD: log in instead of, or to
//	JOBPILOT_PASSWORD  refresh, a token
//	JOBPILOT_PASSWORD_FILE path to a file containing JOBPILOT_PASSWORD
//	JOBPILOT_CV_DIR    the one folder upload_cv may read a CV from, as an
//	                   absolute path; unset, upload_cv refuses
//
// With --http ADDR --http-token-file FILE it listens on a loopback address
// and answers only requests that send "Authorization: Bearer <token>".
//
// stdout carries the protocol, so every log line goes to stderr.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"jobpilot/core/mcp/internal/jobpilot"
)

var version = "dev"

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	args, err := parseArgs(os.Args[1:])
	switch {
	case err != nil:
		fmt.Fprintln(os.Stderr, "jobpilot-mcp:", err)
		usage()
		os.Exit(2)
	case args.help:
		usage()
		return
	case args.version:
		fmt.Fprintln(os.Stderr, "jobpilot-mcp", version)
		return
	}
	// The listener and its token are checked before anything else: a server
	// that cannot listen safely must not start at all.
	var (
		listener  net.Listener
		httpToken string
	)
	if args.httpAddr != "" {
		if httpToken, err = readHTTPToken(args.tokenFile); err == nil {
			listener, err = listenLoopback(args.httpAddr)
		}
		if err != nil {
			logger.Error("cannot serve over HTTP", "error", err)
			os.Exit(1)
		}
	}
	token, tokenErr := secret("JOBPILOT_TOKEN", "")
	password, passwordErr := secret("JOBPILOT_PASSWORD", "")
	client, err := jobpilot.NewClient(jobpilot.Options{
		BaseURL:  env("JOBPILOT_API_URL", "http://localhost:8080"),
		Token:    token,
		Email:    os.Getenv("JOBPILOT_EMAIL"),
		Password: password,
		CVDir:    os.Getenv("JOBPILOT_CV_DIR"),
	})
	if secretErr := errors.Join(tokenErr, passwordErr); secretErr != nil {
		err = secretErr
	}
	if err != nil {
		// Start anyway. Exiting here would show the host only a closed
		// connection; starting lets every tool say what is wrong and how to
		// fix it, where the user will actually see it.
		logger.Warn("not configured; every tool will explain how to fix it", "error", err)
		client = jobpilot.Unconfigured(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	contract := "unknown"
	var health jobpilot.Health
	if client.Configured() {
		// A failed check is a warning, not an exit: the API may simply not
		// be up yet, and every tool reports a clear error until it is.
		checkCtx, cancelCheck := context.WithTimeout(ctx, 5*time.Second)
		health, err = client.CheckContract(checkCtx)
		cancelCheck()
	}
	switch {
	case !client.Configured():
	case err != nil:
		logger.Warn("API not reachable at startup; tools will fail until it is", "api", client.BaseURL(), "error", err)
	case client.PredatesContract():
		contract = fmt.Sprint(health.Contract)
		logger.Warn("API is older than this server can work with safely; status-only application updates are refused so notes are not erased", "api_contract", contract)
	default:
		contract = fmt.Sprint(health.Contract)
	}
	server := jobpilot.NewServer(client, version, logger)
	if listener != nil {
		logger.Info("JobPilot MCP server ready", "api", client.BaseURL(), "api_contract", contract, "transport", "http", "url", "http://"+listener.Addr().String()+httpPath)
		if err = serveHTTP(ctx, server, listener, httpToken, logger); err != nil {
			logger.Error("server stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	logger.Info("JobPilot MCP server ready", "api", client.BaseURL(), "api_contract", contract, "transport", "stdio")
	// An interrupt cancels ctx and Run returns its error; that is a clean
	// shutdown, not a failure.
	if err = server.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `Usage: jobpilot-mcp [--http HOST:PORT --http-token-file FILE]

Serves JobPilot to an MCP host over stdio, or with --http to every local
session from one process over Streamable HTTP at http://HOST:PORT/mcp.
  --http HOST:PORT        a loopback address (127.0.0.1, ::1 or localhost)
  --http-token-file FILE  one line of at least 32 visible ASCII characters;
                          every request must send "Authorization: Bearer" it
Environment:
  JOBPILOT_API_URL   API origin (default http://localhost:8080)
  JOBPILOT_TOKEN     agent token from Settings (preferred), or a login token
  JOBPILOT_TOKEN_FILE path to a file containing JOBPILOT_TOKEN
  JOBPILOT_EMAIL     with JOBPILOT_PASSWORD, logs in and refreshes the token
  JOBPILOT_PASSWORD  prefer a token: the host stores -e values in plaintext
  JOBPILOT_PASSWORD_FILE path to a file containing JOBPILOT_PASSWORD
  JOBPILOT_CV_DIR    the absolute path of the one folder upload_cv may read a
                     .pdf or .docx from; unset (the default), upload_cv refuses

Register with Claude Code:
  claude mcp add --scope user jobpilot -e JOBPILOT_TOKEN=<token> -- <path to jobpilot-mcp>
or, with --http running:
  claude mcp add --transport http jobpilot http://127.0.0.1:PORT/mcp --header "Authorization: Bearer <http token>"
`)
}

type cliArgs struct {
	help, version       bool
	httpAddr, tokenFile string
}

// parseArgs refuses anything it does not know, so a misspelt --http never
// falls back to stdio unnoticed.
func parseArgs(argv []string) (cliArgs, error) {
	var a cliArgs
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "-h", "--help", "help":
			a.help = true
			continue
		case "--version", "version":
			a.version = true
			continue
		case "--http", "--http-token-file":
		default:
			return a, fmt.Errorf("unknown argument %q", arg)
		}
		if !hasValue {
			if i+1 >= len(argv) {
				return a, fmt.Errorf("%s needs a value", name)
			}
			i++
			value = argv[i]
		}
		if value == "" {
			return a, fmt.Errorf("%s needs a value", name)
		}
		if name == "--http" {
			a.httpAddr = value
		} else {
			a.tokenFile = value
		}
	}
	if a.httpAddr != "" && a.tokenFile == "" {
		return a, errors.New("--http needs --http-token-file")
	}
	if a.tokenFile != "" && a.httpAddr == "" {
		return a, errors.New("--http-token-file is used only with --http")
	}
	return a, nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// secret reads name, or the file named by name_FILE, as Docker and Kubernetes mount secrets.
func secret(name, fallback string) (string, error) {
	value, path := os.Getenv(name), os.Getenv(name+"_FILE")
	if value != "" && path != "" {
		return "", fmt.Errorf("set %s or %s_FILE, not both (%s_FILE path %q)", name, name, name, path)
	}
	if path == "" {
		return env(name, fallback), nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("%s_FILE path %q: %w", name, path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s_FILE path %q: must be a regular file", name, path)
	}
	if info.Size() > 64*1024 {
		return "", fmt.Errorf("%s_FILE path %q: exceeds 64 KiB", name, path)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("%s_FILE path %q: %w", name, path, err)
	}
	defer file.Close()
	// Bounded so a file that grows after the Stat cannot be read without limit.
	raw, err := io.ReadAll(io.LimitReader(file, 64*1024+1))
	if err != nil {
		return "", fmt.Errorf("%s_FILE path %q: %w", name, path, err)
	}
	if len(raw) > 64*1024 {
		return "", fmt.Errorf("%s_FILE path %q: exceeds 64 KiB", name, path)
	}
	value = string(raw)
	if strings.HasSuffix(value, "\r\n") {
		value = strings.TrimSuffix(value, "\r\n")
	} else {
		value = strings.TrimSuffix(value, "\n")
	}
	if value == "" {
		return "", fmt.Errorf("%s_FILE path %q: empty secret", name, path)
	}
	return value, nil
}
