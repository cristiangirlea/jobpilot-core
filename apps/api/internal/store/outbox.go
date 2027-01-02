package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/models"
)

const outboxColumns = `id,job_id,application_id,status,channel,ats_provider,cv_document_id,cv_decision,cover_letter,cover_letter_source,form,answers,blockers,notices,needs_review,error,created_at,updated_at,approved_at,sent_at,version,sent_cv`

// outboxSelect reads entries with the CV each one carries, in one join. The
// join is scoped to the entry's user, so a CV id that is not theirs never
// brings another user's CV along. Scan its rows with scanOutboxWithCV.
var outboxSelect = `SELECT o.` + strings.ReplaceAll(outboxColumns, ",", ",o.") + `,` + outboxCVColumns + `
	FROM application_outbox o LEFT JOIN cv_documents c ON c.id=o.cv_document_id AND c.user_id=o.user_id`

// outboxCVColumns are the CV summary the outbox shows: the coverage line comes
// from a tailored CV's parse, so the whole document is never read for it. The
// parse's shape is not enforced by the schema, so its values are read as raw
// JSON and decoded in Go: a malformed one is left out, never fails the query.
const outboxCVColumns = `c.id,c.label,c.filename,c.kind,c.role_family,c.fingerprint,c.approved,c.parsed->'tailored'->'alignment',c.parsed->'tailored'->'missing'`

func scanOutbox(row pgx.Row) (models.OutboxEntry, error) {
	return scanOutboxRow(row, false)
}

func scanOutboxWithCV(row pgx.Row) (models.OutboxEntry, error) {
	return scanOutboxRow(row, true)
}

func scanOutboxRow(row pgx.Row, withCV bool) (models.OutboxEntry, error) {
	var entry models.OutboxEntry
	var application, cvDocument *string
	var form, answers, sentCV []byte
	dest := []any{&entry.ID, &entry.JobID, &application, &entry.Status, &entry.Channel, &entry.ATSProvider,
		&cvDocument, &entry.CVDecision, &entry.CoverLetter, &entry.CoverLetterSource,
		&form, &answers, &entry.Blockers, &entry.Notices, &entry.NeedsReview, &entry.Error,
		&entry.CreatedAt, &entry.UpdatedAt, &entry.ApprovedAt, &entry.SentAt, &entry.Version, &sentCV}
	var cv cvSummary
	if withCV {
		dest = append(dest, cv.dest()...)
	}
	if err := row.Scan(dest...); err != nil {
		return entry, err
	}
	entry.CV = cv.summary()
	if application != nil {
		entry.ApplicationID = *application
	}
	if cvDocument != nil {
		entry.CVDocumentID = *cvDocument
	}
	if len(form) > 0 {
		_ = json.Unmarshal(form, &entry.Form)
	}
	if len(sentCV) > 0 && entry.Status == models.OutboxSent {
		_ = json.Unmarshal(sentCV, &entry.SentCV)
	}
	entry.Answers = []models.OutboxAnswer{}
	if len(answers) > 0 {
		_ = json.Unmarshal(answers, &entry.Answers)
	}
	return entry, nil
}

// cvSummary receives outboxCVColumns, every one nullable since the join may
// find no CV.
type cvSummary struct {
	id, label, filename, kind, family, fingerprint *string
	approved                                       *bool
	alignment, missing                             []byte
}

func (c *cvSummary) dest() []any {
	return []any{&c.id, &c.label, &c.filename, &c.kind, &c.family, &c.fingerprint, &c.approved, &c.alignment, &c.missing}
}

// summary is nil when there was no CV to read: deleted, or not the user's.
func (c *cvSummary) summary() *models.OutboxCV {
	if c.id == nil {
		return nil
	}
	cv := &models.OutboxCV{ID: *c.id}
	for _, field := range []struct {
		to   *string
		from *string
	}{{&cv.Label, c.label}, {&cv.Filename, c.filename}, {&cv.Kind, c.kind}, {&cv.RoleFamily, c.family}, {&cv.Fingerprint, c.fingerprint}} {
		if field.from != nil {
			*field.to = *field.from
		}
	}
	if c.approved != nil {
		cv.Approved = *c.approved
	}
	// Only a number is an alignment (JSON has no NaN or infinity), and only a
	// list of strings is a missing list; anything else is left out. A pointer,
	// because decoding JSON null succeeds and would otherwise read as zero.
	var alignment *float64
	if len(c.alignment) > 0 && json.Unmarshal(c.alignment, &alignment) == nil {
		cv.Alignment = alignment
	}
	// Pointers again, so a null element is told apart from an empty string.
	var missing []*string
	if len(c.missing) > 0 && json.Unmarshal(c.missing, &missing) == nil && !slices.Contains(missing, nil) {
		for _, technology := range missing {
			cv.Missing = append(cv.Missing, *technology)
		}
	}
	return cv
}

// ErrOutboxSent is returned when a caller tries to rebuild an entry that has
// already gone out. A sent application cannot be un-sent, so the row is
// immutable rather than silently left alone.
var ErrOutboxSent = errors.New("this application has already been sent and cannot be composed again")

// ApprovalWithdrawnNotice is added to a recomposed entry that the user had
// already approved. Rebuilding clears the approval, which is the safe
// direction, but it must not happen quietly.
const ApprovalWithdrawnNotice = "You had approved this application. Rebuilding it withdrew that approval, so it needs approving again."

// CVBlocker holds back an entry whose tailored CV awaits the user's approval,
// and BaseCVBlocker one whose uploaded CV is not approved. They are added and
// cleared as the CV's approval changes, wherever that happens, so approving a
// CV frees every application carrying it without rebuilding them.
const (
	CVBlocker     = "A tailored CV was prepared for this role and needs your approval before it can be sent."
	BaseCVBlocker = "The uploaded CV this application carries is not approved. Approve it, or choose another CV for this application."
)

// CVWithdrawnNotice explains why an approved entry went back to review when
// its CV lost its approval.
const CVWithdrawnNotice = "You had approved this application, but its CV is no longer approved, so the application needs approving again."

// CVDeletedNotice does the same for a CV that is gone: deleting one leaves the
// entry without any (the column is set to null), which no blocker records.
const CVDeletedNotice = "This application's CV was deleted. Prepare it again to attach another."

// CVBlockerFor is the blocker of an entry whose CV, of that kind, is not approved.
func CVBlockerFor(kind string) string { return cvBlocker(kind) }

func cvBlocker(kind string) string {
	if kind == "base" {
		return BaseCVBlocker
	}
	return CVBlocker
}

// approvalStands is the entries whose approval can still be taken back: the
// approved ones, and those taken for sending until their post begins.
const approvalStands = `(status='approved' OR (status='sending' AND submit_attempted_at IS NULL))`

// syncCVBlocker carries a CV's approval into the entries that carry it. Sent
// and cancelled entries are history and stay as they are.
func syncCVBlocker(ctx context.Context, tx pgx.Tx, userID string, doc models.CVDocument) error {
	blocker := cvBlocker(doc.Kind)
	if doc.Approved {
		_, err := tx.Exec(ctx, `UPDATE application_outbox SET
				blockers=array_remove(blockers,$3),
				status=CASE WHEN status='needs_review' AND cardinality(array_remove(blockers,$3))=0 THEN 'ready' ELSE status END,
				updated_at=now()
			WHERE user_id=$1 AND cv_document_id=$2 AND $3=ANY(blockers) AND status IN ('needs_review','ready')`,
			userID, doc.ID, blocker)
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE application_outbox SET
			blockers=array_append(blockers,$3),
			notices=CASE WHEN approved_at IS NOT NULL THEN array_append(notices,$4) ELSE notices END,
			status='needs_review', approved_at=NULL, updated_at=now()
		WHERE user_id=$1 AND cv_document_id=$2 AND NOT ($3=ANY(blockers)) AND (status IN ('needs_review','ready') OR `+approvalStands+`)`,
		userID, doc.ID, blocker, CVWithdrawnNotice)
	return err
}

// SaveOutboxEntry composes or recomposes the queued application for one job.
//
// Recomposing an entry the user already approved resets it to await approval
// again: the CV, letter, or answers may have changed, and a prior approval was
// given for what the entry said then, not for whatever it says now. The
// notice is tied to that transition, so a second rebuild carries none: by
// then there is no approval left to withdraw.
//
// The read and the write share a transaction, and the read locks the row, so
// a sender marking the entry sent cannot slip between them and turn a clear
// conflict back into an unexplained failure. An entry another preparation
// stored since a read that found none is read again before it is replaced. One
// written from a profile corrected since is stored held back.
func (s *Store) SaveOutboxEntry(ctx context.Context, userID string, entry models.OutboxEntry) (models.OutboxEntry, error) {
	saved, err := s.saveOutboxEntry(ctx, userID, entry)
	if errors.Is(err, errOutboxAppeared) {
		saved, err = s.saveOutboxEntry(ctx, userID, entry)
	}
	return saved, err
}

func (s *Store) saveOutboxEntry(ctx context.Context, userID string, entry models.OutboxEntry) (models.OutboxEntry, error) {
	form, err := json.Marshal(entry.Form)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	if entry.Answers == nil {
		entry.Answers = []models.OutboxAnswer{}
	}
	answers, err := json.Marshal(entry.Answers)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	if entry.Blockers == nil {
		entry.Blockers = []string{}
	}
	if entry.Notices == nil {
		entry.Notices = []string{}
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	defer tx.Rollback(ctx)

	// A correction either comes first and is seen here, or waits and holds
	// back the entry stored.
	if _, err = tx.Exec(ctx, profileReadLockSQL, userID); err != nil {
		return models.OutboxEntry{}, err
	}
	var corrected bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM user_profiles WHERE user_id=$1 AND facts_corrected_at IS DISTINCT FROM $2)`, userID, entry.FactsAsOf).Scan(&corrected); err != nil {
		return models.OutboxEntry{}, err
	}
	if corrected {
		entry.Status = models.OutboxNeedsReview
		entry.Blockers, entry.Notices = append(entry.Blockers, FactsBlocker), append(entry.Notices, factsDuringNotice)
	}

	// Rebuilding clears approved_at. Say so on the new entry rather than
	// letting an approval disappear without a word.
	var previousStatus string
	var wasApproved bool
	var carried carriedCV
	err = tx.QueryRow(ctx, `SELECT o.status, o.approved_at IS NOT NULL, o.cv_decision, o.cv_document_id, c.filename, c.fingerprint
		FROM application_outbox o LEFT JOIN cv_documents c ON c.id=o.cv_document_id AND c.user_id=o.user_id
		WHERE o.user_id=$1 AND o.job_id=$2 FOR UPDATE OF o`, userID, entry.JobID).
		Scan(&previousStatus, &wasApproved, &carried.decision, &carried.id, &carried.filename, &carried.fingerprint)
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return models.OutboxEntry{}, err
	}
	if previousStatus == models.OutboxSent {
		return models.OutboxEntry{}, ErrOutboxSent
	}
	if previousStatus == models.OutboxSending {
		return models.OutboxEntry{}, ErrOutboxSending
	}
	if refusal, err := earlierRefusal(ctx, tx, userID, entry.JobID, entry.Form); err != nil {
		return models.OutboxEntry{}, err
	} else if refusal != "" {
		return models.OutboxEntry{}, refusal
	}
	if carried.chosenMeanwhile(entry) {
		return models.OutboxEntry{}, ErrOutboxCVChosen
	}
	if err = checkCorrections(ctx, tx, userID, entry.JobID, entry.CorrectionsKnown); err != nil {
		return models.OutboxEntry{}, err
	}
	if notice := carried.changeNotice(entry.CVDocumentID); notice != "" {
		entry.Notices = append(entry.Notices, notice)
	}
	if wasApproved {
		entry.Notices = append(entry.Notices, ApprovalWithdrawnNotice)
	}

	var application, cvDocument any
	if entry.ApplicationID != "" {
		application = entry.ApplicationID
	}
	if entry.CVDocumentID != "" {
		cvDocument = entry.CVDocumentID
	}
	saved, err := scanOutbox(tx.QueryRow(ctx, `INSERT INTO application_outbox
		(user_id,job_id,application_id,status,channel,ats_provider,cv_document_id,cv_decision,cover_letter,cover_letter_source,form,answers,blockers,notices,needs_review)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		ON CONFLICT (user_id,job_id) DO UPDATE SET
			application_id=EXCLUDED.application_id, status=EXCLUDED.status, channel=EXCLUDED.channel,
			ats_provider=EXCLUDED.ats_provider, cv_document_id=EXCLUDED.cv_document_id,
			cv_decision=EXCLUDED.cv_decision, cover_letter=EXCLUDED.cover_letter,
			cover_letter_source=EXCLUDED.cover_letter_source, form=EXCLUDED.form,
			answers=EXCLUDED.answers, blockers=EXCLUDED.blockers, notices=EXCLUDED.notices, needs_review=EXCLUDED.needs_review,
			error='', approved_at=NULL, version=application_outbox.version+1, updated_at=now()
		WHERE $16 AND application_outbox.status NOT IN ('sent','sending')
		RETURNING `+outboxColumns,
		userID, entry.JobID, application, entry.Status, entry.Channel, entry.ATSProvider,
		cvDocument, entry.CVDecision, entry.CoverLetter, entry.CoverLetterSource,
		form, answers, entry.Blockers, entry.Notices, entry.NeedsReview, found))
	if !found && errors.Is(err, pgx.ErrNoRows) {
		return models.OutboxEntry{}, errOutboxAppeared
	}
	if err != nil {
		return models.OutboxEntry{}, err
	}
	if err = settleCorrections(ctx, tx, saved, entry.CorrectionsDropped); err != nil {
		return models.OutboxEntry{}, err
	}
	cv, err := carriedFile(ctx, tx, userID, saved.CVDocumentID)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	if err := recordEvent(ctx, tx, userID, saved.ApplicationID, eventPrepared, eventData{Actor: actorOf(ctx), CV: cv}); err != nil {
		return models.OutboxEntry{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return models.OutboxEntry{}, err
	}
	return s.withCV(ctx, userID, s.withCorrections(ctx, userID, saved)), nil
}

// OutboxEntries lists the queue. status "" means every entry.
func (s *Store) OutboxEntries(ctx context.Context, userID, status string) ([]models.OutboxEntry, error) {
	query := outboxSelect + ` WHERE o.user_id=$1`
	args := []any{userID}
	if status != "" {
		query += ` AND o.status=$2`
		args = append(args, status)
	}
	rows, err := s.DB.Query(ctx, query+` ORDER BY o.created_at DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []models.OutboxEntry{}
	for rows.Next() {
		entry, scanErr := scanOutboxWithCV(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, entry)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// A queue is unreadable without knowing which job each row is for.
	jobs, ids := []*models.Job{}, []string{}
	for _, entry := range out {
		ids = append(ids, entry.ID)
	}
	corrections, err := s.correctionsOf(ctx, userID, ids...)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Corrections = corrections[out[i].ID]
		out[i].Job = s.outboxJob(ctx, userID, out[i].JobID)
		jobs = append(jobs, out[i].Job)
	}
	s.describeOutboxCVs(ctx, userID, jobs...)
	return out, s.noteEarlier(ctx, userID, out)
}

// outboxJob reads an entry's job as the user's match shows it, so it carries
// the application history and a rejected match's withheld links. An entry
// whose job was never matched still gets the catalog's copy; a failed read
// gets none, since the catalog's copy would show links a rejection withholds.
func (s *Store) outboxJob(ctx context.Context, userID, jobID string) *models.Job {
	job, err := s.Job(ctx, userID, jobID)
	if err == nil {
		return &job.Job
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if job, err := s.CatalogJob(ctx, jobID); err == nil {
		return &job
	}
	return nil
}

// describeOutboxCVs leaves the entries readable when the earlier CVs are not.
func (s *Store) describeOutboxCVs(ctx context.Context, userID string, jobs ...*models.Job) {
	if err := s.DescribeSentCVs(ctx, userID, jobs...); err != nil {
		slog.Warn("could not read the CVs sent with earlier applications", "error", err)
	}
}

func (s *Store) OutboxEntry(ctx context.Context, userID, id string) (models.OutboxEntry, error) {
	entry, err := scanOutboxWithCV(s.DB.QueryRow(ctx, outboxSelect+` WHERE o.user_id=$1 AND o.id=$2`, userID, id))
	if err != nil {
		return entry, err
	}
	corrections, err := s.correctionsOf(ctx, userID, entry.ID)
	if err != nil {
		return entry, err
	}
	entry.Corrections = corrections[entry.ID]
	entry.Job = s.outboxJob(ctx, userID, entry.JobID)
	s.describeOutboxCVs(ctx, userID, entry.Job)
	one := []models.OutboxEntry{entry}
	err = s.noteEarlier(ctx, userID, one)
	return one[0], err
}

// OutboxEntryForJob returns the entry already queued for a job, if there is one.
func (s *Store) OutboxEntryForJob(ctx context.Context, userID, jobID string) (models.OutboxEntry, error) {
	return scanOutbox(s.DB.QueryRow(ctx, `SELECT `+outboxColumns+` FROM application_outbox WHERE user_id=$1 AND job_id=$2`, userID, jobID))
}

// ErrOutboxChanged refuses the approval of an entry prepared again since the
// version it names was shown.
var ErrOutboxChanged = errors.New("This application was prepared again since you opened it, so this did not approve it. Check it as it is now.")

// OutboxRefusal is why an entry cannot be approved or cancelled as asked: the
// user's to fix, not a server fault, so the API answers 409 with it.
type OutboxRefusal string

func (r OutboxRefusal) Error() string { return string(r) }

// ApproveOutboxEntry releases an entry for sending. Approving is the user's
// consent to send exactly what the entry says, so it is refused unless all of
// this holds now, not only when the entry was composed:
//
//   - the entry waits for approval (ready, or needs_review with its blockers
//     cleared); one already approved is returned as it is;
//   - no blocker stands;
//   - its CV still exists and is approved;
//   - every required answer drafted by a provider or a template has been
//     reviewed: an AI draft is approved in the answer bank with the wording the
//     entry carries, and template wording is never taken as reviewed;
//   - every answer reused from the bank, required or not, still comes from an
//     approved bank answer the resolver could reuse for this job, giving the
//     wording it carries;
//   - the posting is still open.
//
// The checks live here rather than in the handler because they are a safety
// rule, whatever the caller believes. The entry stays locked from the checks to
// the approval, so a recompose cannot slip in between them. The answers it
// reads stay locked too (FOR SHARE): a revocation waits for the approval, so
// the answers approved were approved together, and their writers lock only
// their own row, so this order cannot deadlock with them. The CV is not
// locked: SetCVApproval locks the CV before the entries, the other way round,
// and it already carries a withdrawal into the entry (syncCVBlocker waits for
// this lock, then moves an approved entry back to needs_review).
//
// version is the one the caller was shown. An entry prepared again since then
// is refused, also when it was approved meanwhile: consent covers what was read.
func (s *Store) ApproveOutboxEntry(ctx context.Context, userID, id string, version int64) (models.OutboxEntry, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, profileReadLockSQL, userID); err != nil {
		return models.OutboxEntry{}, err
	}
	entry, err := scanOutbox(tx.QueryRow(ctx, `SELECT `+outboxColumns+` FROM application_outbox WHERE user_id=$1 AND id=$2 FOR UPDATE`, userID, id))
	if err != nil {
		return models.OutboxEntry{}, err
	}
	switch entry.Status {
	case models.OutboxApproved, models.OutboxReady, models.OutboxNeedsReview:
		if entry.Version != version {
			return models.OutboxEntry{}, ErrOutboxChanged
		}
	}
	switch entry.Status {
	case models.OutboxApproved:
		// Done with the transaction before withJob takes another connection
		// from the pool: holding this one while waiting for that could
		// exhaust a small pool.
		if err := tx.Rollback(ctx); err != nil {
			return models.OutboxEntry{}, err
		}
		return s.withJob(ctx, userID, entry), nil
	case models.OutboxReady, models.OutboxNeedsReview:
	case models.OutboxSent:
		return models.OutboxEntry{}, OutboxRefusal("This application has already been sent.")
	case models.OutboxSending:
		return models.OutboxEntry{}, sendingRefusal
	default:
		return models.OutboxEntry{}, OutboxRefusal(fmt.Sprintf("This application is %s. Prepare it again to approve it.", entry.Status))
	}
	refusal, err := approvalRefusal(ctx, tx, userID, entry)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	if refusal != "" {
		return models.OutboxEntry{}, refusal
	}
	approved, err := scanOutbox(tx.QueryRow(ctx, `UPDATE application_outbox
		SET status='approved', approved_at=now(), updated_at=now()
		WHERE user_id=$1 AND id=$2 RETURNING `+outboxColumns, userID, id))
	if err != nil {
		return models.OutboxEntry{}, err
	}
	if err := recordEvent(ctx, tx, userID, approved.ApplicationID, eventApproved, eventData{Actor: "user"}); err != nil {
		return models.OutboxEntry{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return models.OutboxEntry{}, err
	}
	return s.withJob(ctx, userID, approved), nil
}

// approvalRefusal is the first reason the entry cannot be approved now, or "".
func approvalRefusal(ctx context.Context, tx pgx.Tx, userID string, entry models.OutboxEntry) (OutboxRefusal, error) {
	if refusal, err := matchRefusal(ctx, tx, userID, entry.JobID); err != nil || refusal != "" {
		return refusal, err
	}
	if refusal, err := earlierRefusal(ctx, tx, userID, entry.JobID, entry.Form); err != nil || refusal != "" {
		return refusal, err
	}
	if len(entry.Blockers) > 0 {
		return OutboxRefusal("This application cannot be approved yet: " + entry.Blockers[0]), nil
	}
	if refusal, _, err := contentRefusal(ctx, tx, userID, entry); err != nil || refusal != "" {
		return refusal, err
	}
	return closedRefusal(ctx, tx, entry.JobID)
}

// matchRefusal is set when the user's match for the job was rejected since the
// entry was composed, by a filter or by application history.
func matchRefusal(ctx context.Context, tx pgx.Tx, userID, jobID string) (OutboxRefusal, error) {
	var rejected bool
	err := tx.QueryRow(ctx, `SELECT rejected FROM effective_job_matches WHERE user_id=$1 AND job_id=$2`, userID, jobID).Scan(&rejected)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if rejected {
		return OutboxRefusal(ErrApplicationBlocked.Error()), nil
	}
	return "", nil
}

// contentRefusal is why the CV or an answer the entry carries does not stand
// approved now, or "". notice is what to leave on an entry that goes back to
// review for it.
func contentRefusal(ctx context.Context, tx pgx.Tx, userID string, entry models.OutboxEntry) (refusal OutboxRefusal, notice string, err error) {
	if refusal, notice, err := cvRefusal(ctx, tx, userID, entry.CVDocumentID); err != nil || refusal != "" {
		return refusal, notice, err
	}
	subject := subjectOnce(ctx, tx, userID, entry.JobID)
	for _, answer := range entry.Answers {
		if refusal, err := answerRefusal(ctx, tx, userID, entry.JobID, answer, subject); err != nil || refusal != "" {
			return refusal, refusalNotice(answer, refusal), err
		}
	}
	return "", "", nil
}

// cvRefusal is contentRefusal for the CV alone.
func cvRefusal(ctx context.Context, tx pgx.Tx, userID, id string) (refusal OutboxRefusal, notice string, err error) {
	if id == "" {
		return CVDeletedNotice, CVDeletedNotice, nil
	}
	doc, err := scanCV(tx.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 AND id=$2`, userID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return CVDeletedNotice, CVDeletedNotice, nil
	}
	if err != nil {
		return "", "", err
	}
	if !doc.Approved {
		return OutboxRefusal(cvBlocker(doc.Kind)), CVWithdrawnNotice, nil
	}
	if unbacked, err := (&cvSources{db: tx, userID: userID}).blocker(ctx, doc); err != nil {
		return "", "", err
	} else if unbacked != "" {
		return OutboxRefusal(unbacked), CVUnbackedNotice, nil
	}
	return "", "", nil
}

// subjectOnce reads what the profile step answers from, the user's profile
// and the job's employer, inside tx, the first time it is asked. The caller
// holds the user's profile lock, so no profile write lands between this read
// and the caller's commit.
func subjectOnce(ctx context.Context, tx pgx.Tx, userID, jobID string) func() (answers.Subject, error) {
	var subject answers.Subject
	var err error
	read := false
	return func() (answers.Subject, error) {
		if !read {
			read = true
			if subject.Profile, err = (&profileStore{tx}).Profile(ctx, userID); err != nil {
				return subject, err
			}
			err = tx.QueryRow(ctx, `SELECT company FROM jobs WHERE id=$1`, jobID).Scan(&subject.Job.Company)
			if errors.Is(err, pgx.ErrNoRows) {
				err = nil
			}
		}
		return subject, err
	}
}

// closedRefusal is set when the posting closed after the entry was composed.
func closedRefusal(ctx context.Context, tx pgx.Tx, jobID string) (OutboxRefusal, error) {
	var reason string
	err := tx.QueryRow(ctx, `SELECT closed_reason FROM jobs WHERE id=$1 AND closed_at IS NOT NULL`, jobID).Scan(&reason)
	if err == nil {
		return OutboxRefusal(fmt.Sprintf("This posting has closed: %s. It can no longer be applied to.", reason)), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	return "", nil
}

// answerRefusal is why one answer of an entry for jobID does not stand reviewed
// now, or "". An answer reused from the bank, required or not, needs its bank
// answer still approved with the wording it carries; required drafts from
// either AI provider, and any such draft to a question that is the user's own,
// need a matching approved bank answer; both are read under a share lock.
// Required template wording needs a user-reviewed replacement.
// An entry prepared earlier may carry an answer the resolver no longer gives:
// on a question only the user's own answer may answer, one about the current
// employer among them, a profile fact, a
// similar answer and template wording do not stand. Neither does a similar
// answer to a question that names a place, nor a profile fact that the
// profile, read through subject, does not give to that question today. Other
// answers need nothing. A profile answer also needs a question the resolver
// would still fill from the profile, going by its label alone, and one reused
// by kind a question that has not lost its kind.
func answerRefusal(ctx context.Context, tx pgx.Tx, userID, jobID string, answer models.OutboxAnswer, subject func() (answers.Subject, error)) (OutboxRefusal, error) {
	if unlisted(answer) {
		return unlistedRefusal(answer.Label), nil
	}
	own, about := answers.OwnAnswerOnly(answer.Label, answer.Options), "work authorization, sponsorship or citizenship"
	if !own && answers.EmployerQuestion(answer.Label) {
		own, about = true, "your current employer"
	}
	// So is one the profile's work authorization statement leaves open today,
	// but for the statement itself as its answer, which ProfileGives looks up.
	open := false
	if !own && answers.AsksWorkStatement(answer.Label) {
		stored, err := subject()
		if err != nil {
			return "", err
		}
		open = answers.StatementLeavesOpen(answer.Label, stored.Profile)
	}
	switch answer.Source {
	case "cv", "cover_letter":
		// An upload takes the document itself; a text box asks a question.
		if answer.Type != ats.TypeFile && answers.AboutCurrentEmployer(answer.Label) {
			return OutboxRefusal(fmt.Sprintf("Your CV or cover letter was put in for %q, and a question about your current employer is yours to answer. Prepare this application again.", answer.Label)), nil
		}
	case answers.SourceProfile, answers.SourceBankSimilar, answers.SourceTemplate:
		if own || open && answer.Source != answers.SourceProfile {
			return OutboxRefusal(fmt.Sprintf("The answer to %q was filled in for you, and a question about %s is yours to answer. Prepare this application again.", answer.Label, about)), nil
		}
	}
	if answer.Source == answers.SourceCorrection && ownAnswer(answer) != "" {
		return OutboxRefusal(fmt.Sprintf("The answer to %q is a corrected wording, and this question takes only your own saved answer. Prepare this application again.", answer.Label)), nil
	}
	if answer.Source == answers.SourceBankSimilar && !answers.TakesSimilar(answer.Label) {
		which := "a question that names a place"
		if answers.ReadInPart(answer.Label) {
			which = "a question that asks more than the one it resembles"
		}
		return OutboxRefusal(fmt.Sprintf("The answer to %q was taken from your answer to a similar question, and %s takes only your answer to that very question. Prepare this application again.", answer.Label, which)), nil
	}
	if lostKind(answer) {
		return similarReadingRefusal(answer.Label), nil
	}
	if answer.Source == answers.SourceProfile {
		// A question a rule reads in part is refused by the look below.
		if !answers.AnswersFromProfile(answer.Label) && (!answers.ReadInPart(answer.Label) || answers.DroppedTextOnly(answer.Label)) {
			return profileReadingRefusal(answer.Label), nil
		}
		stored, err := subject()
		if err != nil {
			return "", err
		}
		if !answers.ProfileGives(answer.Label, answer.Options, answer.Type, answer.Answer, stored, answer.Selections...) {
			return OutboxRefusal(fmt.Sprintf("The answer to %q was filled in from your profile, which no longer gives this answer to this question. Prepare this application again.", answer.Label)), nil
		}
	}
	// The user's own question, one that names a place, and one a rule reads
	// only in part, take a bank answer saved for that very text only.
	own = own || open
	exact := own || !answers.TakesSimilar(answer.Label)
	if answer.Source == answers.SourceBank || answer.Source == answers.SourceBankSimilar {
		return reusedRefusal(ctx, tx, userID, jobID, answer, exact)
	}
	// A draft to a question that is the user's own needs their approval even
	// where the form does not require an answer.
	// So does one of the current employer's name, which is drafted no more.
	drafted := answer.Source == answers.SourceAI || answer.Source == answers.SourceAIBackup
	if !own && answers.Classify(answer.Label) == answers.KeyCurrentEmployer {
		own, about = true, "your current employer"
	}
	if !(own && drafted) && (!answer.Required || !answer.NeedsReview) {
		return "", nil
	}
	switch answer.Source {
	case "template":
		return OutboxRefusal(fmt.Sprintf("A required question carries template wording you have not reviewed: %q. Save your own answer to it in the answer bank, then prepare this application again.", answer.Label)), nil
	case "ai", "ai_backup":
		banked, found, err := lockedBankAnswer(ctx, tx, userID, answer.EntryID)
		if err != nil {
			return "", err
		}
		if !found || !banked.Approved {
			if !answer.Required {
				return OutboxRefusal(fmt.Sprintf("The answer to %q was drafted for you, and a question about %s is yours to answer. Prepare this application again, or approve the draft in the answer bank.", answer.Label, about)), nil
			}
			return OutboxRefusal(fmt.Sprintf("A required question carries a drafted answer you have not approved: %q. Approve it in the answer bank first.", answer.Label)), nil
		}
		if draftsAnother(banked, answer) {
			return otherQuestionRefusal(answer.Label), nil
		}
		// Drafts for several jobs can share one bank entry; approving it for
		// one of them only is no approval for the others.
		if refusal, err := reachRefusal(ctx, tx, jobID, banked, answers.SourceBank, answer.Label); err != nil || refusal != "" {
			return refusal, err
		}
		if !carriesDraft(banked, answer) {
			return OutboxRefusal(fmt.Sprintf("You changed your answer to %q after this application was prepared. Prepare it again so it carries the answer you approved.", answer.Label)), nil
		}
	}
	return "", nil
}

// draftsAnother says whether the stored draft is for another question than the
// one answer is given to, and cannot serve both. What the work authorization
// statement may leave open takes no draft for other text, whatever it says now.
func draftsAnother(banked models.AnswerEntry, answer models.OutboxAnswer) bool {
	exact := answers.OwnAnswerOnly(answer.Label, answer.Options) || answers.AsksWorkStatement(answer.Label) || ownTextOnly(answer.Label) || ownTextOnly(banked.QuestionText)
	kind, _ := answers.Carries(banked.QuestionText, answer.Label, banked.Answer, answer.Answer, answer.Options)
	return !kind || exact && !answers.SameQuestion(banked.QuestionText, answer.Label)
}

// carriesDraft says whether answer still carries the wording of its stored draft.
func carriesDraft(banked models.AnswerEntry, answer models.OutboxAnswer) bool {
	fitted, selected := banked.Answer, []string(nil)
	// One prepared before the list existed holds the draft's own text.
	if len(answer.Selections) > 0 {
		fitted, selected, _ = answers.Fit(answer.Label, banked.Answer, answer.Options, answer.Type)
	}
	return sameSent(fitted, selected, answer)
}

// refusalNotice tells the user why a refused answer took an approval back.
func refusalNotice(answer models.OutboxAnswer, refusal OutboxRefusal) string {
	switch refusal {
	case profileReadingRefusal(answer.Label):
		return ProfileAnswerNotice
	case similarReadingRefusal(answer.Label):
		return SimilarAnswerNotice
	case unlistedRefusal(answer.Label):
		return SelectionsNotice
	}
	return AnswerWithdrawnNotice
}

func profileReadingRefusal(label string) OutboxRefusal {
	return OutboxRefusal(fmt.Sprintf("The answer to %q was filled in from your profile, but the question may ask for something else. Prepare this application again.", label))
}

func similarReadingRefusal(label string) OutboxRefusal {
	return OutboxRefusal(fmt.Sprintf("The answer to %q was reused from a similar question, but the question may ask for something else. Prepare this application again.", label))
}

// unlisted reports a multi-select answer kept only as text, as entries
// prepared before contract 43 hold it: which options it means cannot be told
// for certain, and one the form lacked may have been left out of it. The
// current employer's name is one option, however it is kept.
func unlisted(answer models.OutboxAnswer) bool {
	return answer.Type == ats.TypeMultiSelect && len(answer.Selections) == 0 && models.SendsFormValue(answer) && !answers.NamesEmployer(answer.Label)
}

func unlistedRefusal(label string) OutboxRefusal {
	return OutboxRefusal(fmt.Sprintf("The answer to %q was prepared before the options it selects were kept one by one. Prepare this application again.", label))
}

// lostKind reports an answer reused by kind for a question whose key a whole
// form has taken away: the resolver gives that question nothing by kind.
func lostKind(answer models.OutboxAnswer) bool {
	return answer.Source == answers.SourceBankSimilar && answers.LosesKey(answer.Label)
}

// reusedRefusal is why an answer reused from the bank no longer stands as the
// bank answer it was taken from, or "". It is sent whether required or not, so
// it is checked either way. The wording is compared as the form takes it, the
// way the resolver fitted it, so a select still matches its option. On a
// question that is the user's own to answer or names a place (exact), the
// bank answer must also be saved for that very text, and say all the option
// it was given says.
func reusedRefusal(ctx context.Context, tx pgx.Tx, userID, jobID string, answer models.OutboxAnswer, exact bool) (OutboxRefusal, error) {
	banked, found, err := lockedBankAnswer(ctx, tx, userID, answer.EntryID)
	if err != nil {
		return "", err
	}
	if !found || !banked.Approved {
		return OutboxRefusal(fmt.Sprintf("The saved answer to %q was deleted or is no longer approved in the answer bank. Prepare this application again.", answer.Label)), nil
	}
	if refusal, err := reachRefusal(ctx, tx, jobID, banked, answer.Source, answer.Label); err != nil || refusal != "" {
		return refusal, err
	}
	fitted, selected, ok := answers.Fit(answer.Label, banked.Answer, answer.Options, answer.Type)
	lessSaid := OutboxRefusal(fmt.Sprintf("Your saved answer to %q says less than the option it was given on this form. Prepare this application again.", answer.Label))
	if answers.NamesEmployer(answer.Label) && answers.SameAnswer(answer.Answer, banked.Answer) && !answers.FitsEmployer(fitted, banked.Answer, answer.Options) {
		return lessSaid, nil
	}
	if !ok || !sameSent(fitted, selected, answer) {
		return OutboxRefusal(fmt.Sprintf("You changed your answer to %q after this application was prepared. Prepare it again so it carries the answer you saved.", answer.Label)), nil
	}
	if (exact || ownTextOnly(banked.QuestionText)) && !answers.SameQuestion(banked.QuestionText, answer.Label) {
		return otherQuestionRefusal(answer.Label), nil
	}
	kind, says := answers.Carries(banked.QuestionText, answer.Label, banked.Answer, fitted, answer.Options)
	if !kind {
		return otherQuestionRefusal(answer.Label), nil
	}
	if !says || exact && !answers.SaysSaved(fitted, banked.Answer) ||
		answers.NamesEmployer(answer.Label) && !answers.FitsEmployer(fitted, banked.Answer, answer.Options) {
		return lessSaid, nil
	}
	return "", nil
}

// ownTextOnly reports a question whose saved answer is for that very text only.
func ownTextOnly(question string) bool {
	return answers.EmployerQuestion(question) || !answers.TakesSimilar(question)
}

// otherQuestionRefusal says the bank answer carried for label was saved for a
// question of other text.
func otherQuestionRefusal(label string) OutboxRefusal {
	return OutboxRefusal(fmt.Sprintf("The saved answer used for %q was saved for a question worded differently. Prepare this application again.", label))
}

// lockedBankAnswer reads the user's bank answer id under a share lock; found
// is false when there is none, or when id is empty.
func lockedBankAnswer(ctx context.Context, tx pgx.Tx, userID, id string) (models.AnswerEntry, bool, error) {
	var banked models.AnswerEntry
	if id == "" {
		return banked, false, nil
	}
	err := tx.QueryRow(ctx, `SELECT question_text, answer, approved, scope, COALESCE(job_id::text,''), role_family, technologies, updated_at FROM answer_bank WHERE user_id=$1 AND id=$2 FOR SHARE`,
		userID, id).Scan(&banked.QuestionText, &banked.Answer, &banked.Approved, &banked.Scope, &banked.JobID, &banked.RoleFamily, &banked.Technologies, &banked.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return banked, false, nil
	}
	return banked, err == nil, err
}

// reachRefusal is why the resolver would no longer give banked to jobID as
// source, going by its scope, or "". The job's text is read as the resolver
// read it, so a reuse it allowed for a close stack still counts.
func reachRefusal(ctx context.Context, tx pgx.Tx, jobID string, banked models.AnswerEntry, source, label string) (OutboxRefusal, error) {
	if banked.Scope == models.AnswerScopeJob && banked.JobID != jobID {
		return OutboxRefusal(fmt.Sprintf("The answer to %q is approved for another job only. Approve it for this job too in the answer bank, then prepare this application again.", label)), nil
	}
	if banked.Scope != models.AnswerScopeRoleFamily {
		return "", nil
	}
	job := models.Job{ID: jobID}
	if err := tx.QueryRow(ctx, `SELECT title, description FROM jobs WHERE id=$1`, jobID).Scan(&job.Title, &job.Description); err != nil {
		return "", err
	}
	if answers.Reaches(banked, source, job) {
		return "", nil
	}
	return OutboxRefusal(fmt.Sprintf("The saved answer to %q is no longer one the answer bank offers for this job. Check its scope in the answer bank, then prepare this application again.", label)), nil
}

// sameSent says whether the bank answer, fitted as text and selected, sends
// what answer carries: the same text, or on a multi-select the same options in
// any order, compared as the lists the resolver kept. A name is one option,
// which may write it another way.
func sameSent(text string, selected []string, answer models.OutboxAnswer) bool {
	if len(answer.Selections) > 0 || answer.Type == ats.TypeMultiSelect && selected != nil {
		if answers.NamesEmployer(answer.Label) {
			return answers.SameOption(text, answer.Answer)
		}
		return answers.SameSelections(selected, answer.Selections)
	}
	return strings.TrimSpace(text) == strings.TrimSpace(answer.Answer)
}

// AnswerWithdrawnNotice explains why an approved entry went back to review
// when an answer it carries changed or lost its approval in the answer bank.
const AnswerWithdrawnNotice = "You had approved this application, but an answer it carries was changed or is no longer approved in the answer bank, so the application needs approving again."

// ProfileAnswerNotice explains why an approved entry went back to review when
// an answer it carries from the profile is to a question no longer read as
// asking for that fact.
const ProfileAnswerNotice = "You had approved this application, but an answer filled in from your profile may not be what its question asks for, so the application needs preparing again."

// SimilarAnswerNotice does the same for an answer reused by kind for a
// question that is no longer read as one of that kind.
const SimilarAnswerNotice = "You had approved this application, but an answer reused from a similar question may not be what its question asks for, so the application needs preparing again."

// SelectionsNotice does the same for an answer to a "select all that apply"
// question that does not list its options.
const SelectionsNotice = "You had approved this application, but it was prepared before the options of a \"select all that apply\" answer were kept one by one, so the application needs preparing again."

// syncAnswerApproval carries a change to one bank answer into the approved
// entries that carry it, those taken for sending but not posted yet included,
// as syncCVBlocker does for a CV: an entry whose answer no longer stands
// reviewed goes back to needs_review with a notice. It runs
// after the change has committed, one entry per transaction, locking the entry
// before the answer as approving and sending do, so it cannot deadlock with
// them; a change made while an approval holds the answer waits for it, and
// this then finds the entry approved. The sender checks every entry again
// before it goes, so a failure here is logged rather than undoing the change.
func (s *Store) syncAnswerApproval(ctx context.Context, userID, answerID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	rows, err := s.DB.Query(ctx, `SELECT id FROM application_outbox
		WHERE user_id=$1 AND `+approvalStands+` AND answers @> jsonb_build_array(jsonb_build_object('entry_id',$2::text))`,
		userID, answerID)
	var ids []string
	if err == nil {
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err != nil {
		slog.Warn("could not find the approved applications carrying a changed answer", "answer_id", answerID, "error", err)
		return
	}
	for _, id := range ids {
		if err := s.reviewAnswerApproval(ctx, userID, id, answerID); err != nil {
			slog.Warn("could not carry an answer's change into an approved application", "entry_id", id, "answer_id", answerID, "error", err)
		}
	}
}

// reviewAnswerApproval sends one approved entry back to review when an answer
// it carries from answerID no longer stands reviewed.
func (s *Store) reviewAnswerApproval(ctx context.Context, userID, id, answerID string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, profileReadLockSQL, userID); err != nil {
		return err
	}
	entry, err := scanOutbox(tx.QueryRow(ctx, `SELECT `+outboxColumns+` FROM application_outbox
		WHERE user_id=$1 AND id=$2 AND `+approvalStands+` FOR UPDATE`, userID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // posted, recomposed or cancelled meanwhile
	}
	if err != nil {
		return err
	}
	for _, answer := range entry.Answers {
		if answer.EntryID != answerID {
			continue
		}
		refusal, err := answerRefusal(ctx, tx, userID, entry.JobID, answer, subjectOnce(ctx, tx, userID, entry.JobID))
		if err != nil {
			return err
		}
		if refusal == "" {
			continue
		}
		if err := returnToReview(ctx, tx, userID, id, refusalNotice(answer, refusal)); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	return nil
}

// returnToReview takes an entry's approval back, with a notice saying why. The
// caller holds the entry's row.
func returnToReview(ctx context.Context, tx pgx.Tx, userID, id, notice string) error {
	_, err := tx.Exec(ctx, `UPDATE application_outbox SET status='needs_review', approved_at=NULL,
			notices=array_append(array_remove(notices,$3),$3), updated_at=now()
		WHERE user_id=$1 AND id=$2`, userID, id, notice)
	return err
}

// CancelOutboxEntry drops an entry from the queue. A sent one is history and
// stays as it is, and one being sent can no longer be stopped.
func (s *Store) CancelOutboxEntry(ctx context.Context, userID, id string) (models.OutboxEntry, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	defer tx.Rollback(ctx)
	cancelled, err := scanOutbox(tx.QueryRow(ctx, `SELECT `+outboxColumns+` FROM application_outbox WHERE user_id=$1 AND id=$2 FOR UPDATE`, userID, id))
	if err != nil {
		return models.OutboxEntry{}, err
	}
	switch cancelled.Status {
	case models.OutboxSent:
		return models.OutboxEntry{}, OutboxRefusal("This application has already been sent.")
	case models.OutboxSending:
		return models.OutboxEntry{}, sendingRefusal
	case models.OutboxCancelled:
		// Asked again: it happened once, when it did.
	default:
		if cancelled, err = scanOutbox(tx.QueryRow(ctx, `UPDATE application_outbox
			SET status='cancelled', updated_at=now() WHERE user_id=$1 AND id=$2 RETURNING `+outboxColumns, userID, id)); err != nil {
			return models.OutboxEntry{}, err
		}
		if err := recordEvent(ctx, tx, userID, cancelled.ApplicationID, eventCancelled, eventData{Actor: actorOf(ctx)}); err != nil {
			return models.OutboxEntry{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return models.OutboxEntry{}, err
	}
	return s.withJob(ctx, userID, cancelled), nil
}

// withJob attaches the job an entry is for, since a queue entry is unreadable
// without it, and the summary of the CV it carries, as OutboxEntry reads them.
func (s *Store) withJob(ctx context.Context, userID string, entry models.OutboxEntry) models.OutboxEntry {
	entry.Job = s.outboxJob(ctx, userID, entry.JobID)
	s.describeOutboxCVs(ctx, userID, entry.Job)
	return s.withCV(ctx, userID, s.withCorrections(ctx, userID, entry))
}

// withCV attaches the summary of the CV an entry carries, as the outbox lists
// read it. It runs after the write it reports on (a compose, an approval, a
// cancellation) has happened, so a failed lookup leaves the summary out and is
// logged, rather than turning that answer into an error.
func (s *Store) withCV(ctx context.Context, userID string, entry models.OutboxEntry) models.OutboxEntry {
	if entry.CVDocumentID == "" {
		return entry
	}
	var cv cvSummary
	err := s.DB.QueryRow(ctx, `SELECT `+outboxCVColumns+` FROM cv_documents c WHERE c.user_id=$1 AND c.id=$2`,
		userID, entry.CVDocumentID).Scan(cv.dest()...)
	switch {
	case err == nil:
		entry.CV = cv.summary()
	case !errors.Is(err, pgx.ErrNoRows):
		slog.Warn("could not read the CV summary of an outbox entry", "entry_id", entry.ID, "error", err)
	}
	// No row: the CV was deleted, or is not the user's, so no summary.
	return entry
}

func (s *Store) DeleteOutboxEntry(ctx context.Context, userID, id string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM application_outbox WHERE user_id=$1 AND id=$2`, userID, id)
	return err
}
