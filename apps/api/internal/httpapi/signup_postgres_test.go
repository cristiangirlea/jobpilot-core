package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/config"
)

func confirmBody(token, password string) string {
	return `{"token":"` + token + `","password":"` + password + `"}`
}

// While the server sends email, sign-up answers alike for a new and a taken
// address: nobody is signed in and nothing changes for the taken one. The
// account is created only from the emailed link, with the password chosen
// there, so a sign-in before it cannot tell the two apart, and a password
// given at sign-up never becomes the account's.
func TestSignUpAnswersAlikeAgainstPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	run := time.Now().Format("20060102150405.000000")
	sent := newFakeMail()
	s := &Server{Store: st, Secret: "signup-test-secret", TokenTTL: time.Hour, Registration: config.RegistrationOpen, FrontendURL: "https://jobs.example.test/", Mailer: sent}
	h := s.Handler()
	taken := "taken-" + run + "@example.test"
	hash, err := auth.Hash("owner-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(ctx, taken, hash); err != nil {
		t.Fatal(err)
	}
	fresh := "fresh-" + run + "@example.test"

	if w := call(t, h, "GET", "/api/auth/registration", "", ``); !strings.Contains(w.Body.String(), `"confirm_by_email":true`) {
		t.Fatalf("the web app should learn that the link takes the password: %s", w.Body.String())
	}
	takenAnswer := call(t, h, "POST", "/api/auth/register", "", `{"email":"`+strings.ToUpper(taken)+`","password":"intruder-password"}`)
	freshAnswer := call(t, h, "POST", "/api/auth/register", "", `{"email":"`+fresh+`","password":"requester-password"}`)
	if takenAnswer.Code != 202 || freshAnswer.Code != 202 || takenAnswer.Body.String() != freshAnswer.Body.String() {
		t.Fatalf("a taken and a new email must be answered alike: %d %s / %d %s", takenAnswer.Code, takenAnswer.Body.String(), freshAnswer.Code, freshAnswer.Body.String())
	}
	var answer map[string]string
	if err := json.Unmarshal(freshAnswer.Body.Bytes(), &answer); err != nil || len(answer) != 1 || answer["status"] != signUpRequested {
		t.Fatalf("sign-up answers with the status alone, no session: %s", freshAnswer.Body.String())
	}

	notice := sent.anyOrder(t, taken)
	if notice.Subject != "Someone tried to sign up to JobPilot with your email" || strings.Contains(notice.Body, "#token=") ||
		!strings.Contains(notice.Body, "https://jobs.example.test/reset-password") || !strings.Contains(notice.Body, "Nothing was changed.") {
		t.Fatalf("a taken address gets a notice with no link that changes anything: %q", notice.Body)
	}
	m := sent.anyOrder(t, fresh)
	if !strings.Contains(m.Body, "https://jobs.example.test/register/confirm#token=") {
		t.Fatalf("a new address gets the link that creates its account: %q", m.Body)
	}
	link := tokenIn(t, m)

	// Before the link is opened, the password just given signs in to neither.
	wrong := call(t, h, "POST", "/api/auth/login", "", `{"email":"`+taken+`","password":"intruder-password"}`)
	early := call(t, h, "POST", "/api/auth/login", "", `{"email":"`+fresh+`","password":"requester-password"}`)
	if wrong.Code != 401 || early.Code != 401 || wrong.Body.String() != early.Body.String() {
		t.Fatalf("a sign-in before the link must look like a wrong password: %d %s / %d %s", wrong.Code, wrong.Body.String(), early.Code, early.Body.String())
	}

	// The link's opener chooses the password; a refused one spends nothing.
	if w := call(t, h, "POST", "/api/auth/register/confirm", "", confirmBody(link, "short")); w.Code != 422 || errorText(t, w) != passwordTooShort {
		t.Fatalf("a short password is refused: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, h, "POST", "/api/auth/register/confirm", "", confirmBody(link, strings.Repeat("p", 73))); w.Code != 422 || errorText(t, w) != passwordTooLong {
		t.Fatalf("a password longer than bcrypt takes is refused: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, h, "POST", "/api/auth/register/confirm", "", confirmBody(link, "chosen-password")); w.Code != 200 || !strings.Contains(w.Body.String(), signUpDone) {
		t.Fatalf("the link should create the account: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, h, "POST", "/api/auth/login", "", `{"email":"`+fresh+`","password":"requester-password"}`); w.Code != 401 {
		t.Fatalf("the password given at sign-up must not open the account: %d", w.Code)
	}
	if w := call(t, h, "POST", "/api/auth/login", "", `{"email":"`+fresh+`","password":"chosen-password"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"email_verified":true`) {
		t.Fatalf("the password chosen at the link signs in, verified: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, h, "POST", "/api/auth/register/confirm", "", confirmBody(link, "another-password")); w.Code != 400 || errorText(t, w) != linkInvalid {
		t.Fatalf("a sign-up link works once: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, h, "POST", "/api/auth/register/confirm", "", confirmBody(link+"x", "another-password")); w.Code != 400 || errorText(t, w) != linkInvalid {
		t.Fatalf("an unknown sign-up link is refused: %d %s", w.Code, w.Body.String())
	}
	loginToken(t, h, taken, "owner-password") // the taken account kept its password

	// A display-name form of a taken address is refused like any bad address,
	// not counted or looked up apart from it.
	if w := call(t, h, "POST", "/api/auth/register", "", `{"email":"Owner <`+taken+`>"}`); w.Code != 422 {
		t.Fatalf("only a bare address is taken: %d %s", w.Code, w.Body.String())
	}

	// Two sign-ups for one new address: the first link opened creates the
	// account, and the other is then refused.
	twice := "twice-" + run + "@example.test"
	call(t, h, "POST", "/api/auth/register", "", `{"email":"`+twice+`"}`)
	call(t, h, "POST", "/api/auth/register", "", `{"email":"`+twice+`"}`)
	a := tokenIn(t, sent.anyOrder(t, twice))
	b := tokenIn(t, sent.anyOrder(t, twice))
	if w := call(t, h, "POST", "/api/auth/register/confirm", "", confirmBody(a, "first-password")); w.Code != 200 {
		t.Fatalf("the first link opened creates the account: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, h, "POST", "/api/auth/register/confirm", "", confirmBody(b, "second-password")); w.Code != 409 || errorText(t, w) != signUpLinkTaken {
		t.Fatalf("a second link for an address that now has an account is refused: %d %s", w.Code, w.Body.String())
	}
	loginToken(t, h, twice, "first-password")
	sent.none(t)
}

// With invites, neither a taken nor a new address spends the code at
// sign-up, so trying the code again cannot tell them apart. The link claims
// it, under the registration mode in force when it is opened.
func TestSignUpWithInviteAnswersAlikeAgainstPostgres(t *testing.T) {
	st := accountsStore(t)
	ctx := context.Background()
	run := time.Now().Format("20060102150405.000000")
	sent := newFakeMail()
	s := &Server{Store: st, Secret: "signup-invite-secret", TokenTTL: time.Hour, Registration: config.RegistrationInvite, FrontendURL: "https://jobs.example.test", Mailer: sent}
	h := s.Handler()
	hash, err := auth.Hash("admin-password")
	if err != nil {
		t.Fatal(err)
	}
	taken := "invite-admin-" + run + "@example.test"
	admin, err := st.CreateUser(ctx, taken, hash)
	if err != nil {
		t.Fatal(err)
	}
	code, _, err := st.CreateInvite(ctx, admin.ID, "for a test", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	fresh := "invited-" + run + "@example.test"
	body := func(email string) string {
		return `{"email":"` + email + `","invite":"` + code + `"}`
	}

	takenAnswer := call(t, h, "POST", "/api/auth/register", "", body(taken))
	freshAnswer := call(t, h, "POST", "/api/auth/register", "", body(fresh))
	if takenAnswer.Code != 202 || freshAnswer.Code != 202 || takenAnswer.Body.String() != freshAnswer.Body.String() {
		t.Fatalf("a taken and a new email must be answered alike: %d %s / %d %s", takenAnswer.Code, takenAnswer.Body.String(), freshAnswer.Code, freshAnswer.Body.String())
	}
	if ok, err := st.InviteUsable(ctx, code); err != nil || !ok {
		t.Fatalf("no sign-up spends the invite before its link is opened: %v %v", ok, err)
	}
	if w := call(t, h, "POST", "/api/auth/register", "", `{"email":"`+fresh+`","invite":"jpi_wrong"}`); w.Code != 403 || errorText(t, w) != signUpNeedsInvite {
		t.Fatalf("a wrong invite is still refused at once: %d %s", w.Code, w.Body.String())
	}
	sent.anyOrder(t, taken)
	link := tokenIn(t, sent.anyOrder(t, fresh))
	other := "invited-other-" + run + "@example.test"
	call(t, h, "POST", "/api/auth/register", "", body(other))
	_, otherLink := sent.next(t, other)

	if w := call(t, h, "POST", "/api/auth/register/confirm", "", confirmBody(link, "invited-password")); w.Code != 200 {
		t.Fatalf("the link creates the account and claims the invite: %d %s", w.Code, w.Body.String())
	}
	if ok, _ := st.InviteUsable(ctx, code); ok {
		t.Fatal("the invite should be spent once an account is created with it")
	}
	if w := call(t, h, "POST", "/api/auth/register/confirm", "", confirmBody(otherLink, "invited-password")); w.Code != 403 || errorText(t, w) != signUpNeedsInvite {
		t.Fatalf("a second link with a spent invite is refused: %d %s", w.Code, w.Body.String())
	}
	sent.none(t)
}

// The registration mode in force when a sign-up link is opened decides, for
// a sign-up made through the form of an open server.
func TestSignUpLinkFollowsTheCurrentModeAgainstPostgres(t *testing.T) {
	st := accountsStore(t)
	run := time.Now().Format("20060102150405.000000")
	sent := newFakeMail()
	server := func(mode string) *Server {
		return &Server{Store: st, Secret: "signup-mode-secret", TokenTTL: time.Hour, Registration: mode, Mailer: sent}
	}
	open := server(config.RegistrationOpen)
	email := "mode-" + run + "@example.test"
	if w := call(t, open.Handler(), "POST", "/api/auth/register", "", `{"email":"`+email+`"}`); w.Code != 202 {
		t.Fatalf("sign-up on an open server: %d %s", w.Code, w.Body.String())
	}
	_, link := sent.next(t, email)
	if w := call(t, server(config.RegistrationClosed).Handler(), "POST", "/api/auth/register/confirm", "", confirmBody(link, "mode-password")); w.Code != 403 || errorText(t, w) != signUpClosed {
		t.Fatalf("a closed server creates no account from a link: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, server(config.RegistrationInvite).Handler(), "POST", "/api/auth/register/confirm", "", confirmBody(link, "mode-password")); w.Code != 403 || errorText(t, w) != signUpNeedsInvite {
		t.Fatalf("a sign-up without an invite needs one once invites are required: %d %s", w.Code, w.Body.String())
	}
	if w := call(t, open.Handler(), "POST", "/api/auth/register/confirm", "", confirmBody(link, "mode-password")); w.Code != 200 {
		t.Fatalf("an open server creates the account from the same link: %d %s", w.Code, w.Body.String())
	}
	sent.none(t)
}
