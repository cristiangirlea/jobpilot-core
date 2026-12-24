package store

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrAccountEmail refuses a deletion whose email is not the account's own.
var ErrAccountEmail = errors.New("That is not this account's email address, so nothing was deleted.")

// deleteAttempts is how often a deletion that lost to another writer is tried.
const deleteAttempts = 3

// DeleteAccount deletes the account and everything stored for it, once email
// repeats its address. The caller's context bounds the whole deletion.
func (s *Store) DeleteAccount(ctx context.Context, userID, email string) error {
	leave, err := enterProfileGate(ctx, userID)
	if err != nil {
		return err
	}
	defer leave()
	for attempt := 1; ; attempt++ {
		err = s.deleteAccount(ctx, userID, email)
		if attempt == deleteAttempts || !lostToAnotherWriter(err) {
			return err
		}
	}
}

// lostToAnotherWriter reports a deadlock Postgres ended here, which a send
// finishing meanwhile can cause, or a job handed to an account that has just
// been deleted itself. Neither happens again on a fresh look.
func lostToAnotherWriter(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (pg.Code == "40P01" || pg.Code == "23503")
}

// handOverPastedJobs gives a pasted-in job another account also uses to that
// account: who pastes a posting already stored gets a match with the stored
// job, and deleting the job would delete that account's application too.
const handOverPastedJobs = `UPDATE jobs SET user_id=o.user_id,source_name=source_provider FROM (
		SELECT DISTINCT ON (job_id) job_id,user_id FROM (
			SELECT job_id,user_id FROM job_matches
			UNION ALL SELECT job_id,user_id FROM applications
			UNION ALL SELECT job_id,user_id FROM application_documents
			UNION ALL SELECT job_id,user_id FROM application_outbox
			UNION ALL SELECT job_id,user_id FROM answer_bank
			UNION ALL SELECT job_id,user_id FROM outbound_clicks
			UNION ALL SELECT job_id,user_id FROM job_reports) used
		WHERE job_id=ANY($2::uuid[]) AND user_id<>$1 ORDER BY job_id,user_id) o
	WHERE jobs.id=o.job_id`

func (s *Store) deleteAccount(ctx context.Context, userID, email string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err = tx.Exec(ctx, `SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='1min'; SET LOCAL idle_in_transaction_session_timeout='5s'`); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, profileLockSQL, userID); err != nil {
		return err
	}
	// Until the commit nothing new can name the account, so what is read below stays complete.
	var stored string
	if err = tx.QueryRow(ctx, `SELECT email FROM users WHERE id=$1 FOR UPDATE`, userID).Scan(&stored); err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(email), stored) {
		return ErrAccountEmail
	}
	// The shared catalog names whoever ran discovery, and deleting that account would take its jobs, and everyone's applications to them, along. The name of a source is the account's own text, and can be a title from its profile.
	if _, err = tx.Exec(ctx, `UPDATE jobs SET user_id=NULL,source_name=source_provider WHERE user_id=$1 AND discovered_at IS NOT NULL`, userID); err != nil {
		return err
	}
	// Locked, so no other account can start using one before it is deleted.
	rows, err := tx.Query(ctx, `SELECT id::text,company_id::text FROM jobs WHERE user_id=$1 ORDER BY id FOR UPDATE`, userID)
	if err != nil {
		return err
	}
	var jobs, companies []string
	var job string
	var company *string
	if _, err = pgx.ForEachRow(rows, []any{&job, &company}, func() error {
		jobs = append(jobs, job)
		if company != nil {
			companies = append(companies, *company)
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, handOverPastedJobs, userID, jobs); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, emailLockSQL, stored); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM pending_signups WHERE email=$1`, stored); err != nil {
		return err
	}
	// The note is what an admin wrote about this person. The invite stays used, as that admin's record.
	if _, err = tx.Exec(ctx, `UPDATE invites SET note='' WHERE used_by=$1`, userID); err != nil {
		return err
	}
	// Locked, so of two reporters leaving at once the later counts without the earlier.
	rows, err = tx.Query(ctx, `SELECT id::text FROM jobs WHERE id IN (SELECT job_id FROM job_reports WHERE user_id=$1) ORDER BY id FOR UPDATE`, userID)
	if err != nil {
		return err
	}
	reported, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, reopenReportedSQL, reported, ReasonReported, ReportsToClose); err != nil {
		return err
	}
	// An employer only this account typed in goes with its jobs. Locked first, so the delete sees a job stored meanwhile.
	if _, err = tx.Exec(ctx, `SELECT 1 FROM companies WHERE id=ANY($1::uuid[]) ORDER BY id FOR UPDATE`, companies); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM companies c WHERE c.id=ANY($1::uuid[]) AND NOT EXISTS(SELECT 1 FROM jobs j WHERE j.company_id=c.id)`, companies); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
