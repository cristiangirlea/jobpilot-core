package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"jobpilot/core/api/internal/auth"
)

// An agent token that is unknown, revoked or expired is refused as such, so
// the API answers 401; only a failed lookup is something else.
func TestRefusedAgentTokenIsTokenRefusedAgainstPostgres(t *testing.T) {
	s := emailTokenStore(t)
	ctx := context.Background()
	u, err := s.CreateUser(ctx, "agent-refused-"+time.Now().Format("20060102150405.000000")+"@example.test", "x")
	if err != nil {
		t.Fatal(err)
	}
	raw, live, err := s.CreateAgentToken(ctx, u.ID, "live", []string{auth.ScopeRead}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := s.AgentTokenPrincipal(ctx, auth.HashAgentToken(raw)); err != nil || p.UserID != u.ID {
		t.Fatalf("a live token resolves to its user: %+v %v", p, err)
	}
	past := time.Now().Add(-time.Hour)
	expiredRaw, _, err := s.CreateAgentToken(ctx, u.ID, "expired", []string{auth.ScopeRead}, &past)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAgentToken(ctx, u.ID, live.ID); err != nil {
		t.Fatal(err)
	}
	for name, hash := range map[string]string{
		"unknown": auth.HashAgentToken(auth.AgentTokenPrefix + "not-a-token"),
		"revoked": auth.HashAgentToken(raw),
		"expired": auth.HashAgentToken(expiredRaw),
	} {
		if _, err := s.AgentTokenPrincipal(ctx, hash); !errors.Is(err, auth.ErrTokenRefused) {
			t.Errorf("the %s token should be ErrTokenRefused, got %v", name, err)
		}
	}
}
