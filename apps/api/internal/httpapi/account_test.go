package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
)

// exportServer serves s over a real connection, which a recorder cannot cut,
// and returns a function that downloads the export.
func exportServer(t *testing.T, s *Server, configure func(*http.Server)) func() (*http.Response, []byte, error) {
	t.Helper()
	s.Secret = "export-test"
	token, err := auth.Token("someone", "someone@example.test", s.Secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(s.Handler())
	if configure != nil {
		configure(server.Config)
	}
	server.Start()
	t.Cleanup(server.Close)
	return func() (*http.Response, []byte, error) {
		r, err := http.NewRequest("GET", server.URL+"/api/account/export", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		res, err := server.Client().Do(r)
		if err != nil {
			return nil, nil, err
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		return res, body, err
	}
}

// A download that fails half way must fail for the reader too: ending it
// normally would leave a cut file that looks whole.
func TestExportCutOffIsNotAWholeFile(t *testing.T) {
	get := exportServer(t, &Server{exportData: func(_ context.Context, _ string, w io.Writer) error {
		if _, err := io.WriteString(w, `{"data":{`); err != nil {
			return err
		}
		return errors.New("the database went away")
	}}, nil)
	if _, body, err := get(); err == nil {
		t.Fatalf("the reader got %q and no error", body)
	}
}

// The same once far more than any buffer has reached the reader.
func TestExportCutOffLateIsNotAWholeFile(t *testing.T) {
	const sent = 4 << 20
	get := exportServer(t, &Server{exportData: func(_ context.Context, _ string, w io.Writer) error {
		if _, err := io.WriteString(w, `{"data":{"cvs":["`+strings.Repeat("a", sent)); err != nil {
			return err
		}
		return errors.New("the database went away")
	}}, nil)
	res, body, err := get()
	if res == nil || res.StatusCode != 200 || len(body) < 1<<20 {
		t.Fatalf("the reader got %d bytes before the failure (%v), so this shows nothing", len(body), err)
	}
	if err == nil {
		t.Errorf("the reader got %d bytes and no error", len(body))
	}
}

func TestExportFailingBeforeItStartsIsAnError(t *testing.T) {
	get := exportServer(t, &Server{exportData: func(context.Context, string, io.Writer) error { return errors.New("the database is away") }}, nil)
	res, body, err := get()
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 500 || res.Header.Get("Content-Disposition") != "" || !json.Valid(body) || strings.Contains(string(body), "away") {
		t.Errorf("%d %q %s, want a plain 500", res.StatusCode, res.Header.Get("Content-Disposition"), body)
	}
}

// The server's limit on an ordinary answer does not cut a long download, and
// an account has one at a time.
func TestExportMayTakeLongButOnlyOneAtATime(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	get := exportServer(t, &Server{exportData: func(_ context.Context, _ string, w io.Writer) error {
		if _, err := io.WriteString(w, `{"data":`); err != nil {
			return err
		}
		close(started)
		<-finish
		_, err := io.WriteString(w, `{}}`)
		return err
	}}, func(c *http.Server) { c.WriteTimeout = 200 * time.Millisecond })
	type result struct {
		body []byte
		err  error
	}
	first := make(chan result, 1)
	go func() {
		_, body, err := get()
		first <- result{body, err}
	}()
	<-started
	res, body, err := get()
	if err != nil || res.StatusCode != 429 {
		t.Errorf("a second download meanwhile: %v %s, want 429", err, body)
	}
	time.Sleep(400 * time.Millisecond)
	close(finish)
	if got := <-first; got.err != nil || string(got.body) != `{"data":{}}` {
		t.Errorf("the long download came out as %q (%v)", got.body, got.err)
	}
}

// A download gives its place back however it ends: before it starts, half way,
// and when its reader leaves.
func TestEveryDownloadGivesItsPlaceBack(t *testing.T) {
	started := make(chan struct{})
	for name, ends := range map[string]func(context.Context, io.Writer) error{
		"fails before it starts": func(context.Context, io.Writer) error { return errors.New("the database is away") },
		"fails half way": func(_ context.Context, w io.Writer) error {
			_, _ = io.WriteString(w, `{"data":{`)
			return errors.New("the database went away")
		},
		"loses its reader": func(ctx context.Context, _ io.Writer) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			var downloads atomic.Int32
			s := &Server{Secret: "export-test", exportData: func(ctx context.Context, _ string, w io.Writer) error {
				if downloads.Add(1) == 1 {
					return ends(ctx, w)
				}
				_, err := io.WriteString(w, `{"data":{}}`)
				return err
			}}
			get := exportServer(t, s, nil)
			if name != "loses its reader" {
				if res, _, err := get(); err == nil && res.StatusCode != 500 {
					t.Errorf("the first download: %d, want a failure", res.StatusCode)
				}
			} else {
				token, err := auth.Token("someone", "someone@example.test", s.Secret, time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				ctx, leave := context.WithCancel(context.Background())
				defer leave()
				r := httptest.NewRequestWithContext(ctx, "GET", "/api/account/export", nil)
				r.Header.Set("Authorization", "Bearer "+token)
				done := make(chan struct{})
				go func() { defer close(done); s.Handler().ServeHTTP(httptest.NewRecorder(), r) }()
				select {
				case <-started:
				case <-done:
					t.Fatal("the download was answered before it started")
				case <-time.After(10 * time.Second):
					t.Fatal("the download did not start")
				}
				leave()
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Fatal("the download goes on after its reader left")
				}
			}
			// The reader can see the failure a moment before the place is given back.
			for try := 0; ; try++ {
				res, body, err := get()
				if err == nil && res.StatusCode == 200 && string(body) == `{"data":{}}` {
					return
				}
				if try == 50 {
					t.Fatalf("the next download: %v %s", err, body)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}
