package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/models"
)

// Why an entry came back from sending without an answer from the employer.
// Both stop it from ever being sent again.
const (
	SendInterrupted     = "Sending was interrupted before anything reached the employer. Prepare the application again to send it, or apply on the employer's site."
	SendOutcomeUnknown  = "Sending was interrupted while the application was on its way to the employer, so it may have arrived. Check with them before applying again; JobPilot will not send it a second time."
	SendAttemptedBefore = "An earlier send of this application may have reached the employer, so JobPilot will not send it again. Check with them, and apply on their site if it did not arrive."
	SendUnverified      = "Your email address is not verified, so nothing was sent. Open the link we sent you, or send a new one from Settings, then prepare the application again."
)

// ErrOutboxSending is returned when an entry is rebuilt while it is being sent.
var ErrOutboxSending = errors.New("this application is being sent right now and cannot be composed again")

// ErrSendStopped says a claimed entry is no longer this send's: its approval
// was taken back before the post, or it was written off as interrupted. An
// approval given again has its own time, so it belongs to the next claim.
var ErrSendStopped = errors.New("the application is no longer being sent")

// sendingRefusal answers an approval or a cancellation of an entry in flight.
const sendingRefusal = OutboxRefusal("This application is being sent right now.")

// OutboxClaim is one approved entry taken for sending. When Refused is set,
// the entry was not sendable any more and is already marked failed with it.
type OutboxClaim struct {
	UserID  string
	Entry   models.OutboxEntry
	Refused string
	// CV is the file about to be posted, for the record; nil without one.
	CV *models.SentCV
	// NotReceived is set for a failed send the employer's form is known not to
	// have taken.
	NotReceived bool
}

// ClaimOutboxEntry takes the oldest entry approved at least delay ago and
// marks it sending, so no other sender takes it. The approval is checked again
// first, as approving checked it: the CV, the reviewed answers, the posting,
// and the user's rules for the job may all have changed since. An entry that
// fails those checks, or that was posted once before, is marked failed instead.
// With verifiedOnly, an entry of an account whose email is not verified is
// refused too: it may have been approved before the server sent email.
// A user whose profile is being written is passed over, entry left approved,
// for the next user's oldest due entry: one open write holds up nobody else.
// ok is false when nothing is due. onlyUser limits the claim to the entries of
// one user, or of several with commas between their ids, so a test never takes
// another's; the sender passes "".
func (s *Store) ClaimOutboxEntry(ctx context.Context, delay time.Duration, verifiedOnly bool, onlyUser string) (OutboxClaim, bool, error) {
	busy := []string{}
	for {
		claim, ok, writing, err := s.claimOutboxEntry(ctx, delay, verifiedOnly, onlyUser, busy)
		if err != nil || ok || writing == "" || len(busy) == claimPasses {
			return claim, ok, err
		}
		busy = append(busy, writing)
	}
}

// claimPasses is how many users with an open profile write one claim passes
// over before it leaves the rest for the next round.
const claimPasses = 4

// claimOutboxEntry makes one attempt, on the oldest due entry of a user not
// in busy. When that user's profile is being written it takes nothing, ends
// its transaction, and names the user in writing.
func (s *Store) claimOutboxEntry(ctx context.Context, delay time.Duration, verifiedOnly bool, onlyUser string, busy []string) (claim OutboxClaim, ok bool, writing string, err error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return OutboxClaim{}, false, "", err
	}
	defer tx.Rollback(ctx)

	var id string
	var attempted, verified bool
	err = tx.QueryRow(ctx, `SELECT id, user_id, submit_attempted_at IS NOT NULL,
			EXISTS(SELECT 1 FROM users u WHERE u.id=user_id AND u.email_verified_at IS NOT NULL)
		FROM application_outbox
		WHERE status='approved' AND approved_at <= now() - make_interval(secs => $1) AND ($2='' OR user_id::text = ANY(string_to_array($2, ',')))
			AND NOT (user_id::text = ANY($3::text[]))
		ORDER BY approved_at LIMIT 1 FOR UPDATE SKIP LOCKED`, delay.Seconds(), onlyUser, busy).Scan(&id, &claim.UserID, &attempted, &verified)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboxClaim{}, false, "", nil
	}
	if err != nil {
		return OutboxClaim{}, false, "", err
	}
	// The lock is only tried: waiting for it would hold the entry's row.
	var steady bool
	if err = tx.QueryRow(ctx, profileTryReadLockSQL, claim.UserID).Scan(&steady); err != nil {
		return OutboxClaim{}, false, "", err
	}
	if !steady {
		return OutboxClaim{}, false, claim.UserID, nil
	}
	claim.Entry, err = scanOutbox(tx.QueryRow(ctx, `SELECT `+outboxColumns+` FROM application_outbox WHERE id=$1`, id))
	if err != nil {
		return OutboxClaim{}, false, "", err
	}

	refusal := OutboxRefusal("")
	if attempted {
		refusal = SendAttemptedBefore
	} else if verifiedOnly && !verified {
		refusal = SendUnverified
	}
	if refusal == "" {
		var rejected bool
		err = tx.QueryRow(ctx, `SELECT rejected FROM effective_job_matches WHERE user_id=$1 AND job_id=$2`, claim.UserID, claim.Entry.JobID).Scan(&rejected)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return OutboxClaim{}, false, "", err
		}
		if rejected {
			refusal = OutboxRefusal(ErrApplicationBlocked.Error())
		}
	}
	if refusal == "" {
		if refusal, err = approvalRefusal(ctx, tx, claim.UserID, claim.Entry); err != nil {
			return OutboxClaim{}, false, "", err
		}
	}

	status, message := models.OutboxSending, ""
	if refusal != "" {
		status, message, claim.Refused = models.OutboxFailed, string(refusal), string(refusal)
	}
	claim.Entry, err = scanOutbox(tx.QueryRow(ctx, `UPDATE application_outbox SET status=$2, error=$3, updated_at=now()
		WHERE id=$1 RETURNING `+outboxColumns, id, status, message))
	if err != nil {
		return OutboxClaim{}, false, "", err
	}
	if refusal != "" {
		if err := recordEvent(ctx, tx, claim.UserID, claim.Entry.ApplicationID, eventNotSent, eventData{Actor: "sender", Reason: refusalReason(message), Arrived: "no"}); err != nil {
			return OutboxClaim{}, false, "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return OutboxClaim{}, false, "", err
	}
	return claim, true, "", nil
}

// RecordSubmitAttempt notes, just before an entry is posted, that it may reach
// the employer from now on. It checks the approval once more in the same
// transaction, since the employer's form was fetched after the claim. A CV or
// an answer that no longer stands approved sends the entry back to review; any
// other refusal is returned for the send to fail with. Holding the entry's row
// makes a withdrawal come either before the post, which then never happens, or
// after it has begun.
func (s *Store) RecordSubmitAttempt(ctx context.Context, claim OutboxClaim, cvUpdatedAt *time.Time) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// One attempt of a user at a time: of two listings of one posting, the
	// second then sees the first one's attempt.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('submit-attempt:' || $1, 0))`, claim.UserID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, profileReadLockSQL, claim.UserID); err != nil {
		return err
	}
	entry, err := scanOutbox(tx.QueryRow(ctx, `SELECT `+outboxColumns+` FROM application_outbox
		WHERE user_id=$1 AND id=$2 AND status='sending' AND submit_attempted_at IS NULL AND approved_at=$3 FOR UPDATE`,
		claim.UserID, claim.Entry.ID, claim.Entry.ApprovedAt))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSendStopped
	}
	if err != nil {
		return err
	}
	if refusal, err := matchRefusal(ctx, tx, claim.UserID, entry.JobID); err != nil {
		return err
	} else if refusal != "" {
		return refusal
	}
	refusal, notice, err := contentRefusal(ctx, tx, claim.UserID, entry)
	if err != nil {
		return err
	}
	if refusal != "" {
		if err := returnToReview(ctx, tx, claim.UserID, entry.ID, notice); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		return ErrSendStopped
	}
	if refusal, err := closedRefusal(ctx, tx, entry.JobID); err != nil {
		return err
	} else if refusal != "" {
		return refusal
	}
	// Last, so an application marked or imported while the rest was read counts.
	if refusal, err := earlierRefusal(ctx, tx, claim.UserID, entry.JobID, entry.Form); err != nil {
		return err
	} else if refusal != "" {
		return refusal
	}
	// Empty when the form took no CV, which is not the same as not recorded.
	record := models.SentCV{}
	var sentFile *models.TimelineCV
	if claim.CV != nil {
		record, sentFile = *claim.CV, &models.TimelineCV{DocumentID: claim.CV.DocumentID, Fingerprint: claim.CV.Fingerprint}
	}
	sentCV, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE application_outbox SET submit_attempted_at=now(), sent_cv_updated_at=$3, sent_cv=$4, updated_at=now(),
			attempted_posting=(SELECT job_posting_key(application_outbox.user_id, j, form) FROM jobs j WHERE j.id=job_id)
		WHERE user_id=$1 AND id=$2`, claim.UserID, entry.ID, cvUpdatedAt, sentCV); err != nil {
		return err
	}
	if err := recordEvent(ctx, tx, claim.UserID, entry.ApplicationID, eventSendAttempt, eventData{Actor: "sender", CV: sentFile}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// FinishOutboxSend records how a send ended: sent, or failed with the reason
// the user reads. A sent entry's application is marked applied, unless it has
// already moved further along. It is ErrSendStopped when the entry is no longer
// this claim's to finish.
func (s *Store) FinishOutboxSend(ctx context.Context, claim OutboxClaim, sent bool, reason string) error {
	userID, id := claim.UserID, claim.Entry.ID
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	status := models.OutboxFailed
	if sent {
		status, reason = models.OutboxSent, ""
	}
	var application *string
	var posted bool
	err = tx.QueryRow(ctx, `UPDATE application_outbox SET status=$3, error=$4,
			sent_at=CASE WHEN $3='sent' THEN now() ELSE sent_at END, updated_at=now()
		WHERE user_id=$1 AND id=$2 AND status='sending' AND approved_at=$5 RETURNING application_id, submit_attempted_at IS NOT NULL`,
		userID, id, status, reason, claim.Entry.ApprovedAt).Scan(&application, &posted)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrSendStopped
	}
	if err != nil {
		return err
	}
	if application != nil {
		kind, data := eventNotSent, eventData{Actor: "sender", Reason: sendReason(reason), Arrived: "no"}
		if posted {
			data.Arrived = "unknown"
			if claim.NotReceived {
				data.Arrived = "refused"
			}
		}
		if sent {
			kind, data = eventSent, eventData{Actor: "sender"}
		}
		if err := recordEvent(ctx, tx, userID, *application, kind, data); err != nil {
			return err
		}
	}
	if sent && application != nil {
		var previous string
		err = tx.QueryRow(ctx, `SELECT status FROM applications WHERE id=$1 AND user_id=$2 FOR UPDATE`, *application, userID).Scan(&previous)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if previous == "draft" || previous == "ready" {
			if _, err = tx.Exec(ctx, `UPDATE applications SET status='applied', updated_at=now() WHERE id=$1 AND user_id=$2`, *application, userID); err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO application_events(user_id,application_id,event_type,from_status,to_status,metadata,created_at)
				VALUES($1,$2,'status_changed',$3,'applied','{"via":"employer_form"}',clock_timestamp())`, userID, *application, previous); err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

// FailStaleSends writes off entries left sending for longer than after, which
// only a stopped or crashed sender leaves behind. One that was posted may have
// arrived, and says so. onlyUser limits it to the same users' entries as in
// ClaimOutboxEntry; the sender passes "".
func (s *Store) FailStaleSends(ctx context.Context, after time.Duration, onlyUser string) (int64, error) {
	var stopped int64
	err := s.DB.QueryRow(ctx, `WITH stopped AS (UPDATE application_outbox SET status='failed', updated_at=now(),
			error=CASE WHEN submit_attempted_at IS NULL THEN $2 ELSE $3 END
		WHERE status='sending' AND updated_at < now() - make_interval(secs => $1) AND ($4='' OR user_id::text = ANY(string_to_array($4, ',')))
		RETURNING user_id, application_id, error, submit_attempted_at),
		recorded AS (INSERT INTO application_events(user_id,application_id,event_type,metadata,created_at)
		SELECT user_id, application_id, '`+eventNotSent+`', jsonb_build_object('actor','sender','reason',error,
			'arrived',CASE WHEN submit_attempted_at IS NULL THEN 'no' ELSE 'unknown' END), clock_timestamp()
		FROM stopped WHERE application_id IS NOT NULL)
		SELECT count(*) FROM stopped`,
		after.Seconds(), SendInterrupted, SendOutcomeUnknown, onlyUser).Scan(&stopped)
	return stopped, err
}
