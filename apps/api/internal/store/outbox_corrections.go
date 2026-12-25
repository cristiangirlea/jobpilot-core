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
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/answers"
	"jobpilot/core/api/internal/ats"
	"jobpilot/core/api/internal/models"
)

// Bounds of a proposed correction, in characters.
const (
	maxCorrectedLetter = 10000
	maxCorrectedAnswer = 5000
	maxCorrectionBasis = 1000
	// shownCorrections bounds what an entry shows of its corrections.
	shownCorrections = 30
)

var (
	// ErrOutboxCorrectionStale refuses a proposal or a decision made on an
	// entry that changed since.
	ErrOutboxCorrectionStale = errors.New("This application changed since you read it, so nothing was changed. Read it again.")
	// ErrOutboxCorrected refuses a preparation that began before the user
	// decided about a correction.
	ErrOutboxCorrected = errors.New("You accepted or took back a correction to this application while it was being prepared. Prepare it again to use it.")
	// ErrCorrectionNotFound is a correction the entry does not have.
	ErrCorrectionNotFound = errors.New("That correction does not exist.")
)

// CorrectionInvalid is what is wrong with a proposal: the caller's to fix.
type CorrectionInvalid string

func (e CorrectionInvalid) Error() string { return string(e) }

// CorrectionWithdrawnNotice explains an approval lost to a decision about a correction.
const CorrectionWithdrawnNotice = "You had approved this application. Changing its wording withdrew that approval, so it needs approving again."

// CorrectionTakenBackBlocker holds back an entry still carrying wording the
// user no longer wants, until it is prepared again.
const CorrectionTakenBackBlocker = "You stopped using a corrected wording this application still carries. Prepare it again to replace it."

// UnansweredBlocker is the blocker of a required question without an answer.
func UnansweredBlocker(label string) string {
	return fmt.Sprintf("A required question has no answer yet: %q", label)
}

// CorrectionProposal is wording proposed for the cover letter, or for the
// answer in Field, of an entry read at Version. Replaces names the pending
// proposal for the same text it takes the place of. ByAgent says an agent wrote
// it, also one that signed in as the user.
type CorrectionProposal struct {
	Version     int64
	CoverLetter string
	Field       string
	Answer      string
	Basis       string
	Replaces    string
	ByAgent     bool
}

const correctionColumns = `id,target,field,label,before,wording,selections,basis,proposed_by,status,entry_version,created_at,accepted_at,decided_at`

func scanCorrection(row pgx.CollectableRow) (models.OutboxCorrection, error) {
	var x models.OutboxCorrection
	err := row.Scan(&x.ID, &x.Target, &x.Field, &x.Label, &x.Before, &x.Text, &x.Selections, &x.Basis, &x.ProposedBy, &x.Status, &x.Version, &x.CreatedAt, &x.AcceptedAt, &x.DecidedAt)
	return x, err
}

// ownAnswer is why a question takes no proposed answer, or "": it is the
// applicant's to answer, or its field holds a document.
func ownAnswer(answer models.OutboxAnswer) string {
	switch answer.Source {
	case "declaration", "personal", "upload":
		return fmt.Sprintf("%q is for the applicant alone to answer, on the employer's form.", answer.Label)
	case "cv", "cover_letter":
		return fmt.Sprintf("%q takes the application's CV or cover letter, not an answer.", answer.Label)
	}
	if answer.Type == ats.TypeFile {
		return fmt.Sprintf("%q takes a file, not an answer.", answer.Label)
	}
	if answers.OwnAnswerOnly(answer.Label, answer.Options) || answers.EmployerQuestion(answer.Label) || answers.NamesEmployer(answer.Label) || !answers.TakesSimilar(answer.Label) {
		return fmt.Sprintf("%q is a question only the applicant's own saved answer may answer. They can save one on the Answers page.", answer.Label)
	}
	return ""
}

// fitCorrection is wording as the question takes it, or what is wrong with it.
// A choice is taken only in the option's own words.
func fitCorrection(answer models.OutboxAnswer, wording string, limit int) (text string, selections []string, problem string) {
	if problem = ownAnswer(answer); problem != "" {
		return "", nil, problem
	}
	if limit > 0 && utf8.RuneCountInString(wording) > limit {
		return "", nil, fmt.Sprintf("The form takes at most %d characters for %q.", limit, answer.Label)
	}
	choice := answer.Type == ats.TypeSelect || answer.Type == ats.TypeMultiSelect || len(answer.Options) > 0
	if choice && len(answer.Options) == 0 {
		return "", nil, fmt.Sprintf("The options of %q are not known, so no answer to it can be proposed.", answer.Label)
	}
	text, selections, ok := answers.Fit(answer.Label, wording, answer.Options, answer.Type)
	if !ok || choice && answer.Type != ats.TypeMultiSelect && !answers.SameOption(text, wording) {
		return "", nil, fmt.Sprintf("%q takes only its own options, in their exact words: %s.", answer.Label, strings.Join(answer.Options, "; "))
	}
	return text, selections, ""
}

// KeepCorrection is answer with the wording the user accepted for its field,
// and false when the form asks something else there now.
func KeepCorrection(answer models.OutboxAnswer, correction models.OutboxCorrection, limit int) (models.OutboxAnswer, bool) {
	if !answers.SameQuestion(correction.Label, answer.Label) {
		return answer, false
	}
	text, selections, problem := fitCorrection(answer, correction.Text, limit)
	if problem != "" || text != correction.Text || !slices.Equal(selections, correction.Selections) {
		return answer, false
	}
	answer.Answer, answer.Selections, answer.Source = text, selections, answers.SourceCorrection
	answer.NeedsReview, answer.EntryID = false, ""
	return answer, true
}

// fieldLimit is the length the form states for a field, or 0.
func fieldLimit(entry models.OutboxEntry, field string) int {
	fields, _ := entry.Form["fields"].([]any)
	for _, f := range fields {
		if f, ok := f.(map[string]any); ok && f["name"] == field {
			limit, _ := f["max_length"].(float64)
			return int(limit)
		}
	}
	return 0
}

// carriedWording is the text a correction is for, as the entry carries it.
func carriedWording(entry models.OutboxEntry, target, field string) (text, label string, ok bool) {
	if target == models.CorrectionLetter {
		return entry.CoverLetter, "", true
	}
	i := slices.IndexFunc(entry.Answers, func(a models.OutboxAnswer) bool { return a.Field == field })
	if i < 0 {
		return "", "", false
	}
	return entry.Answers[i].Answer, entry.Answers[i].Label, true
}

func checkText(name, text string, limit int) error {
	switch {
	case text == "":
		return CorrectionInvalid(name + " is empty.")
	case utf8.RuneCountInString(text) > limit:
		return CorrectionInvalid(fmt.Sprintf("%s is longer than %d characters.", name, limit))
	case !utf8.ValidString(text) || strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }):
		return CorrectionInvalid(name + " holds characters that are not text.")
	}
	return nil
}

// tidy trims a text and gives it plain line ends.
func tidy(text string) string { return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")) }

// openEntry reads an entry that can still be changed, and holds its row. The
// account's lock comes first, as everywhere, so deleting it waits its turn.
func openEntry(ctx context.Context, tx pgx.Tx, userID, id string, version int64) (models.OutboxEntry, error) {
	if _, err := tx.Exec(ctx, profileReadLockSQL, userID); err != nil {
		return models.OutboxEntry{}, err
	}
	entry, err := scanOutbox(tx.QueryRow(ctx, `SELECT `+outboxColumns+` FROM application_outbox WHERE user_id=$1 AND id::text=$2 FOR UPDATE`, userID, id))
	if err != nil {
		return entry, err
	}
	switch entry.Status {
	case models.OutboxNeedsReview, models.OutboxReady, models.OutboxApproved:
	case models.OutboxSent:
		return entry, OutboxRefusal("This application has already been sent.")
	case models.OutboxSending:
		return entry, OutboxRefusal(ErrOutboxSending.Error())
	default:
		return entry, OutboxRefusal(fmt.Sprintf("This application is %s. Prepare it again to correct it.", entry.Status))
	}
	if entry.Version != version {
		return entry, ErrOutboxCorrectionStale
	}
	refusal, err := matchRefusal(ctx, tx, userID, entry.JobID)
	if err == nil && refusal != "" {
		err = refusal
	}
	return entry, err
}

// ProposeCorrection stores wording for the user to accept or decline. The
// application itself, and an approval it has, stay as they are.
func (s *Store) ProposeCorrection(ctx context.Context, userID, id string, in CorrectionProposal) (models.OutboxEntry, error) {
	letter, wording, basis := in.Field == "", tidy(in.CoverLetter), tidy(in.Basis)
	if letter == (wording == "") || letter && in.Answer != "" {
		return models.OutboxEntry{}, CorrectionInvalid("Propose either a cover letter, or one form field with its answer.")
	}
	target, name, limit := models.CorrectionLetter, "The cover letter", maxCorrectedLetter
	if !letter {
		target, name, limit, wording = models.CorrectionAnswer, "The answer", maxCorrectedAnswer, tidy(in.Answer)
	}
	if err := errors.Join(checkText(name, wording, limit), checkText("The basis", basis, maxCorrectionBasis)); err != nil {
		return models.OutboxEntry{}, CorrectionInvalid(err.Error())
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	defer tx.Rollback(ctx)
	entry, err := openEntry(ctx, tx, userID, id, in.Version)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	before, label, found := carriedWording(entry, target, in.Field)
	if !found {
		return models.OutboxEntry{}, CorrectionInvalid(fmt.Sprintf("The form has no field %q. Use the field of one of the application's answers.", in.Field))
	}
	selections := []string{}
	if !letter {
		i := slices.IndexFunc(entry.Answers, func(a models.OutboxAnswer) bool { return a.Field == in.Field })
		fitted, chosen, problem := fitCorrection(entry.Answers[i], wording, fieldLimit(entry, in.Field))
		if problem != "" {
			return models.OutboxEntry{}, CorrectionInvalid(problem)
		}
		wording, selections = fitted, append(selections, chosen...)
	}
	if wording == before {
		return models.OutboxEntry{}, CorrectionInvalid("The application already carries that wording.")
	}
	var pending string
	err = tx.QueryRow(ctx, `SELECT id::text FROM outbox_corrections WHERE outbox_id=$1 AND target=$2 AND field=$3 AND status='pending'`, entry.ID, target, in.Field).Scan(&pending)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return models.OutboxEntry{}, err
	}
	if pending != in.Replaces {
		return models.OutboxEntry{}, OutboxRefusal("Another correction to this text is waiting, or the one to replace no longer is. Read the application again, and name the waiting one to replace it.")
	}
	if pending != "" {
		if _, err := tx.Exec(ctx, `UPDATE outbox_corrections SET status='replaced', decided_at=now() WHERE id=$1`, pending); err != nil {
			return models.OutboxEntry{}, err
		}
	}
	by := "agent"
	if actorOf(ctx) == "user" && !in.ByAgent {
		by = "user"
	}
	var proposed string
	if err := tx.QueryRow(ctx, `INSERT INTO outbox_corrections(user_id,outbox_id,target,field,label,before,wording,selections,basis,proposed_by,entry_version)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id::text`, userID, entry.ID, target, in.Field, label, before, wording, selections, basis, by, entry.Version).Scan(&proposed); err != nil {
		return models.OutboxEntry{}, err
	}
	if err := recordEvent(ctx, tx, userID, entry.ApplicationID, eventProposed, eventData{Actor: by, Reason: correctionSubject(target), Correction: proposed}); err != nil {
		return models.OutboxEntry{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return models.OutboxEntry{}, err
	}
	return s.withJob(ctx, userID, entry), nil
}

// correctionSubject is what a correction is about, without the employer's
// question: the timeline shows no text from outside.
func correctionSubject(target string) string {
	if target == models.CorrectionLetter {
		return "Cover letter"
	}
	return "An answer to the form"
}

// DecideCorrection puts a pending correction's wording into the application,
// or declines it. Declining one already accepted stops using it: the
// application waits to be prepared again. Any change of the application
// withdraws its approval and raises its version, so an approval given for the
// text before cannot release this one.
func (s *Store) DecideCorrection(ctx context.Context, userID, id, correctionID string, version int64, accept bool) (models.OutboxEntry, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	defer tx.Rollback(ctx)
	entry, err := openEntry(ctx, tx, userID, id, version)
	if err != nil {
		return models.OutboxEntry{}, err
	}
	rows, _ := tx.Query(ctx, `SELECT `+correctionColumns+` FROM outbox_corrections WHERE outbox_id=$1 AND id::text=$2`, entry.ID, correctionID)
	correction, err := pgx.CollectExactlyOneRow(rows, scanCorrection)
	if errors.Is(err, pgx.ErrNoRows) {
		return models.OutboxEntry{}, ErrCorrectionNotFound
	}
	if err != nil {
		return models.OutboxEntry{}, err
	}
	open := correction.Status == models.CorrectionPending
	if !open && (accept || correction.Status != models.CorrectionAccepted) {
		return models.OutboxEntry{}, OutboxRefusal(fmt.Sprintf("This correction is already %s.", correction.Status))
	}
	status, kind := models.CorrectionDeclined, eventDeclined
	if accept {
		status, kind = models.CorrectionAccepted, eventAccepted
		if err := useCorrection(&entry, correction); err != nil {
			return models.OutboxEntry{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE outbox_corrections SET status='replaced', decided_at=now() WHERE outbox_id=$1 AND target=$2 AND field=$3 AND status='accepted'`,
			entry.ID, correction.Target, correction.Field); err != nil {
			return models.OutboxEntry{}, err
		}
	} else if !open {
		kind = eventTakenBack
		entry.Blockers = append(slices.DeleteFunc(entry.Blockers, func(b string) bool { return b == CorrectionTakenBackBlocker }), CorrectionTakenBackBlocker)
	}
	if _, err := tx.Exec(ctx, `UPDATE outbox_corrections SET status=$2, decided_at=clock_timestamp(), accepted_at=CASE WHEN $3 THEN clock_timestamp() ELSE accepted_at END WHERE id=$1`, correction.ID, status, accept); err != nil {
		return models.OutboxEntry{}, err
	}
	// Before what it changes, so that it comes first on the timeline.
	if err := recordEvent(ctx, tx, userID, entry.ApplicationID, kind, eventData{Actor: actorOf(ctx), Reason: correctionSubject(correction.Target), Correction: correction.ID}); err != nil {
		return models.OutboxEntry{}, err
	}
	if accept || !open {
		if entry, err = saveCorrected(ctx, tx, userID, entry); err != nil {
			return models.OutboxEntry{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return models.OutboxEntry{}, err
	}
	return s.withJob(ctx, userID, entry), nil
}

// useCorrection puts the wording into entry, unless the text it corrects is
// no longer the one it was proposed against.
func useCorrection(entry *models.OutboxEntry, correction models.OutboxCorrection) error {
	now, _, found := carriedWording(*entry, correction.Target, correction.Field)
	if !found || now != correction.Before {
		return OutboxRefusal("The text this correction was written for has changed since. Decline it, and ask for a new one if you still want it.")
	}
	if correction.Target == models.CorrectionLetter {
		entry.CoverLetter, entry.CoverLetterSource = correction.Text, answers.SourceCorrection
		return nil
	}
	i := slices.IndexFunc(entry.Answers, func(a models.OutboxAnswer) bool { return a.Field == correction.Field })
	fixed, ok := KeepCorrection(entry.Answers[i], correction, fieldLimit(*entry, correction.Field))
	if !ok {
		return OutboxRefusal(fmt.Sprintf("The form no longer takes this answer to %q. Decline the correction.", correction.Label))
	}
	entry.Answers[i] = fixed
	// Two questions may share one text; the blocker goes with the last of them.
	if !slices.ContainsFunc(entry.Answers, func(a models.OutboxAnswer) bool {
		return a.Label == fixed.Label && a.Required && strings.TrimSpace(a.Answer) == ""
	}) {
		entry.Blockers = slices.DeleteFunc(entry.Blockers, func(b string) bool { return b == UnansweredBlocker(fixed.Label) })
	}
	return nil
}

// saveCorrected writes a changed entry back for review.
func saveCorrected(ctx context.Context, tx pgx.Tx, userID string, entry models.OutboxEntry) (models.OutboxEntry, error) {
	if entry.ApprovedAt != nil {
		entry.Notices = append(slices.DeleteFunc(entry.Notices, func(n string) bool { return n == CorrectionWithdrawnNotice }), CorrectionWithdrawnNotice)
	}
	status, review := models.OutboxReady, 0
	if len(entry.Blockers) > 0 {
		status = models.OutboxNeedsReview
	}
	for _, answer := range entry.Answers {
		if answer.NeedsReview {
			review++
		}
	}
	raw, err := json.Marshal(entry.Answers)
	if err != nil {
		return entry, err
	}
	return scanOutbox(tx.QueryRow(ctx, `UPDATE application_outbox SET cover_letter=$3, cover_letter_source=$4, answers=$5, blockers=$6, notices=$7,
			needs_review=$8, status=$9, approved_at=NULL, version=version+1, updated_at=now()
		WHERE user_id=$1 AND id=$2 RETURNING `+outboxColumns,
		userID, entry.ID, entry.CoverLetter, entry.CoverLetterSource, raw, entry.Blockers, entry.Notices, review, status))
}

// AcceptedCorrection is wording the user accepted for an application. Outdated
// is one accepted before the profile was last corrected.
type AcceptedCorrection struct {
	models.OutboxCorrection
	Outdated bool
}

// AcceptedCorrections are the corrections a new preparation of the job's
// application takes over.
func (s *Store) AcceptedCorrections(ctx context.Context, userID, jobID string, factsAsOf *time.Time) ([]AcceptedCorrection, error) {
	rows, _ := s.DB.Query(ctx, `SELECT `+correctionColumns+` FROM outbox_corrections
		WHERE status='accepted' AND outbox_id=(SELECT id FROM application_outbox WHERE user_id=$1 AND job_id=$2) ORDER BY created_at, id`, userID, jobID)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (AcceptedCorrection, error) {
		x, err := scanCorrection(row)
		return AcceptedCorrection{x, factsAsOf != nil && x.AcceptedAt != nil && x.AcceptedAt.Before(*factsAsOf)}, err
	})
}

// settleCorrections follows a new preparation: accepted wording it left out,
// and proposals for a text it changed, are no longer open.
func settleCorrections(ctx context.Context, tx pgx.Tx, entry models.OutboxEntry, dropped []string) error {
	rows, _ := tx.Query(ctx, `SELECT `+correctionColumns+` FROM outbox_corrections WHERE outbox_id=$1 AND status='pending'`, entry.ID)
	pending, err := pgx.CollectRows(rows, scanCorrection)
	if err != nil {
		return err
	}
	over := slices.Clone(dropped)
	for _, x := range pending {
		if now, label, found := carriedWording(entry, x.Target, x.Field); !found || now != x.Before || label != x.Label {
			over = append(over, x.ID)
		}
	}
	_, err = tx.Exec(ctx, `UPDATE outbox_corrections SET status='replaced', decided_at=now() WHERE outbox_id=$1 AND id::text=ANY($2) AND status IN ('pending','accepted')`, entry.ID, over)
	return err
}

// checkCorrections refuses a preparation when the corrections that stand
// accepted are not those it knew of.
func checkCorrections(ctx context.Context, tx pgx.Tx, userID, jobID string, known []string) error {
	var same bool
	err := tx.QueryRow(ctx, `SELECT coalesce(array_agg(c.id::text ORDER BY c.id::text), '{}') = ARRAY(SELECT unnest($3::text[]) ORDER BY 1)
		FROM outbox_corrections c JOIN application_outbox o ON o.id=c.outbox_id WHERE o.user_id=$1 AND o.job_id=$2 AND c.status='accepted'`, userID, jobID, known).Scan(&same)
	if err == nil && !same {
		return ErrOutboxCorrected
	}
	return err
}

// correctionsOf reads the latest corrections of entries, those that wait or
// stand accepted first.
func (s *Store) correctionsOf(ctx context.Context, userID string, ids ...string) (map[string][]models.OutboxCorrection, error) {
	out := map[string][]models.OutboxCorrection{}
	rows, err := s.DB.Query(ctx, `SELECT outbox_id::text, `+correctionColumns+` FROM (
			SELECT *, row_number() OVER (PARTITION BY outbox_id ORDER BY status IN ('pending','accepted') DESC, created_at DESC, id) AS place
			FROM outbox_corrections WHERE user_id=$1 AND outbox_id::text=ANY($2)) c
		WHERE place<=$3 OR status IN ('pending','accepted') ORDER BY outbox_id, place`, userID, ids, shownCorrections)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var of string
		var x models.OutboxCorrection
		if err := rows.Scan(&of, &x.ID, &x.Target, &x.Field, &x.Label, &x.Before, &x.Text, &x.Selections, &x.Basis, &x.ProposedBy, &x.Status, &x.Version, &x.CreatedAt, &x.AcceptedAt, &x.DecidedAt); err != nil {
			return nil, err
		}
		out[of] = append(out[of], x)
	}
	return out, rows.Err()
}

// withCorrections attaches an entry's corrections after a write that has
// happened, so a failed read is logged rather than returned.
func (s *Store) withCorrections(ctx context.Context, userID string, entry models.OutboxEntry) models.OutboxEntry {
	found, err := s.correctionsOf(ctx, userID, entry.ID)
	if err != nil {
		slog.Warn("could not read the corrections of an outbox entry", "entry_id", entry.ID, "error", err)
	}
	entry.Corrections = found[entry.ID]
	return entry
}
