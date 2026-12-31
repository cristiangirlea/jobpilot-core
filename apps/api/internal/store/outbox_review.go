package store

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/models"
)

// ReviewOutboxEntry is OutboxEntry with what stands between it and its
// approval. It asks the approval's own checks, all of them where an approval
// stops at the first, so a page shows what is left without a copy of the rules.
func (s *Store) ReviewOutboxEntry(ctx context.Context, userID, id string) (models.OutboxEntry, error) {
	entry, err := s.OutboxEntry(ctx, userID, id)
	if err != nil {
		return entry, err
	}
	err = s.reviewOutbox(ctx, userID, &entry)
	return entry, err
}

// mayHaveArrivedSQL reads how the one post of an entry ended, as its timeline
// tells it, whatever was refused before a post since; one without an
// application has only the attempt to go by.
const mayHaveArrivedSQL = `SELECT COALESCE((SELECT e.metadata->>'arrived' FROM application_events e
		WHERE e.user_id=o.user_id AND e.application_id=o.application_id AND e.event_type='` + eventNotSent + `'
			AND e.metadata->>'arrived' IN ('unknown','refused') ORDER BY e.created_at DESC LIMIT 1),
		CASE WHEN o.submit_attempted_at IS NULL THEN 'no' ELSE 'unknown' END)='unknown'
	FROM application_outbox o WHERE o.user_id=$1 AND o.id=$2`

func (s *Store) reviewOutbox(ctx context.Context, userID string, entry *models.OutboxEntry) error {
	review := &models.OutboxReview{Refusals: []string{}, OwnAnswers: []string{}, Drafts: map[string]models.OutboxDraft{}}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, profileReadLockSQL, userID); err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `SELECT status FROM applications WHERE user_id=$1 AND job_id=$2`, userID, entry.JobID).Scan(&review.ApplicationStatus)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	rejected, err := matchRefusal(ctx, tx, userID, entry.JobID)
	if err != nil {
		return err
	}
	review.Rejected = rejected != ""
	for _, answer := range entry.Answers {
		if ownAnswer(answer) != "" {
			review.OwnAnswers = append(review.OwnAnswers, answer.Field)
		}
	}
	switch entry.Status {
	case models.OutboxNeedsReview, models.OutboxReady, models.OutboxApproved:
	case models.OutboxFailed:
		err := tx.QueryRow(ctx, mayHaveArrivedSQL, userID, entry.ID).Scan(&review.MayHaveArrived)
		if err == nil {
			entry.Review = review
		}
		return err
	default:
		entry.Review = review
		return nil
	}
	earlier, err := earlierRefusal(ctx, tx, userID, entry.JobID, entry.Form)
	if err != nil {
		return err
	}
	entry.EarlierApplication = string(earlier)
	refuse := func(refusal OutboxRefusal) {
		if refusal != "" && !slices.Contains(entry.Blockers, string(refusal)) && !slices.Contains(review.Refusals, string(refusal)) {
			review.Refusals = append(review.Refusals, string(refusal))
		}
	}
	refusal, _, err := cvRefusal(ctx, tx, userID, entry.CVDocumentID)
	if err != nil {
		return err
	}
	// Prepared with a CV that waited for approval, it still says so once the CV is gone.
	if refusal != CVDeletedNotice || !slices.Contains(entry.Blockers, CVBlocker) && !slices.Contains(entry.Blockers, BaseCVBlocker) {
		refuse(refusal)
	}
	subject := subjectOnce(ctx, tx, userID, entry.JobID)
	for _, answer := range entry.Answers {
		if refusal, err = answerRefusal(ctx, tx, userID, entry.JobID, answer, subject); err != nil {
			return err
		}
		refuse(refusal)
		if answer.EntryID == "" || answer.Source != answers.SourceAI && answer.Source != answers.SourceAIBackup {
			continue
		}
		banked, found, err := lockedBankAnswer(ctx, tx, userID, answer.EntryID)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		draft := models.OutboxDraft{State: models.DraftWaiting, UpdatedAt: banked.UpdatedAt}
		switch {
		case !carriesDraft(banked, answer) || draftsAnother(banked, answer):
			draft.State = models.DraftChanged
		case banked.Approved:
			draft.State = models.DraftApproved
		}
		review.Drafts[answer.Field] = draft
	}
	entry.Review = review
	return nil
}
