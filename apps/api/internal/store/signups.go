package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/models"
)

// EmailTaken reports whether an account uses the email.
func (s *Store) EmailTaken(ctx context.Context, email string) (bool, error) {
	var taken bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE email=lower($1))`, email).Scan(&taken)
	return taken, err
}

// CreatePendingSignUp stores a sign-up that waits for its emailed link and
// returns the link's token. Only digests of the token and of the invite are
// stored, and no password: the link's opener chooses it. Expired sign-ups are
// deleted on the way.
func (s *Store) CreatePendingSignUp(ctx context.Context, email, invite string, ttl time.Duration) (string, error) {
	token, err := newLinkToken()
	if err != nil {
		return "", err
	}
	var inviteHash *string
	if strings.TrimSpace(invite) != "" {
		h := hashInvite(invite)
		inviteHash = &h
	}
	if _, err := s.DB.Exec(ctx, `DELETE FROM pending_signups WHERE expires_at<now()`); err != nil {
		return "", err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO pending_signups(email,invite_hash,token_hash,expires_at) VALUES(lower($1),$2,$3,$4)`,
		email, inviteHash, hashEmailToken(token), time.Now().Add(ttl))
	return token, err
}

// CompleteSignUp creates the account a sign-up link was sent for, with the
// password hash chosen at the link and already verified, in one transaction:
// the link is claimed once and, with needInvite, so is the sign-up's invite.
// When anything fails (the email was taken in the meantime, the invite is
// gone) everything is rolled back.
func (s *Store) CompleteSignUp(ctx context.Context, token, hash string, needInvite bool) (models.User, error) {
	var u models.User
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return u, err
	}
	defer tx.Rollback(ctx)
	var email string
	var inviteHash *string
	err = tx.QueryRow(ctx, `UPDATE pending_signups SET used_at=now() WHERE token_hash=$1 AND used_at IS NULL AND expires_at>now() RETURNING email,invite_hash`,
		hashEmailToken(token)).Scan(&email, &inviteHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrLinkInvalid
	}
	if err != nil {
		return u, err
	}
	var inviteID string
	if needInvite {
		if inviteHash == nil {
			return u, ErrInviteInvalid
		}
		err = tx.QueryRow(ctx, `UPDATE invites SET used_at=now() WHERE code_hash=$1 AND used_at IS NULL AND expires_at>now() RETURNING id`, *inviteHash).Scan(&inviteID)
		if errors.Is(err, pgx.ErrNoRows) {
			return u, ErrInviteInvalid
		}
		if err != nil {
			return u, err
		}
	}
	err = tx.QueryRow(ctx, `INSERT INTO users(email,password_hash,email_verified_at) VALUES($1,$2,now()) RETURNING `+userColumns, email, hash).Scan(&u.ID, &u.Email, &u.CreatedAt, &u.EmailVerified)
	if isUniqueViolation(err) {
		return models.User{}, ErrEmailTaken
	}
	if err != nil {
		return models.User{}, err
	}
	if inviteID != "" {
		if _, err := tx.Exec(ctx, `UPDATE invites SET used_by=$1 WHERE id=$2`, u.ID, inviteID); err != nil {
			return models.User{}, err
		}
	}
	return u, tx.Commit(ctx)
}
