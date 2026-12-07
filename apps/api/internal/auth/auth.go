package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/crypto/bcrypt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

type claims struct {
	UserID  string `json:"sub"`
	Email   string `json:"email"`
	Expires int64  `json:"exp"`
	// Generation is the account's session generation when the session began;
	// a password reset raises the account's, which ends every earlier session.
	Generation int64 `json:"gen,omitempty"`
}
type contextKey string

const userKey contextKey = "user-id"

func Hash(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	return string(b), err
}
func Verify(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// dummyHash is compared against when a login names no account, at the same
// cost as a real hash. Built once, on first use; PrepareLogin builds it at
// startup so the first unknown email is not the slow one.
var dummyHash = sync.OnceValue(func() string {
	h, err := Hash("jobpilot: no account has this password")
	if err != nil {
		panic(err)
	}
	return h
})

func PrepareLogin() { dummyHash() }

// CheckLogin verifies a password for an account that may not exist. Without
// an account it still runs one bcrypt comparison, against dummyHash, so the
// answer takes as long as a wrong password and timing does not tell whether
// an email is registered. An account with no password (created through
// Google, empty hash) is answered the same way: bcrypt would refuse the
// empty hash at once, and that speed would tell.
func CheckLogin(hash string, found bool, password string) bool {
	if !found || hash == "" {
		Verify(dummyHash(), password)
		return false
	}
	return Verify(hash, password)
}

// SignInUnchecked is the answer when a credential could not be checked.
const SignInUnchecked = "Your sign-in could not be checked just now. Try again in a moment."

// ErrSessionEnded is a browser session whose account has started a new
// session generation since, or no longer exists.
var ErrSessionEnded = errors.New("session ended")

// ErrTokenRefused is an agent token that is unknown, revoked or expired.
var ErrTokenRefused = errors.New("agent token refused")

// errLookup is a session or agent token that could not be checked.
var errLookup = errors.New("credential could not be checked")

// Token is SessionToken for an account whose sessions were never ended, such
// as a new one. For any other account a session it makes is refused.
func Token(userID, email, secret string, ttl time.Duration) (string, error) {
	return SessionToken(userID, email, 0, secret, ttl)
}

// SessionToken signs a browser session for the account's current session
// generation.
func SessionToken(userID, email string, generation int64, secret string, ttl time.Duration) (string, error) {
	c := claims{userID, email, time.Now().Add(ttl).Unix(), generation}
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(b)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}
func Parse(token, secret string) (string, error) {
	c, err := parse(token, secret)
	return c.UserID, err
}

func parse(token, secret string) (claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return claims{}, errors.New("invalid token")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims{}, errors.New("invalid token")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0]))
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return claims{}, errors.New("invalid signature")
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return claims{}, err
	}
	var c claims
	if json.Unmarshal(b, &c) != nil || c.UserID == "" || time.Now().Unix() > c.Expires {
		return claims{}, errors.New("expired token")
	}
	return c, nil
}

// Middleware authenticates a request as either a browser session or an agent
// token, and puts the resulting principal in the context. A nil verifier
// accepts signed sessions without checking their generation and refuses agent
// tokens, which is what tests without a store use.
func Middleware(secret string, accounts TokenVerifier, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		raw := strings.TrimPrefix(header, "Bearer ")
		principal, err := resolve(r.Context(), raw, secret, accounts)
		if errors.Is(err, errLookup) {
			// Not a 401: the web app signs out on one, and the credential may
			// be fine.
			slog.Error("checking a credential failed", "error", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": SignInUnchecked})
			return
		}
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), principalKey, principal)
		ctx = context.WithValue(ctx, userKey, principal.UserID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func resolve(ctx context.Context, raw, secret string, accounts TokenVerifier) (Principal, error) {
	if strings.HasPrefix(raw, AgentTokenPrefix) {
		if accounts == nil {
			return Principal{}, errors.New("agent tokens are not configured")
		}
		// Looked up by digest: the token itself is never stored, so a
		// database copy cannot be replayed against the API.
		p, err := accounts.AgentTokenPrincipal(ctx, HashAgentToken(raw))
		if err != nil && !errors.Is(err, ErrTokenRefused) {
			return Principal{}, fmt.Errorf("%w: %v", errLookup, err)
		}
		return p, err
	}
	c, err := parse(raw, secret)
	if err != nil {
		return Principal{}, err
	}
	if accounts != nil {
		current, err := accounts.SessionGeneration(ctx, c.UserID)
		switch {
		case errors.Is(err, ErrSessionEnded):
			return Principal{}, err
		case err != nil:
			return Principal{}, fmt.Errorf("%w: %v", errLookup, err)
		case current != c.Generation:
			return Principal{}, ErrSessionEnded
		}
	}
	id := c.UserID
	// A browser session is the user themselves, so it holds every scope and
	// no token id, which is what RequireSession keys on.
	return Principal{UserID: id, Scopes: []string{ScopeRead, ScopeWrite}}, nil
}

func UserID(ctx context.Context) string { id, _ := ctx.Value(userKey).(string); return id }
