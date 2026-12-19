package store

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Creations started together one below the cap leave the admin with exactly
// the cap, and another admin's creation is not held up by them.
func TestConcurrentInvitesKeepTheCapPostgres(t *testing.T) {
	dsn := os.Getenv("JOBPILOT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set JOBPILOT_TEST_DATABASE_URL to a migrated database to run this")
	}
	const tries = 8
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// Every creation must hold a connection while it waits, with room for the
	// blocker, the other admin and the polling.
	cfg.MaxConns = tries + 4
	// Names this test's connections, so the wait below counts only its own.
	run := time.Now().Format("20060102150405.000000")
	app := "invite-cap-" + run
	cfg.ConnConfig.RuntimeParams["application_name"] = app
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := New(pool)

	admin, err := s.CreateUser(ctx, "invite-cap-"+run+"@example.test", "x")
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateUser(ctx, "invite-cap-other-"+run+"@example.test", "x")
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Now().Add(time.Hour)
	// Used and expired invites are not open, so they leave room under the cap.
	used, _, err := s.CreateInvite(ctx, admin.ID, "used", expires)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUserWithInvite(ctx, "invite-cap-guest-"+run+"@example.test", "x", used); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO invites(created_by,note,code_hash,code_prefix,expires_at) VALUES($1,'expired',$2,'expire',now()-interval '1 minute')`, admin.ID, "expired-"+run); err != nil {
		t.Fatal(err)
	}
	for range MaxOpenInvites - 1 {
		if _, _, err := s.CreateInvite(ctx, admin.ID, "open", expires); err != nil {
			t.Fatal(err)
		}
	}

	// Holding the admin's row stops each creation at its insert, whose foreign
	// key check needs that row: every creation that counted first is then
	// waiting with the count it saw.
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback(context.Background())
	if _, err := blocker.Exec(ctx, `SELECT 1 FROM users WHERE id=$1 FOR UPDATE`, admin.ID); err != nil {
		t.Fatal(err)
	}

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		created int
		errs    []error
	)
	for range tries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := s.CreateInvite(ctx, admin.ID, "race", expires)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				created++
			} else {
				errs = append(errs, err)
			}
		}()
	}
	waiting := 0
	for deadline := time.Now().Add(10 * time.Second); waiting < tries && time.Now().Before(deadline); {
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE application_name=$1 AND wait_event_type='Lock' AND query LIKE '%invites%'`, app).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting < tries {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if waiting < tries {
		t.Fatalf("%d of %d creations are waiting", waiting, tries)
	}

	otherCtx, otherCancel := context.WithTimeout(ctx, 5*time.Second)
	_, _, err = s.CreateInvite(otherCtx, other.ID, "other", expires)
	otherCancel()
	if err != nil {
		t.Fatalf("another admin's creation finishes while the first admin's are held: %v", err)
	}

	if err := blocker.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if created != 1 {
		t.Fatalf("%d creations at %d open invites: want exactly one, got %d (%v)", tries, MaxOpenInvites-1, created, errs)
	}
	for _, err := range errs {
		if !errors.Is(err, ErrTooManyInvites) {
			t.Fatalf("the other creations are refused for the cap: %v", err)
		}
	}
	if _, _, err := s.CreateInvite(ctx, admin.ID, "over", expires); !errors.Is(err, ErrTooManyInvites) {
		t.Fatalf("at the cap a creation is refused: %v", err)
	}
}
