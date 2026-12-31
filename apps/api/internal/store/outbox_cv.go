package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/models"
)

// CVDecisionChosen marks a CV the user chose for one application themselves.
// Preparing the application again keeps it.
const CVDecisionChosen = "chosen"

// RoleBlocker holds back an entry whose CV JobPilot picked without being able
// to tell what kind of role the job is. Choosing a CV clears it.
const RoleBlocker = "JobPilot cannot tell what kind of role this is, so it does not know which CV fits it. Choose the CV for this application in the web app's outbox."

// roleApprovalWithdrawn is left on an approved entry that BlockUnclearRoles
// holds back.
const roleApprovalWithdrawn = "You had approved this application. JobPilot now asks which CV to send when it cannot tell what kind of role a job is, so it needs approving again."

// CVChoiceNotice is left on an approved entry whose CV the user then replaced.
const CVChoiceNotice = "You had approved this application. Choosing another CV withdrew that approval, so it needs approving again."

const cvReplacedPrefix = "Preparing this application again replaced its CV"

// cvDeletedReplaced is the notice for a CV that was deleted since.
const cvDeletedReplaced = cvReplacedPrefix + ", because the one it carried was deleted. Check the new one before you approve it."

var (
	// ErrOutboxCVChosen refuses to save an entry composed with another CV than
	// the one the user chose for it meanwhile.
	ErrOutboxCVChosen = errors.New("you chose a CV for this application while it was being prepared; prepare it again to use that CV")
	// ErrOutboxCVStale refuses a choice made on a version no longer current.
	ErrOutboxCVStale = errors.New("This application changed since you opened it, so its CV was not changed. Check it as it is now.")
	// errOutboxAppeared is an entry stored between the read that found none and
	// the write; saving is tried again and sees it.
	errOutboxAppeared = errors.New("the application was prepared at the same moment")
	// ErrCVNotFound refuses a choice of a CV the user does not have.
	ErrCVNotFound = errors.New("That CV no longer exists.")
)

// RoleUnclear is true for a job whose kind of role its title does not tell,
// with a CV the user did not choose for it.
func RoleUnclear(title, cvDecision string) bool {
	return cvDecision != CVDecisionChosen && answers.RoleFamily(title) == answers.RoleGeneral
}

// BlockUnclearRoles puts RoleBlocker on the applications not sent yet that were
// prepared before it existed, and returns how many. An approval is withdrawn,
// also from one whose sending was interrupted before its post began.
// onlyUser limits it to one user's entries, for a test; the API passes "".
func (s *Store) BlockUnclearRoles(ctx context.Context, onlyUser string) (int64, error) {
	rows, err := s.DB.Query(ctx, `SELECT o.id::text, j.title FROM application_outbox o JOIN jobs j ON j.id=o.job_id
		WHERE (status IN ('needs_review','ready') OR `+approvalStands+`) AND o.cv_decision<>$1 AND NOT $2=ANY(o.blockers) AND ($3='' OR o.user_id::text=$3)`, CVDecisionChosen, RoleBlocker, onlyUser)
	if err != nil {
		return 0, err
	}
	ids := []string{}
	var id, title string
	if _, err := pgx.ForEachRow(rows, []any{&id, &title}, func() error {
		if RoleUnclear(title, "") {
			ids = append(ids, id)
		}
		return nil
	}); err != nil {
		return 0, err
	}
	tag, err := s.DB.Exec(ctx, `UPDATE application_outbox SET status='needs_review', blockers=array_append(blockers,$2),
			notices=CASE WHEN approved_at IS NULL THEN notices ELSE array_append(notices,$3) END,
			approved_at=NULL, version=version+1, updated_at=now()
		WHERE id::text=ANY($1) AND (status IN ('needs_review','ready') OR `+approvalStands+`) AND cv_decision<>$4 AND NOT $2=ANY(blockers)`,
		ids, RoleBlocker, roleApprovalWithdrawn, CVDecisionChosen)
	return tag.RowsAffected(), err
}

// carriedCV is the CV an entry carried before it was prepared again.
type carriedCV struct {
	decision                  string
	id, filename, fingerprint *string
}

func (c carriedCV) chosenMeanwhile(entry models.OutboxEntry) bool {
	return c.decision == CVDecisionChosen && c.id != nil &&
		(entry.CVDecision != CVDecisionChosen || entry.CVDocumentID != *c.id)
}

// changeNotice says that the CV is another one than before, or "".
func (c carriedCV) changeNotice(now string) string {
	switch {
	case c.id == nil && c.decision != "" && now != "":
		return cvDeletedReplaced
	case c.id == nil || *c.id == now:
		return ""
	}
	was := ""
	if c.filename != nil {
		was = *c.filename
	}
	if c.fingerprint != nil && len(*c.fingerprint) >= 8 {
		was = strings.TrimSpace(was + " (version " + (*c.fingerprint)[:8] + ")")
	}
	if was == "" {
		return cvReplacedPrefix + ". Check the new one before you approve it."
	}
	return fmt.Sprintf("%s: it was %s. Check the new one before you approve it.", cvReplacedPrefix, was)
}

// ChooseOutboxCV attaches the CV the user picked to an entry that is not being
// sent, named at the version they saw. Another CV than the one it carries
// withdraws an approval, as preparing the entry again does; an unapproved one
// blocks it.
func (s *Store) ChooseOutboxCV(ctx context.Context, userID, id, cvID string, version int64) (models.OutboxEntry, error) {
	return s.chooseOutboxCV(ctx, userID, id, cvID, version, "")
}

// ReuseSentCV is ChooseOutboxCV for the CV of an earlier application, named as
// the history of the entry's job names it. It is refused unless that
// application was sent with this document, which still holds the same file and
// is approved: reusing never approves anything.
func (s *Store) ReuseSentCV(ctx context.Context, userID, id, cvID string, version int64, earlier string) (models.OutboxEntry, error) {
	return s.chooseOutboxCV(ctx, userID, id, cvID, version, earlier)
}

func (s *Store) chooseOutboxCV(ctx context.Context, userID, id, cvID string, version int64, earlier string) (models.OutboxEntry, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	defer tx.Rollback(ctx)
	// No correction may come between reading the facts and saving the notice.
	if _, err := tx.Exec(ctx, profileReadLockSQL, userID); err != nil {
		return models.OutboxEntry{}, err
	}
	// The CV first, as an approval change and a deletion lock it, so its
	// approval cannot change between this read and the commit.
	var kind, file string
	var cvApproved, oldFacts bool
	cvErr := tx.QueryRow(ctx, `SELECT kind, approved,
			kind='tailored' AND facts_as_of IS DISTINCT FROM (SELECT facts_corrected_at FROM user_profiles WHERE user_id=$1),
			CASE WHEN $3 THEN encode(sha256(data),'hex') ELSE '' END
		FROM cv_documents WHERE user_id=$1 AND id::text=$2 FOR SHARE`, userID, cvID, earlier != "").Scan(&kind, &cvApproved, &oldFacts, &file)
	if cvErr != nil && !errors.Is(cvErr, pgx.ErrNoRows) {
		return models.OutboxEntry{}, cvErr
	}
	unbacked := ""
	if cvErr == nil && cvApproved && kind == "tailored" {
		doc, err := scanCV(tx.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 AND id::text=$2`, userID, cvID))
		if err != nil {
			return models.OutboxEntry{}, err
		}
		if unbacked, err = (&cvSources{db: tx, userID: userID}).blocker(ctx, doc); err != nil {
			return models.OutboxEntry{}, err
		}
	}
	entry, err := scanOutbox(tx.QueryRow(ctx, `SELECT `+outboxColumns+` FROM application_outbox WHERE user_id=$1 AND id::text=$2 FOR UPDATE`, userID, id))
	if err != nil {
		return models.OutboxEntry{}, err
	}
	switch entry.Status {
	case models.OutboxNeedsReview, models.OutboxReady, models.OutboxApproved:
	case models.OutboxSent:
		return models.OutboxEntry{}, OutboxRefusal("This application has already been sent.")
	case models.OutboxSending:
		return models.OutboxEntry{}, OutboxRefusal(ErrOutboxSending.Error())
	default:
		return models.OutboxEntry{}, OutboxRefusal(fmt.Sprintf("This application is %s. Prepare it again to choose its CV.", entry.Status))
	}
	if entry.Version != version {
		return models.OutboxEntry{}, ErrOutboxCVStale
	}
	if refusal, err := matchRefusal(ctx, tx, userID, entry.JobID); err != nil {
		return models.OutboxEntry{}, err
	} else if refusal != "" {
		return models.OutboxEntry{}, refusal
	}
	if cvErr != nil {
		return models.OutboxEntry{}, ErrCVNotFound
	}
	if earlier != "" {
		var sent bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM effective_job_matches m, jsonb_array_elements(m.application_history->'entries') e
			WHERE m.user_id=$1 AND m.job_id=$2 AND e->>'id'=$3 AND e->'cv'->>'document_id'=$4 AND e->'cv'->>'fingerprint'=$5)`,
			userID, entry.JobID, earlier, cvID, file).Scan(&sent); err != nil {
			return models.OutboxEntry{}, err
		}
		if !sent {
			return models.OutboxEntry{}, OutboxRefusal("That CV is not the file the earlier application was sent with, so it was not attached.")
		}
		if !cvApproved {
			return models.OutboxEntry{}, OutboxRefusal("That CV is no longer approved, so it was not attached. Approve it on the CV page first if you still want to use it.")
		}
		if unbacked != "" {
			return models.OutboxEntry{}, OutboxRefusal(unbacked)
		}
	}
	blockers := slices.DeleteFunc(slices.Clone(entry.Blockers), func(b string) bool {
		return b == CVBlocker || b == BaseCVBlocker || b == RoleBlocker || strings.HasPrefix(b, cvUnbackedPrefix)
	})
	switch {
	case !cvApproved:
		blockers = append(blockers, cvBlocker(kind))
	case unbacked != "":
		blockers = append(blockers, unbacked)
	}
	notices := slices.DeleteFunc(slices.Clone(entry.Notices), func(n string) bool { return n == CVOldFactsNotice })
	if oldFacts {
		notices = append(notices, CVOldFactsNotice)
	}
	status, keepApproval := models.OutboxReady, entry.Status == models.OutboxApproved && entry.CVDocumentID == cvID
	if entry.CVDocumentID != cvID {
		notices = slices.DeleteFunc(notices, func(n string) bool {
			return strings.HasPrefix(n, cvReplacedPrefix) || n == CVDeletedNotice
		})
		if entry.ApprovedAt != nil {
			notices = append(notices, CVChoiceNotice)
		}
	}
	switch {
	case len(blockers) > 0:
		status, keepApproval = models.OutboxNeedsReview, false
	case keepApproval:
		status = models.OutboxApproved
	}
	saved, err := scanOutbox(tx.QueryRow(ctx, `UPDATE application_outbox SET
			cv_document_id=$3, cv_decision=$4, blockers=$5, notices=$6, status=$7,
			approved_at=CASE WHEN $8 THEN approved_at END, version=version+1, updated_at=now()
		WHERE user_id=$1 AND id=$2 RETURNING `+outboxColumns,
		userID, id, cvID, CVDecisionChosen, blockers, notices, status, keepApproval))
	if err != nil {
		return models.OutboxEntry{}, err
	}
	cv, err := carriedFile(ctx, tx, userID, cvID)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	if err := recordEvent(ctx, tx, userID, saved.ApplicationID, eventCVChosen, eventData{Actor: "user", CV: cv}); err != nil {
		return models.OutboxEntry{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return models.OutboxEntry{}, err
	}
	return s.withJob(ctx, userID, saved), nil
}
