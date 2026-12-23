package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/config"
	"jobpilot/core/api/internal/models"
)

// A new link retires the earlier ones, so one that cannot be sent must not be made.
func TestResendThatCannotBeSentKeepsTheLinkPostgres(t *testing.T) {
	setup := func(t *testing.T) (s *Server, sent *fakeMail, resend func() *httptest.ResponseRecorder, verify func(), u models.User) {
		sent = newFakeMail()
		s = &Server{Store: accountsStore(t), Secret: "resend-test-secret", TokenTTL: time.Hour, Registration: config.RegistrationOpen, FrontendURL: "https://jobs.example.test", Mailer: sent}
		h, email := s.Handler(), "resend-"+time.Now().Format("20060102150405.000000")+"@example.test"
		session := unverifiedAccount(t, s, email, "resend-password")
		resend = func() *httptest.ResponseRecorder {
			return call(t, h, "POST", "/api/account/verification", session, "")
		}
		if w := resend(); w.Code != 202 {
			t.Fatalf("the first link = %d %s", w.Code, w.Body)
		}
		_, link := sent.next(t, email)
		verify = func() {
			t.Helper()
			sent.none(t)
			if w := call(t, h, "POST", "/api/auth/verify-email", "", `{"token":"`+link+`"}`); w.Code != 200 {
				t.Fatalf("the earlier link = %d %s, want it to work", w.Code, w.Body)
			}
		}
		u.Email = email
		if err := s.Store.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE email=$1`, email).Scan(&u.ID); err != nil {
			t.Fatal(err)
		}
		return s, sent, resend, verify, u
	}
	refused := func(t *testing.T, resend func() *httptest.ResponseRecorder) {
		t.Helper()
		if w := resend(); w.Code != 503 || errorText(t, w) != emailBusy || strings.Contains(emailBusy, "minute") {
			t.Fatalf("a resend that cannot be queued = %d %s, want 503", w.Code, w.Body)
		}
	}

	t.Run("queue full", func(t *testing.T) {
		s, _, resend, verify, _ := setup(t)
		started, release := make(chan struct{}, mailWorkers), make(chan struct{})
		for range mailWorkers {
			s.enqueue(func(context.Context) { started <- struct{}{}; <-release })
		}
		for range mailWorkers {
			<-started
		}
		for range mailQueue {
			if !s.enqueue(func(context.Context) {}) {
				t.Fatal("the queue filled up early")
			}
		}
		// A refused resend counts as one of the three an hour, so the answer names no time.
		refused(t, resend)
		refused(t, resend)
		if w := resend(); w.Code != 429 || w.Header().Get("Retry-After") == "" {
			t.Fatalf("a fourth resend = %d %s, Retry-After %q", w.Code, w.Body, w.Header().Get("Retry-After"))
		}
		close(release)
		workersGone(t, s)
		verify()
	})
	t.Run("stopping", func(t *testing.T) {
		s, _, resend, verify, _ := setup(t)
		if err := s.StopMail(context.Background()); err != nil {
			t.Fatal(err)
		}
		refused(t, resend)
		verify()
	})
	t.Run("link not stored", func(t *testing.T) {
		s, sent, _, verify, u := setup(t)
		ended, cancel := context.WithCancel(context.Background())
		cancel()
		s.sendVerification(ended, u)
		verify()
		s.sendVerification(context.Background(), u) // the same call does send when it can store
		sent.next(t, u.Email)
	})
}
