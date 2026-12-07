package store

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// A pending sign-up becomes a verified account once, with the password hash
// given at the link, and a failure on the way (no invite, a taken email)
// rolls back everything, the link and the invite included.
func TestPendingSignUpAgainstPostgres(t *testing.T) {
	s := emailTokenStore(t)
	ctx := context.Background()
	run := time.Now().Format("20060102150405.000000")
	email := "pending-" + run + "@example.test"

	if taken, err := s.EmailTaken(ctx, email); err != nil || taken {
		t.Fatalf("a new email is not taken: %v %v", taken, err)
	}
	token, err := s.CreatePendingSignUp(ctx, strings.ToUpper(email), "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if taken, _ := s.EmailTaken(ctx, email); taken {
		t.Fatal("a pending sign-up is not an account")
	}
	if _, err := s.CompleteSignUp(ctx, token, "chosen-hash", true); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("a sign-up without an invite cannot claim one: %v", err)
	}
	u, err := s.CompleteSignUp(ctx, token, "chosen-hash", false)
	if err != nil {
		t.Fatalf("the refused attempt must leave the link usable: %v", err)
	}
	if u.Email != email || !u.EmailVerified {
		t.Fatalf("the account has the lower-cased email and is verified: %+v", u)
	}
	if _, hash, _, err := s.Credentials(ctx, email); err != nil || hash != "chosen-hash" {
		t.Fatalf("the account's password is the one given at the link: %q %v", hash, err)
	}
	if taken, err := s.EmailTaken(ctx, strings.ToUpper(email)); err != nil || !taken {
		t.Fatalf("the email is taken now, in any case: %v %v", taken, err)
	}
	if _, err := s.CompleteSignUp(ctx, token, "other-hash", false); !errors.Is(err, ErrLinkInvalid) {
		t.Fatalf("a link works once: %v", err)
	}
	if _, err := s.CompleteSignUp(ctx, token+"x", "other-hash", false); !errors.Is(err, ErrLinkInvalid) {
		t.Fatalf("an unknown link is refused: %v", err)
	}
	expired, err := s.CreatePendingSignUp(ctx, "expired-"+email, "", -time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteSignUp(ctx, expired, "hash", false); !errors.Is(err, ErrLinkInvalid) {
		t.Fatalf("an expired link is refused: %v", err)
	}

	// A sign-up for an email taken in the meantime spends neither its link
	// nor its invite.
	code, _, err := s.CreateInvite(ctx, u.ID, "pending test", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	late, err := s.CreatePendingSignUp(ctx, email, code, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM pending_signups WHERE token_hash=$1`, hashEmailToken(expired)).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the next sign-up deletes expired ones: %d left, %v", left, err)
	}
	if _, err := s.CompleteSignUp(ctx, late, "hash", true); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("a taken email is refused at the link: %v", err)
	}
	if ok, err := s.InviteUsable(ctx, code); err != nil || !ok {
		t.Fatalf("the invite stays usable after a refused sign-up: %v %v", ok, err)
	}
	invited, err := s.CreatePendingSignUp(ctx, "invited-"+email, " "+code+" ", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteSignUp(ctx, invited, "hash", true); err != nil {
		t.Fatalf("a sign-up with a usable invite completes: %v", err)
	}
	if ok, _ := s.InviteUsable(ctx, code); ok {
		t.Fatal("the invite is spent by the account created with it")
	}
}

// Opened at the same moment, one link creates one account, and links that
// share one invite create one account between them.
func TestConcurrentSignUpLinksAgainstPostgres(t *testing.T) {
	s := emailTokenStore(t)
	ctx := context.Background()
	run := time.Now().Format("20060102150405.000000")

	race := func(tokens []string) (created int, errs []error) {
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, token := range tokens {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := s.CompleteSignUp(ctx, token, "hash", true)
				mu.Lock()
				defer mu.Unlock()
				if err == nil {
					created++
				} else {
					errs = append(errs, err)
				}
			}()
		}
		wg.Wait()
		return created, errs
	}

	owner, err := s.CreateUser(ctx, "race-owner-"+run+"@example.test", "x")
	if err != nil {
		t.Fatal(err)
	}
	invite := func() string {
		code, _, err := s.CreateInvite(ctx, owner.ID, "race", time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return code
	}

	same, err := s.CreatePendingSignUp(ctx, "race-same-"+run+"@example.test", invite(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	created, errs := race([]string{same, same, same, same, same})
	if created != 1 {
		t.Fatalf("one link opened five times at once creates one account, got %d (%v)", created, errs)
	}
	for _, err := range errs {
		if !errors.Is(err, ErrLinkInvalid) {
			t.Fatalf("the other openings find the link used: %v", err)
		}
	}

	shared := invite()
	var tokens []string
	for i := range 5 {
		token, err := s.CreatePendingSignUp(ctx, "race-shared-"+string(rune('a'+i))+"-"+run+"@example.test", shared, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, token)
	}
	created, errs = race(tokens)
	if created != 1 {
		t.Fatalf("five links sharing one invite create one account, got %d (%v)", created, errs)
	}
	for _, err := range errs {
		if !errors.Is(err, ErrInviteInvalid) {
			t.Fatalf("the other links find the invite spent: %v", err)
		}
	}
}
