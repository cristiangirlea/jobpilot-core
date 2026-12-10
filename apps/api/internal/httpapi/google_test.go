package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/auth/oidctest"
	"jobpilot/core/api/internal/config"
	database "jobpilot/core/api/internal/db"
	"jobpilot/core/api/internal/ratelimit"
	"jobpilot/core/api/internal/store"
)

const (
	googleClient   = "jobpilot-test-client"
	googleSecret   = "google-test-secret"
	googleFrontend = "http://web.example.test"
)

// googleServer runs with open registration unless one is given, so signup
// alone decides whether Google may create accounts.
func googleServer(t *testing.T, p *oidctest.Provider, st *store.Store, signup bool, registration ...string) http.Handler {
	t.Helper()
	return googleTestServer(t, p, st, signup, registration...).Handler()
}

func googleTestServer(t *testing.T, p *oidctest.Provider, st *store.Store, signup bool, registration ...string) *Server {
	t.Helper()
	o, err := auth.NewOIDC(context.Background(), auth.OIDCConfig{
		Provider:  "google",
		Endpoints: auth.OIDCEndpoints{Issuer: p.URL, AuthURL: p.URL + "/auth", TokenURL: p.URL + "/token", JWKSURL: p.URL + "/jwks"},
		ClientID:  googleClient, ClientSecret: "s", RedirectURL: "http://api.example.test/api/auth/google/callback", Secret: googleSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	mode := config.RegistrationOpen
	if len(registration) > 0 {
		mode = registration[0]
	}
	return &Server{Store: st, Google: o, GoogleSignup: signup, Registration: mode, Secret: googleSecret, TokenTTL: time.Hour, FrontendURL: googleFrontend, limits: newAuthLimits()}
}

const googleRateLimited = googleFrontend + "/login?error=google_rate_limited"

// Starting a Google sign-in is limited per client address, and past the
// limit the browser goes back to the login page without reaching Google.
func TestGoogleStartIsRateLimited(t *testing.T) {
	p := oidctest.New(t)
	s := googleTestServer(t, p, nil, false)
	s.limits.googleStartIP = ratelimit.New(2, time.Hour)
	h := s.Handler()
	for i := range 2 {
		if rec := get(h, "/api/auth/google/start"); rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), p.URL+"/auth?") {
			t.Fatalf("start %d = %d to %q", i+1, rec.Code, rec.Header().Get("Location"))
		}
	}
	rec := get(h, "/api/auth/google/start")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != googleRateLimited {
		t.Fatalf("start past the limit = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("a refused start set the flow cookie")
	}
	other := httptest.NewRequest("GET", "/api/auth/google/start", nil)
	other.RemoteAddr = "198.51.100.7:4000"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, other)
	if !strings.HasPrefix(w.Header().Get("Location"), p.URL+"/auth?") {
		t.Fatalf("another address was refused too: %q", w.Header().Get("Location"))
	}
}

// The callback is limited per client address before it exchanges the code
// with Google, whether or not the flow is genuine.
func TestGoogleCallbackIsRateLimitedBeforeTheExchange(t *testing.T) {
	p := oidctest.New(t)
	s := googleTestServer(t, p, nil, false)
	s.limits.googleCallbackIP = ratelimit.New(1, time.Hour)
	h := s.Handler()
	forged := get(h, "/api/auth/google/start")
	if rec := get(h, "/api/auth/google/callback?code="+oidctest.Code+"&state=forged", forged.Result().Cookies()...); rec.Header().Get("Location") != googleFrontend+"/login?error=google" {
		t.Fatalf("first callback = %q", rec.Header().Get("Location"))
	}
	start := get(h, "/api/auth/google/start")
	loc, _ := url.Parse(start.Header().Get("Location"))
	q := loc.Query()
	p.Expect(q.Get("code_challenge"), map[string]any{"iss": p.URL, "aud": googleClient, "sub": "sub-limited", "email": "limited@example.test", "email_verified": true, "nonce": q.Get("nonce"), "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()})
	rec := get(h, "/api/auth/google/callback?code="+oidctest.Code+"&state="+url.QueryEscape(q.Get("state")), start.Result().Cookies()...)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != googleRateLimited {
		t.Fatalf("callback past the limit = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if p.Exchanges() != 0 {
		t.Fatalf("the code was exchanged with Google past the limit (%d exchanges)", p.Exchanges())
	}
}

func get(h http.Handler, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// With Google unset, which is how CI and a default install run, the login
// page is told there is no Google button and the Google routes answer 404.
func TestGoogleSignInIsOffWhenUnconfigured(t *testing.T) {
	h := (&Server{FrontendURL: googleFrontend}).Handler()
	rec := get(h, "/api/auth/providers")
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"google":false}` {
		t.Fatalf("providers = %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/api/auth/google/start", "/api/auth/google/callback?code=x&state=y"} {
		if rec := get(h, path); rec.Code != 404 {
			t.Errorf("%s answered %d with Google off", path, rec.Code)
		}
	}
}

func TestGoogleCallbackWithAForgedStateGoesBackToLogin(t *testing.T) {
	p := oidctest.New(t)
	h := googleServer(t, p, nil, false)
	if rec := get(h, "/api/auth/providers"); strings.TrimSpace(rec.Body.String()) != `{"google":true}` {
		t.Fatalf("providers = %s", rec.Body)
	}
	start := get(h, "/api/auth/google/start")
	rec := get(h, "/api/auth/google/callback?code="+oidctest.Code+"&state=forged", start.Result().Cookies()...)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != googleFrontend+"/login?error=google" {
		t.Fatalf("callback = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if p.Exchanges() != 0 {
		t.Fatal("the code was exchanged for a forged state")
	}
}

func TestGoogleExchangeRefusesAnUnknownCode(t *testing.T) {
	h := (&Server{FrontendURL: googleFrontend}).Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/api/auth/google/exchange", strings.NewReader(`{"code":"made-up"}`)))
	if rec.Code != 401 {
		t.Fatalf("exchange = %d %s", rec.Code, rec.Body)
	}
}

// Only the two routes that read the binding cookie answer credentialed
// cross-origin requests.
func TestOnlyHandoffRoutesAllowCredentials(t *testing.T) {
	h := (&Server{FrontendURL: googleFrontend}).Handler()
	for path, want := range map[string]string{"/api/auth/google/exchange": "true", "/api/auth/google/link": "true", "/api/auth/login": "", "/api/profile": ""} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("OPTIONS", path, nil))
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != want {
			t.Errorf("%s: Allow-Credentials = %q, want %q", path, got, want)
		}
	}
}

func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name && c.MaxAge > 0 {
			return c
		}
	}
	return nil
}

func post(h http.Handler, path, body, bearer string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	for _, c := range cookies {
		if c != nil {
			r.AddCookie(c)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// The whole flow on a migrated database, through the fake provider:
//   - an account registered with a password is not joined by a Google
//     sign-in with its email (someone else may have registered it);
//   - its owner links Google from the signed-in account, and then signs in
//     with Google;
//   - a handoff code works only in the browser that finished the flow, so a
//     code sent to someone else cannot sign them into the sender's account;
//   - the code works once and the token reads that user's own profile;
//   - someone with no account is sent back to login while sign-up is off.
func TestGoogleSignInAgainstPostgres(t *testing.T) {
	dbURL := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)
	run := time.Now().Format("20060102150405.000000")
	email := "google-" + run + "@example.test"
	user, err := st.CreateUser(ctx, email, "not a real hash")
	if err != nil {
		t.Fatal(err)
	}
	p := oidctest.New(t)
	h := googleServer(t, p, st, false)

	// flow runs the browser through the provider and back, and returns the
	// callback's response.
	flow := func(startPath, subject, email string) *httptest.ResponseRecorder {
		t.Helper()
		start := get(h, startPath)
		loc, _ := url.Parse(start.Header().Get("Location"))
		q := loc.Query()
		p.Expect(q.Get("code_challenge"), map[string]any{"iss": p.URL, "aud": googleClient, "sub": subject, "email": email, "email_verified": true, "nonce": q.Get("nonce"), "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()})
		return get(h, "/api/auth/google/callback?code="+oidctest.Code+"&state="+url.QueryEscape(q.Get("state")), start.Result().Cookies()...)
	}
	codeOf := func(rec *httptest.ResponseRecorder, wantPrefix string) string {
		t.Helper()
		loc, _ := url.Parse(rec.Header().Get("Location"))
		if rec.Code != http.StatusFound || !strings.HasPrefix(loc.String(), wantPrefix) || loc.Query().Get("code") == "" {
			t.Fatalf("callback = %d to %q, want %s...", rec.Code, loc, wantPrefix)
		}
		if strings.Contains(loc.String(), "token") || strings.Contains(loc.String(), "@") {
			t.Fatalf("the redirect carries a token or an email: %q", loc)
		}
		return loc.Query().Get("code")
	}

	if rec := flow("/api/auth/google/start", "sub-"+run, email); rec.Header().Get("Location") != googleFrontend+"/login?error=google_link" {
		t.Fatalf("a Google sign-in joined an existing account by email: %q", rec.Header().Get("Location"))
	}

	session, _ := auth.Token(user.ID, user.Email, googleSecret, time.Hour)
	link := flow("/api/auth/google/start?link=1", "sub-"+run, email)
	linkCode := codeOf(link, googleFrontend+"/login/google?")
	if !strings.Contains(link.Header().Get("Location"), "link=1") {
		t.Fatalf("a link flow came back as a sign-in: %q", link.Header().Get("Location"))
	}
	if rec := post(h, "/api/auth/google/link", `{"code":"`+linkCode+`"}`, session); rec.Code != 401 {
		t.Fatalf("a link code worked without its binding cookie: %d", rec.Code)
	}
	if rec := post(h, "/api/auth/google/link", `{"code":"`+linkCode+`"}`, "", cookieNamed(link, "jobpilot_oidc_bind")); rec.Code != 401 {
		t.Fatalf("linking without a session = %d", rec.Code)
	}
	if rec := post(h, "/api/auth/google/link", `{"code":"`+linkCode+`"}`, session, cookieNamed(link, "jobpilot_oidc_bind")); rec.Code != 200 {
		t.Fatalf("linking from the signed-in account = %d %s", rec.Code, rec.Body)
	}

	signIn := flow("/api/auth/google/start", "sub-"+run, email)
	code := codeOf(signIn, googleFrontend+"/login/google?code=")
	if rec := post(h, "/api/auth/google/exchange", `{"code":"`+code+`"}`, ""); rec.Code != 401 {
		t.Fatalf("a code was exchanged in a browser without its binding (login CSRF): %d", rec.Code)
	}
	first := post(h, "/api/auth/google/exchange", `{"code":"`+code+`"}`, "", cookieNamed(signIn, "jobpilot_oidc_bind"))
	var body struct{ Token string }
	if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &body) != nil || body.Token == "" {
		t.Fatalf("exchange in the right browser = %d %s", first.Code, first.Body)
	}
	if id, err := auth.Parse(body.Token, googleSecret); err != nil || id != user.ID {
		t.Fatalf("the token is for %q (%v), want %s", id, err, user.ID)
	}
	if again := post(h, "/api/auth/google/exchange", `{"code":"`+code+`"}`, "", cookieNamed(signIn, "jobpilot_oidc_bind")); again.Code != 401 {
		t.Fatalf("a code was exchanged twice: %d", again.Code)
	}
	r := httptest.NewRequest("GET", "/api/profile", nil)
	r.Header.Set("Authorization", "Bearer "+body.Token)
	profile := httptest.NewRecorder()
	h.ServeHTTP(profile, r)
	if profile.Code != 200 || !strings.Contains(profile.Body.String(), email) {
		t.Fatalf("profile with the Google session = %d %s", profile.Code, profile.Body)
	}

	// A password reset ends the Google session like any other, and the next
	// Google sign-in gets a session of the account's new generation.
	reset, err := st.CreateEmailToken(ctx, user.ID, store.PurposeReset, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ResetPassword(ctx, reset, "not a real hash either"); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest("GET", "/api/profile", nil)
	r.Header.Set("Authorization", "Bearer "+body.Token)
	ended := httptest.NewRecorder()
	h.ServeHTTP(ended, r)
	if ended.Code != 401 {
		t.Fatalf("a Google session from before a password reset = %d", ended.Code)
	}
	afterReset := flow("/api/auth/google/start", "sub-"+run, email)
	renewed := post(h, "/api/auth/google/exchange", `{"code":"`+codeOf(afterReset, googleFrontend+"/login/google?code=")+`"}`, "", cookieNamed(afterReset, "jobpilot_oidc_bind"))
	if renewed.Code != 200 || json.Unmarshal(renewed.Body.Bytes(), &body) != nil {
		t.Fatalf("Google sign-in after a reset = %d %s", renewed.Code, renewed.Body)
	}
	r = httptest.NewRequest("GET", "/api/profile", nil)
	r.Header.Set("Authorization", "Bearer "+body.Token)
	profile = httptest.NewRecorder()
	h.ServeHTTP(profile, r)
	if profile.Code != 200 {
		t.Fatalf("a Google session signed in after a password reset = %d %s", profile.Code, profile.Body)
	}

	stranger := flow("/api/auth/google/start", "sub-stranger-"+run, "stranger-"+run+"@example.test")
	if stranger.Header().Get("Location") != googleFrontend+"/login?error=google_no_account" {
		t.Fatalf("someone without an account was sent to %q", stranger.Header().Get("Location"))
	}

	// With sign-up on, the same stranger gets a new account of their own,
	// while an existing account's email still needs linking.
	h = googleServer(t, p, st, true)
	if rec := flow("/api/auth/google/start", "sub-other-"+run, email); rec.Header().Get("Location") != googleFrontend+"/login?error=google_link" {
		t.Fatalf("sign-up on joined an existing account by email: %q", rec.Header().Get("Location"))
	}
	joined := flow("/api/auth/google/start", "sub-stranger-"+run, "stranger-"+run+"@example.test")
	created := post(h, "/api/auth/google/exchange", `{"code":"`+codeOf(joined, googleFrontend+"/login/google?code=")+`"}`, "", cookieNamed(joined, "jobpilot_oidc_bind"))
	if created.Code != 200 || json.Unmarshal(created.Body.Bytes(), &body) != nil {
		t.Fatalf("sign-up exchange = %d %s", created.Code, created.Body)
	}
	if id, err := auth.Parse(body.Token, googleSecret); err != nil || id == "" || id == user.ID {
		t.Fatalf("sign-up token is for %q (%v)", id, err)
	}

	// Google sign-up goes through the same gate as the sign-up form: with
	// invite-only or closed registration it creates nobody, even with
	// GOOGLE_ALLOW_SIGNUP on, while linked accounts still sign in.
	for _, mode := range []string{config.RegistrationInvite, config.RegistrationClosed} {
		h = googleServer(t, p, st, true, mode)
		refused := flow("/api/auth/google/start", "sub-uninvited-"+mode+"-"+run, "uninvited-"+mode+"-"+run+"@example.test")
		if refused.Header().Get("Location") != googleFrontend+"/login?error=google_no_account" {
			t.Fatalf("REGISTRATION=%s: Google created an account past the gate: %q", mode, refused.Header().Get("Location"))
		}
		codeOf(flow("/api/auth/google/start", "sub-"+run, email), googleFrontend+"/login/google?code=")
	}
}

// An account Google creates counts against the sign-up limit per client
// address, the same count as the sign-up form's, and past it the callback
// creates nobody. Only a callback that would create an account counts.
func TestGoogleSignUpRateLimitAgainstPostgres(t *testing.T) {
	dbURL := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)
	run := time.Now().Format("20060102150405.000000")
	p := oidctest.New(t)
	s := googleTestServer(t, p, st, true)
	s.limits.registerIP = ratelimit.New(1, time.Hour)
	h := s.Handler()
	flowOn := func(h http.Handler, startPath, subject, email string) string {
		t.Helper()
		start := get(h, startPath)
		loc, _ := url.Parse(start.Header().Get("Location"))
		q := loc.Query()
		p.Expect(q.Get("code_challenge"), map[string]any{"iss": p.URL, "aud": googleClient, "sub": subject, "email": email, "email_verified": true, "nonce": q.Get("nonce"), "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()})
		return get(h, "/api/auth/google/callback?code="+oidctest.Code+"&state="+url.QueryEscape(q.Get("state")), start.Result().Cookies()...).Header().Get("Location")
	}
	flow := func(subject, email string) string {
		t.Helper()
		return flowOn(h, "/api/auth/google/start", subject, email)
	}
	first, second := "first-"+run+"@example.test", "second-"+run+"@example.test"
	if loc := flow("sub-first-"+run, first); !strings.HasPrefix(loc, googleFrontend+"/login/google?code=") {
		t.Fatalf("the first Google sign-up went to %q", loc)
	}
	if loc := flow("sub-second-"+run, second); loc != googleRateLimited {
		t.Fatalf("a Google sign-up past the limit went to %q", loc)
	}
	if taken, err := st.EmailTaken(ctx, second); err != nil || taken {
		t.Fatalf("an account was created past the limit (taken=%v, %v)", taken, err)
	}
	if loc := flow("sub-first-"+run, first); !strings.HasPrefix(loc, googleFrontend+"/login/google?code=") {
		t.Fatalf("signing in to the account Google created went to %q", loc)
	}
	if rec := post(h, "/api/auth/register", `{"email":"form-`+run+`@example.test","password":"long enough password"}`, ""); rec.Code != 429 {
		t.Fatalf("the sign-up form after a Google sign-up from the same address = %d %s", rec.Code, rec.Body)
	}

	// With the sign-up count used up, callbacks that could not create an
	// account answer as they would anyway, and a link flow still links.
	taken := "taken-" + run + "@example.test"
	if _, err := st.CreateUser(ctx, taken, "not a real hash"); err != nil {
		t.Fatal(err)
	}
	spent := func(signup bool, mode string) http.Handler {
		s := googleTestServer(t, p, st, signup, mode)
		s.limits.registerIP = ratelimit.New(0, time.Hour)
		return s.Handler()
	}
	for _, c := range []struct {
		name    string
		h       http.Handler
		subject string
		email   string
		want    string
	}{
		{"sign-up off", spent(false, config.RegistrationOpen), "sub-off-" + run, "off-" + run + "@example.test", googleFrontend + "/login?error=google_no_account"},
		{"invite-only", spent(true, config.RegistrationInvite), "sub-invite-" + run, "invite-" + run + "@example.test", googleFrontend + "/login?error=google_no_account"},
		{"closed", spent(true, config.RegistrationClosed), "sub-closed-" + run, "closed-" + run + "@example.test", googleFrontend + "/login?error=google_no_account"},
		{"email taken", spent(true, config.RegistrationOpen), "sub-taken-" + run, taken, googleFrontend + "/login?error=google_link"},
	} {
		if loc := flowOn(c.h, "/api/auth/google/start", c.subject, c.email); loc != c.want {
			t.Errorf("%s with the sign-up count used up went to %q, want %q", c.name, loc, c.want)
		}
	}
	if loc := flowOn(spent(true, config.RegistrationOpen), "/api/auth/google/start?link=1", "sub-link-"+run, "link-"+run+"@example.test"); !strings.HasPrefix(loc, googleFrontend+"/login/google?code=") || !strings.Contains(loc, "link=1") {
		t.Fatalf("a link flow with the sign-up count used up went to %q", loc)
	}
}
