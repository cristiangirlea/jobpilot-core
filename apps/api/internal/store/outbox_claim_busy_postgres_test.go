package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"jobpilot/core/api/internal/models"
)

// The sender's claim passes over an entry whose user's profile is being
// written and takes the next user's due entry, so one open write holds up
// nobody else's application. The entry passed over stays approved.
func TestClaimPassesOverABusyProfileAgainstPostgres(t *testing.T) {
	a, b, c := newOutboxFixture(t, "busy-a"), newOutboxFixture(t, "busy-b"), newOutboxFixture(t, "busy-c")
	ctx, st := a.ctx, a.st
	scope := func(fixtures ...*outboxFixture) string {
		ids := make([]string, len(fixtures))
		for i, f := range fixtures {
			ids[i] = f.user
		}
		return strings.Join(ids, ",")
	}
	// due is an entry of f approved that many minutes ago.
	due := func(t *testing.T, f *outboxFixture, minutes int) models.OutboxEntry {
		t.Helper()
		entry := f.approved(t)
		if _, err := f.pool.Exec(ctx, `UPDATE application_outbox SET approved_at=now()-make_interval(mins => $2) WHERE id=$1`, entry.ID, minutes); err != nil {
			t.Fatal(err)
		}
		return entry
	}
	// writing holds the profiles of the fixtures as an open profile write does.
	writing := func(t *testing.T, fixtures ...*outboxFixture) pgx.Tx {
		t.Helper()
		tx, err := a.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tx.Rollback(ctx) })
		for _, f := range fixtures {
			if _, err := tx.Exec(ctx, profileLockSQL, f.user); err != nil {
				t.Fatal(err)
			}
		}
		return tx
	}
	claim := func(t *testing.T, users string) (OutboxClaim, bool) {
		t.Helper()
		brief, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		got, ok, err := st.ClaimOutboxEntry(brief, 0, false, users)
		if err != nil {
			t.Fatalf("the claim failed: %v", err)
		}
		return got, ok
	}
	taken := func(t *testing.T, users string, f *outboxFixture, want models.OutboxEntry) OutboxClaim {
		t.Helper()
		got, ok := claim(t, users)
		if !ok || got.Entry.ID != want.ID || got.UserID != f.user || got.Refused != "" || got.Entry.Status != models.OutboxSending {
			t.Fatalf("want the entry of %s taken for sending, got %+v, %v", f.name, got, ok)
		}
		return got
	}
	nothing := func(t *testing.T, users string) {
		t.Helper()
		if got, ok := claim(t, users); ok {
			t.Fatalf("want nothing taken, got %+v", got)
		}
	}
	stillApproved := func(t *testing.T, f *outboxFixture, entry models.OutboxEntry) {
		t.Helper()
		if stored := f.status(t, entry.ID); stored.Status != models.OutboxApproved {
			t.Fatalf("the entry of %s is %q, want it still approved", f.name, stored.Status)
		}
	}
	finish := func(t *testing.T, claims ...OutboxClaim) {
		t.Helper()
		for _, got := range claims {
			if err := st.FinishOutboxSend(ctx, got, false, "test outcome"); err != nil {
				t.Fatal(err)
			}
		}
	}

	t.Run("the next user's entry is taken while the oldest one's profile is being written", func(t *testing.T) {
		oldest, next := due(t, a, 10), due(t, b, 5)
		write := writing(t, a)
		second := taken(t, scope(a, b), b, next)
		stillApproved(t, a, oldest)
		// Nothing else is due while the write stays open.
		nothing(t, scope(a, b))
		stillApproved(t, a, oldest)
		if err := write.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		finish(t, second, taken(t, scope(a, b), a, oldest))
	})

	t.Run("with only the busy user's entry due nothing is taken and nothing fails", func(t *testing.T) {
		only := due(t, a, 10)
		write := writing(t, a)
		nothing(t, scope(a, b))
		nothing(t, a.user)
		stillApproved(t, a, only)
		if err := write.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		finish(t, taken(t, a.user, a, only))
	})

	t.Run("the claim stays with the users it is limited to", func(t *testing.T) {
		outside, older, newer := due(t, c, 30), due(t, a, 10), due(t, b, 5)
		first := taken(t, b.user, b, newer)
		second := taken(t, scope(a, b), a, older)
		nothing(t, scope(a, b))
		stillApproved(t, c, outside)
		// A busy user outside the limit is not what leaves the claim empty.
		busy := due(t, a, 10)
		write := writing(t, a)
		nothing(t, scope(a, b))
		third := taken(t, scope(b, c), c, outside)
		stillApproved(t, a, busy)
		if err := write.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		fourth := taken(t, scope(c, a), a, busy)

		// Writing off stopped sends takes the same limit.
		for _, got := range []OutboxClaim{first, second, third} {
			if _, err := a.pool.Exec(ctx, `UPDATE application_outbox SET updated_at=now()-interval '1 hour' WHERE id=$1`, got.Entry.ID); err != nil {
				t.Fatal(err)
			}
		}
		if n, err := st.FailStaleSends(ctx, 10*time.Minute, scope(a, b)); err != nil || n != 2 {
			t.Fatalf("want the two stopped sends of the users named written off, got %d, %v", n, err)
		}
		if stored := c.status(t, third.Entry.ID); stored.Status != models.OutboxSending {
			t.Fatalf("the stopped send of a user not named is %q, want it left sending", stored.Status)
		}
		if n, err := st.FailStaleSends(ctx, 10*time.Minute, c.user); err != nil || n != 1 {
			t.Fatalf("want the third stopped send written off for its own user, got %d, %v", n, err)
		}
		finish(t, fourth)
	})

	t.Run("a claim passes over no more busy users than its bound", func(t *testing.T) {
		if claimPasses != 4 {
			t.Fatalf("claimPasses = %d; the README says four", claimPasses)
		}
		users := []*outboxFixture{a, b, c}
		for len(users) < claimPasses+2 {
			users = append(users, newOutboxFixture(t, "busy-more"))
		}
		// The busy users' entries are the oldest; the last user's is free.
		entries := make([]models.OutboxEntry, len(users))
		for i, f := range users {
			entries[i] = due(t, f, 60-i)
		}
		all := scope(users...)
		within := writing(t, users[:claimPasses]...)
		beyond := writing(t, users[claimPasses])
		nothing(t, all)
		for i, f := range users {
			stillApproved(t, f, entries[i])
		}
		// One busy user fewer: the claim reaches the first free entry.
		if err := beyond.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		first := taken(t, all, users[claimPasses], entries[claimPasses])
		second := taken(t, all, users[claimPasses+1], entries[claimPasses+1])
		nothing(t, all)
		if err := within.Rollback(ctx); err != nil {
			t.Fatal(err)
		}
		claims := []OutboxClaim{first, second}
		for i := 0; i < claimPasses; i++ {
			claims = append(claims, taken(t, all, users[i], entries[i]))
		}
		finish(t, claims...)
	})
}
