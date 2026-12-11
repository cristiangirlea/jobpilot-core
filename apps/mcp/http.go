package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// httpPath is the one path the HTTP transport answers on.
const httpPath = "/mcp"

// httpSessionIdle ends a session no request has used for this long.
var httpSessionIdle = 24 * time.Hour

// readHTTPToken takes the file's one line; a trailing line break is allowed, inner space is not.
func readHTTPToken(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("--http-token-file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("--http-token-file %q: must be a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("--http-token-file: %w", err)
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return "", fmt.Errorf("--http-token-file: %w", err)
	}
	token := strings.TrimRight(string(raw), "\r\n")
	if len(token) < 32 || len(token) > 4096 || strings.IndexFunc(token, func(r rune) bool { return r <= ' ' || r > '~' }) >= 0 {
		return "", fmt.Errorf("--http-token-file %q must hold one token of 32 to 4096 visible ASCII characters", path)
	}
	return token, nil
}

// listenLoopback refuses any address another machine could reach; localhost binds 127.0.0.1, never a resolved name.
func listenLoopback(addr string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("--http %s: want HOST:PORT", addr)
	}
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || ip.Zone() != "" || !ip.Unmap().IsLoopback() {
		return nil, fmt.Errorf("--http %s: jobpilot-mcp serves loopback only (127.0.0.1, ::1 or localhost)", addr)
	}
	return net.Listen("tcp", net.JoinHostPort(ip.Unmap().String(), port))
}

// isLoopbackHost reports whether a host, with or without a port, names this machine's loopback.
// "localhost" matches as written, as the SDK's own rebinding check does.
func isLoopbackHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback()
}

// httpHandler serves server over Streamable HTTP to loopback callers that present the token.
func httpHandler(server *mcp.Server, token string) http.Handler {
	want := []byte("Bearer " + token)
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		SessionTimeout: httpSessionIdle,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != httpPath {
			http.NotFound(w, r)
			return
		}
		// A web page whose own name resolves to 127.0.0.1 must not reach the tools.
		if !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Host == "" || !isLoopbackHost(u.Host) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mcpHandler.ServeHTTP(w, r)
	})
}

// serveHTTP runs until ctx ends, then gives open requests a few seconds before closing them.
func serveHTTP(ctx context.Context, server *mcp.Server, ln net.Listener, token string, logger *slog.Logger) error {
	srv := &http.Server{
		Handler:           httpHandler(server, token),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		_ = srv.Close()
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
