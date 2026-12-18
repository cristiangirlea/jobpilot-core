package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/auth/oidctest"
	"jobpilot/core/api/internal/config"
	"jobpilot/core/api/internal/models"
	"jobpilot/core/api/internal/store"
)

// readyEntry queues an application ready to approve, as compose stores it.
func readyEntry(t *testing.T, st *store.Store, userID, name string) models.OutboxEntry {
	t.Helper()
	ctx := context.Background()
	key := "verified-" + name + "-" + userID
	job, err := st.CreateDiscoveredJob(ctx, userID, "", "", "", "", key, models.JobInput{Title: "Engineer", Company: "Verified " + userID, ApplyURL: "https://example.test/" + key})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.SaveJobMatch(ctx, userID, job.ID, models.Evaluation{Score: 70, RejectionReasons: []string{}}, ""); err != nil {
		t.Fatal(err)
	}
	doc, err := st.SaveCV(ctx, userID, models.CVDocument{Kind: "base", Filename: "cv.pdf", Format: "pdf", Fingerprint: key, Approved: true}, []byte("synthetic"))
	if err != nil {
		t.Fatal(err)
	}
	entry, err := st.SaveOutboxEntry(ctx, userID, models.OutboxEntry{JobID: job.ID, Status: models.OutboxReady, Channel: models.ChannelATSForm, CVDocumentID: doc.ID})
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

// An application prepared while the server sent no email waits for a verified
// address once it does: approving it answers 403 and changes nothing.
func TestApprovingNeedsAVerifiedAddressPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	run := time.Now().Format("20060102150405.000000")
	sent := newFakeMail()
	s := &Server{Store: st, Secret: "approve-verified-secret", TokenTTL: time.Hour, Registration: config.RegistrationOpen, FrontendURL: "https://jobs.example.test", Mailer: sent}
	noMail := &Server{Store: st, Secret: s.Secret, TokenTTL: s.TokenTTL, Registration: config.RegistrationOpen}
	h := s.Handler()
	email := "approve-verified-" + run + "@example.test"
	session := unverifiedAccount(t, s, email, "verify-password")
	user := mustUserID(t, st, email)
	entry, before := readyEntry(t, st, user, "held"), readyEntry(t, st, user, "before")

	if w := call(t, noMail.Handler(), "POST", "/api/outbox/"+before.ID+"/approve", session, `{"version":1}`); w.Code != 200 {
		t.Fatalf("without email nothing is held back: %d %s", w.Code, w.Body)
	}
	for range 2 {
		if w := call(t, h, "POST", "/api/outbox/"+entry.ID+"/approve", session, `{"version":1}`); w.Code != 403 || errorText(t, w) != needsVerifiedEmail {
			t.Fatalf("an unverified account approved an application: %d %s", w.Code, w.Body)
		}
	}
	if got, err := st.OutboxEntry(ctx, user, entry.ID); err != nil || got.Status != models.OutboxReady || got.ApprovedAt != nil {
		t.Fatalf("a refused approval must change nothing, got %+v, %v", got, err)
	}
	// Taking an approval back is always allowed.
	if w := call(t, h, "POST", "/api/outbox/"+before.ID+"/cancel", session, ""); w.Code != 200 {
		t.Fatalf("cancelling needs no verified address: %d %s", w.Code, w.Body)
	}

	if w := call(t, h, "POST", "/api/account/verification", session, ``); w.Code != 202 {
		t.Fatalf("a new link = %d %s", w.Code, w.Body)
	}
	_, link := sent.next(t, email)
	if w := call(t, h, "POST", "/api/auth/verify-email", "", `{"token":"`+link+`"}`); w.Code != 200 {
		t.Fatalf("verify = %d %s", w.Code, w.Body)
	}
	_, other := profileUser(t, st, "approve-verified-other", s.Secret)
	if w := call(t, noMail.Handler(), "POST", "/api/outbox/"+entry.ID+"/approve", other, `{"version":1}`); w.Code != 404 {
		t.Fatalf("another account's entry = %d, want 404", w.Code)
	}
	if w := call(t, h, "POST", "/api/outbox/"+entry.ID+"/approve", session, `{"version":1}`); w.Code != 200 {
		t.Fatalf("a verified account approves: %d %s", w.Code, w.Body)
	}
}

// Google and email together: an account Google creates is verified, linking
// Google leaves an account as verified as it was, and a password set through a
// reset link leaves the Google sign-in working.
func TestGoogleAccountsAndVerificationPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	run := time.Now().Format("20060102150405.000000")
	p := oidctest.New(t)
	sent := newFakeMail()
	s := googleTestServer(t, p, st, true)
	s.Mailer = sent
	h := s.Handler()
	noMail := googleServer(t, p, st, true)

	flow := func(h http.Handler, startPath, subject, email string) *httptest.ResponseRecorder {
		t.Helper()
		start := get(h, startPath)
		loc, _ := url.Parse(start.Header().Get("Location"))
		q := loc.Query()
		p.Expect(q.Get("code_challenge"), map[string]any{"iss": p.URL, "aud": googleClient, "sub": subject, "email": email, "email_verified": true, "nonce": q.Get("nonce"), "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()})
		return get(h, "/api/auth/google/callback?code="+oidctest.Code+"&state="+url.QueryEscape(q.Get("state")), start.Result().Cookies()...)
	}
	exchange := func(h http.Handler, route, bearer string, back *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		t.Helper()
		loc, _ := url.Parse(back.Header().Get("Location"))
		if loc.Query().Get("code") == "" {
			t.Fatalf("Google callback went to %q", loc)
		}
		return post(h, route, `{"code":"`+loc.Query().Get("code")+`"}`, bearer, cookieNamed(back, "jobpilot_oidc_bind"))
	}
	signIn := func(subject, email string) string {
		t.Helper()
		w := exchange(h, "/api/auth/google/exchange", "", flow(h, "/api/auth/google/start", subject, email))
		var body struct{ Token string }
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 200 || body.Token == "" {
			t.Fatalf("Google sign-in = %d %s", w.Code, w.Body)
		}
		return body.Token
	}
	approve := func(session, entry string) int {
		t.Helper()
		return call(t, h, "POST", "/api/outbox/"+entry+"/approve", session, `{"version":1}`).Code
	}

	created := "google-made-" + run + "@example.test"
	session := signIn("made-"+run, created)
	user := mustUserID(t, st, created)
	if code := approve(session, readyEntry(t, st, user, "google").ID); code != 200 {
		t.Fatalf("an account Google created is verified, approving = %d", code)
	}

	// Linked while the server sent no email, to a Google account with another
	// verified address: that says nothing about this account's own.
	email := "google-linked-" + run + "@example.test"
	linked := unverifiedAccount(t, s, email, "verify-password")
	back := flow(noMail, "/api/auth/google/start?link=1", "linked-"+run, "elsewhere-"+run+"@example.test")
	if w := exchange(noMail, "/api/auth/google/link", linked, back); w.Code != 200 {
		t.Fatalf("link = %d %s", w.Code, w.Body)
	}
	linkedID := mustUserID(t, st, email)
	entry := readyEntry(t, st, linkedID, "linked")
	for _, session := range []string{linked, signIn("linked-"+run, "elsewhere-"+run+"@example.test")} {
		if code := approve(session, entry.ID); code != 403 {
			t.Fatalf("linking Google must not verify the account, approving = %d", code)
		}
	}
	if err := st.DB.QueryRow(ctx, `UPDATE users SET email_verified_at=now() WHERE id=$1 RETURNING id`, linkedID).Scan(&linkedID); err != nil {
		t.Fatal(err)
	}
	if code := approve(signIn("linked-"+run, "elsewhere-"+run+"@example.test"), entry.ID); code != 200 {
		t.Fatalf("a verified linked account approves, got %d", code)
	}

	// A Google-only account sets its first password through a reset link.
	if w := call(t, h, "POST", "/api/auth/password-reset", "", `{"email":"`+created+`"}`); w.Code != 202 {
		t.Fatalf("reset = %d", w.Code)
	}
	_, reset := sent.next(t, created)
	if w := call(t, h, "POST", "/api/auth/password-reset/confirm", "", `{"token":"`+reset+`","password":"first-password"}`); w.Code != 200 {
		t.Fatalf("first password = %d %s", w.Code, w.Body)
	}
	for how, session := range map[string]string{"password": loginToken(t, h, created, "first-password"), "Google": signIn("made-"+run, created)} {
		if id, err := auth.Parse(session, googleSecret); err != nil || id != user {
			t.Fatalf("signing in with %s reaches %q (%v), want %s", how, id, err, user)
		}
	}
}
