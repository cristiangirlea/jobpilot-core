package store

import (
	"context"
	"time"
)

// CreatePendingSignUp stores a sign-up whether or not its address is taken, for
// the tests of a link whose address was taken after it was sent.
func (s *Store) CreatePendingSignUp(ctx context.Context, email, invite string, ttl time.Duration) (string, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	token, err := insertPendingSignUp(ctx, tx, email, invite, ttl)
	if err != nil {
		return "", err
	}
	return token, tx.Commit(ctx)
}
