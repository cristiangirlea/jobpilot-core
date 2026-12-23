package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"jobpilot/core/api/internal/models"
)

// beforeSQL runs do once, right before the first query that contains sql, and
// counts how often an identity was looked up.
type beforeSQL struct {
	sql     string
	do      func()
	done    atomic.Bool
	lookups atomic.Int32
}

func (b *beforeSQL) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.Contains(q.SQL, "FROM user_identities i JOIN users") {
		b.lookups.Add(1)
	}
	if strings.Contains(q.SQL, b.sql) && b.done.CompareAndSwap(false, true) {
		b.do()
	}
	return ctx
}
func (*beforeSQL) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// identityRace returns a store and one that lets do happen at a point inside
// its sign-in, as another request would, which must take it two attempts.
func identityRace(t *testing.T, sql string, do func(st *Store)) (*Store, *Store) {
	t.Helper()
	st := emailTokenStore(t)
	cfg := st.DB.Config()
	hook := &beforeSQL{sql: sql, do: func() { do(st) }}
	cfg.ConnConfig.Tracer = hook
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		if !hook.done.Load() {
			t.Errorf("the sign-in never ran %q", sql)
		}
		if n := hook.lookups.Load(); n != 2 {
			t.Errorf("the identity was looked up %d times, want 2", n)
		}
	})
	return st, New(pool)
}

// A first sign-in that loses to another of the same identity, wherever in its
// transaction the other one lands, signs in to the account that one created.
func TestFirstSignInThatLosesTheRacePostgres(t *testing.T) {
	ctx := context.Background()
	for _, point := range []string{"SELECT EXISTS(SELECT 1 FROM users", "INSERT INTO users", "INSERT INTO user_identities"} {
		for _, winnerEmail := range []string{"same", "renamed"} {
			// With the same address the loser's account insert has waited for the winner's already.
			if point == "INSERT INTO user_identities" && winnerEmail == "same" {
				continue
			}
			t.Run(point+", "+winnerEmail, func(t *testing.T) {
				run := fmt.Sprint(time.Now().UnixNano())
				subject, email := "race-"+run, "race-"+run+"@example.test"
				theirs := email
				if winnerEmail == "renamed" {
					theirs = "race-renamed-" + run + "@example.test"
				}
				var winner models.User
				st, racing := identityRace(t, point, func(st *Store) {
					var err error
					if winner, err = st.SignInWithIdentity(ctx, "google", subject, theirs, true); err != nil {
						t.Error(err)
					}
				})
				t.Cleanup(func() { _, _ = st.DB.Exec(ctx, `DELETE FROM users WHERE email IN ($1,$2)`, email, theirs) })
				got, err := racing.SignInWithIdentity(ctx, "google", subject, email, true)
				if err != nil || winner.ID == "" || got != winner {
					t.Fatalf("got %+v %v, want the account the other sign-in created, %+v", got, err, winner)
				}
				var accounts, identities int
				if err := st.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM users WHERE email IN ($1,$2)),(SELECT count(*) FROM user_identities WHERE provider='google' AND subject=$3 AND user_id=$4)`, email, theirs, subject, winner.ID).Scan(&accounts, &identities); err != nil || accounts != 1 || identities != 1 {
					t.Fatalf("%d accounts and %d identities, want one of each: %v", accounts, identities, err)
				}
				if back, err := st.SignInWithIdentity(ctx, "google", subject, "race-later-"+run+"@example.test", false); err != nil || back != winner {
					t.Fatalf("a later sign-in got %+v %v, want %+v", back, err, winner)
				}
			})
		}
	}
}

// The callback asks without sign-up first, which the winner can overtake too.
func TestSignInWithoutSignUpThatLosesTheRacePostgres(t *testing.T) {
	ctx, run := context.Background(), fmt.Sprint(time.Now().UnixNano())
	email := "race-first-" + run + "@example.test"
	var winner models.User
	st, racing := identityRace(t, "SELECT EXISTS(SELECT 1 FROM users", func(st *Store) {
		var err error
		if winner, err = st.SignInWithIdentity(ctx, "google", "race-first-"+run, email, true); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(func() { _, _ = st.DB.Exec(ctx, `DELETE FROM users WHERE email=$1`, email) })
	if got, err := racing.SignInWithIdentity(ctx, "google", "race-first-"+run, email, false); err != nil || winner.ID == "" || got != winner {
		t.Fatalf("got %+v %v, want %+v", got, err, winner)
	}
}

// Losing the address to anyone else is no reason to sign in as them, nor to
// link the identity to their account.
func TestFirstSignInThatLosesItsAddressPostgres(t *testing.T) {
	ctx := context.Background()
	for _, point := range []string{"SELECT EXISTS(SELECT 1 FROM users", "INSERT INTO users"} {
		for _, other := range []string{"a password account", "another identity"} {
			t.Run(point+", "+other, func(t *testing.T) {
				run := fmt.Sprint(time.Now().UnixNano())
				email := "race-taken-" + run + "@example.test"
				var owner models.User
				st, racing := identityRace(t, point, func(st *Store) {
					var err error
					if other == "another identity" {
						owner, err = st.SignInWithIdentity(ctx, "google", "race-other-"+run, email, true)
					} else {
						owner, err = st.CreateUser(ctx, email, "not a real hash")
					}
					if err != nil {
						t.Error(err)
					}
				})
				t.Cleanup(func() { _, _ = st.DB.Exec(ctx, `DELETE FROM users WHERE email=$1`, email) })
				if got, err := racing.SignInWithIdentity(ctx, "google", "race-"+run, email, true); !errors.Is(err, ErrLinkRequired) || got != (models.User{}) {
					t.Fatalf("got %+v %v, want to be asked to link it", got, err)
				}
				var subjects string
				if err := st.DB.QueryRow(ctx, `SELECT COALESCE(string_agg(subject,','),'') FROM user_identities WHERE user_id=$1`, owner.ID).Scan(&subjects); err != nil {
					t.Fatal(err)
				}
				want := ""
				if other == "another identity" {
					want = "race-other-" + run
				}
				if subjects != want {
					t.Fatalf("the account's identities are %q, want %q", subjects, want)
				}
			})
		}
	}
}

// Many first sign-ins at once all end in one account.
func TestConcurrentFirstSignInsPostgres(t *testing.T) {
	st, ctx := emailTokenStore(t), context.Background()
	for round := range 10 {
		run := fmt.Sprintf("%d-%d", time.Now().UnixNano(), round)
		email := "race-many-" + run + "@example.test"
		const people = 4
		start, users, errs := make(chan struct{}), make(chan models.User, people), make(chan error, people)
		for range people {
			go func() {
				<-start
				u, err := st.SignInWithIdentity(ctx, "google", "race-many-"+run, email, true)
				users <- u
				errs <- err
			}()
		}
		close(start)
		ids := map[string]bool{}
		for range people {
			ids[(<-users).ID] = true
			if err := <-errs; err != nil {
				t.Errorf("round %d: %v", round, err)
			}
		}
		_, _ = st.DB.Exec(ctx, `DELETE FROM users WHERE email=$1`, email)
		if len(ids) != 1 || ids[""] {
			t.Fatalf("round %d ended in the accounts %v, want one", round, ids)
		}
	}
}
