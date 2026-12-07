package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// A session carries the account's session generation from when it began, and
// is refused once the account has moved past it.
func TestSessionEndsWhenTheAccountMovesOn(t *testing.T) {
	const secret = "test-secret"
	before, err := SessionToken("user-1", "a@b.test", 3, secret, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	after, _ := SessionToken("user-1", "a@b.test", 4, secret, time.Hour)
	account := &fakeVerifier{generation: 4}
	h := Middleware(secret, account, http.HandlerFunc(ok))
	if w := request(t, h, "Bearer "+before); w.Code != 401 {
		t.Fatalf("a session from an earlier generation must be refused, got %d", w.Code)
	}
	if w := request(t, h, "Bearer "+after); w.Code != 204 {
		t.Fatalf("a session from the current generation must be accepted, got %d", w.Code)
	}
}

// Sessions signed before generations existed carry none, which reads as 0, so
// an account that never reset its password keeps them.
func TestSessionWithoutAGenerationIsTheFirst(t *testing.T) {
	const secret = "test-secret"
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"sub":"user-1","email":"a@b.test","exp":%d}`, time.Now().Add(time.Hour).Unix())))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	old := payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if w := request(t, Middleware(secret, &fakeVerifier{}, http.HandlerFunc(ok)), "Bearer "+old); w.Code != 204 {
		t.Fatalf("an older session of an account still on generation 0 must work, got %d", w.Code)
	}
	if w := request(t, Middleware(secret, &fakeVerifier{generation: 1}, http.HandlerFunc(ok)), "Bearer "+old); w.Code != 401 {
		t.Fatalf("an older session must end with the account's first reset, got %d", w.Code)
	}
}

func TestSessionOfAGoneAccountIsRefused(t *testing.T) {
	const secret = "test-secret"
	session, _ := Token("user-1", "a@b.test", secret, time.Hour)
	h := Middleware(secret, &fakeVerifier{generationErr: ErrSessionEnded}, http.HandlerFunc(ok))
	if w := request(t, h, "Bearer "+session); w.Code != 401 {
		t.Fatalf("a session of an account that no longer exists must be refused, got %d", w.Code)
	}
}

// A session that cannot be checked is not answered with 401, which makes the
// web app sign out: the database may only be away for a moment.
func TestSessionThatCannotBeCheckedIsNotSignedOut(t *testing.T) {
	const secret = "test-secret"
	session, _ := Token("user-1", "a@b.test", secret, time.Hour)
	h := Middleware(secret, &fakeVerifier{generationErr: errors.New("connection refused")}, http.HandlerFunc(ok))
	w := request(t, h, "Bearer "+session)
	var body struct{ Error string }
	if w.Code != 503 || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Error != SignInUnchecked {
		t.Fatalf("an unchecked session should be a 503 the web app can read: %d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
}

// The same holds for an agent token: a lookup that failed is not a revoked
// token, which a client would stop retrying.
func TestAgentTokenThatCannotBeCheckedIsNotRefused(t *testing.T) {
	const secret = "test-secret"
	raw, _, _, _ := NewAgentToken()
	failed := request(t, Middleware(secret, &fakeVerifier{err: errors.New("connection refused")}, http.HandlerFunc(ok)), "Bearer "+raw)
	if failed.Code != 503 {
		t.Fatalf("an agent token that could not be looked up should be a 503, got %d", failed.Code)
	}
	if refused := request(t, Middleware(secret, &fakeVerifier{err: ErrTokenRefused}, http.HandlerFunc(ok)), "Bearer "+raw); refused.Code != 401 {
		t.Fatalf("a refused agent token is a 401, got %d", refused.Code)
	}
}

// Agent tokens do not depend on the session generation: they are revoked one
// by one.
func TestAgentTokensIgnoreTheSessionGeneration(t *testing.T) {
	const secret = "test-secret"
	raw, _, _, _ := NewAgentToken()
	account := &fakeVerifier{principal: Principal{UserID: "user-1", Scopes: []string{"read"}, TokenID: "tok-1"}, generation: 7, generationErr: errors.New("never read")}
	if w := request(t, Middleware(secret, account, http.HandlerFunc(ok)), "Bearer "+raw); w.Code != 204 {
		t.Fatalf("an agent token must not be checked against the session generation, got %d", w.Code)
	}
}
