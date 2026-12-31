package store

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/models"
)

const answerColumns = `id,question_key,question_text,question_normalized,answer,role_family,scope,COALESCE(job_id::text,''),technologies,source,approved,usage_count,created_at,updated_at,last_used_at`

// ErrAnswerScopeNeedsJob is returned when an answer is narrowed to one job
// without saying which.
var ErrAnswerScopeNeedsJob = errors.New("An answer for one job only needs the job it is for.")

// ErrAnswerChanged refuses a review of an answer stored again since it was read.
var ErrAnswerChanged = errors.New("This answer changed since you read it, so nothing was approved. Check it as it is now.")

// ErrDraftMoved refuses the approval of a draft for an application that no
// longer carries it as it was read.
var ErrDraftMoved = errors.New("This application changed since you read it, so nothing was approved. Check it as it is now.")

// CarriedIn names a prepared application, the version of it the user read, and
// the field that carries an answer there.
type CarriedIn struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Field   string `json:"field"`
}

// ErrAnswerScopeTaken is returned when the scope an answer is moved to already
// holds an answer to the same question.
var ErrAnswerScopeTaken = errors.New("You already have an answer to this question for that scope. Edit or delete that one instead.")

// answerJobColumn is the job a job-only answer is for, when it is one of the
// user's own. A rejected one goes without its slug, which is made from the
// apply URL that is withheld then.
const answerJobColumn = `(SELECT jsonb_build_object('id',j.id,'slug',CASE WHEN m.rejected THEN '' ELSE j.slug END,'title',j.title,'company',j.company)
	FROM jobs j JOIN effective_job_matches m ON m.job_id=j.id AND m.user_id=answer_bank.user_id
	WHERE j.id=answer_bank.job_id AND answer_bank.scope='job')`

// scanAnswer reads answerColumns, and into more what follows them.
func scanAnswer(row pgx.Row, more ...any) (models.AnswerEntry, error) {
	var entry models.AnswerEntry
	err := row.Scan(append([]any{&entry.ID, &entry.QuestionKey, &entry.QuestionText, &entry.QuestionNormalized, &entry.Answer,
		&entry.RoleFamily, &entry.Scope, &entry.JobID, &entry.Technologies, &entry.Source, &entry.Approved, &entry.UsageCount,
		&entry.CreatedAt, &entry.UpdatedAt, &entry.LastUsedAt}, more...)...)
	return entry, err
}

// narrowestFirst orders answers by scope, $3 being the role family asked for.
const narrowestFirst = `CASE WHEN scope='job' THEN 0 WHEN scope='role_family' AND role_family=$3 THEN 1 WHEN scope='role_family' THEN 2 ELSE 3 END,
			usage_count DESC`

// FindAnswer looks up a previously stored answer to this exact question for
// one job: an approved one before a draft, and among those the narrowest
// scope: an answer for this job only, then one for its role family, then a
// role-family answer filed under "general" (which has always served every
// family), then one for every job.
func (s *Store) FindAnswer(ctx context.Context, userID, normalized, roleFamily, jobID string) (models.AnswerEntry, bool, error) {
	entry, err := scanAnswer(s.DB.QueryRow(ctx, `SELECT `+answerColumns+` FROM answer_bank
		WHERE user_id=$1 AND question_normalized=$2 AND (
			(scope='job' AND job_id::text=$4) OR
			(scope='role_family' AND role_family IN ($3,'general','')) OR
			scope='global')
		ORDER BY approved DESC, `+narrowestFirst+` LIMIT 1`, userID, normalized, roleFamily, jobID))
	if errors.Is(err, pgx.ErrNoRows) {
		return models.AnswerEntry{}, false, nil
	}
	if err != nil {
		return models.AnswerEntry{}, false, err
	}
	return entry, true, nil
}

// ApprovedAnswers lists every approved answer FindAnswer chooses from, in the
// same order, so the resolver can pick the one saved for a question's text.
func (s *Store) ApprovedAnswers(ctx context.Context, userID, normalized, roleFamily, jobID string) ([]models.AnswerEntry, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+answerColumns+` FROM answer_bank
		WHERE user_id=$1 AND question_normalized=$2 AND approved AND (
			(scope='job' AND job_id::text=$4) OR
			(scope='role_family' AND role_family IN ($3,'general','')) OR
			scope='global')
		ORDER BY `+narrowestFirst, userID, normalized, roleFamily, jobID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (models.AnswerEntry, error) { return scanAnswer(row) })
}

// CandidateAnswers returns approved answers to the same canonical question,
// which the resolver then ranks by role family and technology overlap. Only
// approved rows are returned, so an unreviewed draft can never be reused, and
// an answer for one job only is returned for that job alone. The limit applies
// to each scope separately, the role family's own answers first, so many
// answers in one scope cannot crowd out another. An answer to a German question
// about how the candidate found the employer may have been saved without a key,
// before such wordings were read; those all come along, outside the limit, since
// the resolver decides from their text.
func (s *Store) CandidateAnswers(ctx context.Context, userID, questionKey, roleFamily, jobID string, limit int) ([]models.AnswerEntry, error) {
	if questionKey == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := s.DB.Query(ctx, `SELECT `+answerColumns+` FROM (
			SELECT *, row_number() OVER (PARTITION BY scope, question_key='' ORDER BY role_family=$5 DESC, usage_count DESC, updated_at DESC) AS n
			FROM answer_bank
			WHERE user_id=$1 AND (question_key=$2 OR question_key='' AND $2='referral_source' AND question_normalized ~ '^(wo|wie|wodurch|woher) (bist|sind|hast|haben|kennst|kennen) (du|sie) .*(uns|geworden|erfahren|geh.{0,2}rt)$') AND approved AND (scope<>'job' OR job_id::text=$4)) candidates
		WHERE n <= $3 OR question_key='' ORDER BY usage_count DESC, updated_at DESC`, userID, questionKey, limit, jobID, roleFamily)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return collectAnswers(rows)
}

// spaces is what strings.TrimSpace removes, for btrim, which removes only the
// plain space by default.
const spaces = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// sameWording compares the stored answer with the new one in SQL; trim is the
// parameter that holds spaces. The API trims what a client sends, so the spaces
// around the stored text do not count.
func sameWording(answer, trim string) string {
	return `btrim(answer_bank.answer, ` + trim + `)=btrim(` + answer + `, ` + trim + `)`
}

// SaveAnswer inserts or replaces the answer for a question in one scope: per
// role family by default, as before scopes existed. It is the user's own save,
// so the approval is what entry says, also when the wording is already stored.
// The same wording keeps its source: only an edit makes the user its author.
// Approved applications carrying the answer follow the change
// (syncAnswerApproval).
func (s *Store) SaveAnswer(ctx context.Context, userID string, entry models.AnswerEntry) (models.AnswerEntry, error) {
	return s.saveAnswer(ctx, userID, entry, false)
}

// ErrAnswerKept is returned when a generated draft would replace an approved
// answer of other wording: the draft is not stored.
var ErrAnswerKept = errors.New("an approved answer with other wording is kept")

// SaveDraftAnswer is SaveAnswer for a generated draft, which decides nothing
// for the user: wording already stored keeps its approval and the question it
// was approved for, and an approved answer of other wording stays as it is
// (ErrAnswerKept).
func (s *Store) SaveDraftAnswer(ctx context.Context, userID string, entry models.AnswerEntry) (models.AnswerEntry, error) {
	return s.saveAnswer(ctx, userID, entry, true)
}

func (s *Store) saveAnswer(ctx context.Context, userID string, entry models.AnswerEntry, draft bool) (models.AnswerEntry, error) {
	if entry.RoleFamily == "" {
		entry.RoleFamily = "general"
	}
	if entry.Scope == "" {
		entry.Scope = models.AnswerScopeRoleFamily
	}
	if entry.Scope == models.AnswerScopeJob && entry.JobID == "" {
		return models.AnswerEntry{}, ErrAnswerScopeNeedsJob
	}
	if entry.Technologies == nil {
		entry.Technologies = []string{}
	}
	same := sameWording("EXCLUDED.answer", "$13")
	saved, err := scanAnswer(s.DB.QueryRow(ctx, `INSERT INTO answer_bank
		(user_id,question_key,question_text,question_normalized,answer,role_family,scope,job_id,technologies,source,approved)
		VALUES($1,$2,$3,$4,$5,$6,$7,NULLIF($8,'')::uuid,$9,$10,$11)
		ON CONFLICT (user_id,question_normalized,scope_key) DO UPDATE SET
			answer=EXCLUDED.answer,
			question_text=CASE WHEN $12 AND answer_bank.approved THEN answer_bank.question_text ELSE EXCLUDED.question_text END,
			question_key=CASE WHEN $12 AND answer_bank.approved THEN answer_bank.question_key ELSE EXCLUDED.question_key END,
			role_family=EXCLUDED.role_family,
			job_id=COALESCE(EXCLUDED.job_id,answer_bank.job_id),
			technologies=EXCLUDED.technologies,
			source=CASE WHEN `+same+` THEN answer_bank.source ELSE EXCLUDED.source END,
			approved=CASE WHEN $12 AND `+same+` THEN answer_bank.approved ELSE EXCLUDED.approved END,
			updated_at=now()
		WHERE NOT ($12 AND answer_bank.approved AND NOT `+same+`)
		RETURNING `+answerColumns,
		userID, entry.QuestionKey, entry.QuestionText, entry.QuestionNormalized, entry.Answer,
		entry.RoleFamily, entry.Scope, entry.JobID, entry.Technologies, entry.Source, entry.Approved, draft, spaces))
	if draft && errors.Is(err, pgx.ErrNoRows) {
		return models.AnswerEntry{}, ErrAnswerKept
	}
	if err == nil {
		s.syncAnswerApproval(ctx, userID, saved.ID)
	}
	return saved, err
}

// TouchAnswer records that an answer was actually used, which feeds the ranking
// of competing answers for the same question.
func (s *Store) TouchAnswer(ctx context.Context, userID, id string) error {
	_, err := s.DB.Exec(ctx, `UPDATE answer_bank SET usage_count=usage_count+1,last_used_at=now() WHERE user_id=$1 AND id=$2`, userID, id)
	return err
}

// ListAnswers returns the user's answer bank. status is "pending", "approved",
// or anything else for all.
func (s *Store) ListAnswers(ctx context.Context, userID, status string) ([]models.AnswerEntry, error) {
	query := `SELECT ` + answerColumns + `,` + answerJobColumn + ` FROM answer_bank WHERE user_id=$1`
	switch status {
	case "pending":
		query += ` AND NOT approved`
	case "approved":
		query += ` AND approved`
	}
	rows, err := s.DB.Query(ctx, query+` ORDER BY approved, updated_at DESC LIMIT 500`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.AnswerEntry{}
	for rows.Next() {
		var job *models.AnswerJob
		entry, err := scanAnswer(rows, &job)
		if err != nil {
			return nil, err
		}
		entry.Job = job
		out = append(out, entry)
	}
	return out, rows.Err()
}

// UpdateAnswer edits and/or approves one entry. Editing the text is what an
// approval usually is, so both travel together; only new wording makes the user
// its author, since a client sends the text along with any approval. Where the
// answer is reused travels with them: scope and jobID are left as they are when
// empty. Narrowing to one job without a jobID uses the job the draft was
// written for. Approved applications carrying the answer follow the change
// (syncAnswerApproval).
func (s *Store) UpdateAnswer(ctx context.Context, userID, id, answer string, approved bool, scope, jobID string) (models.AnswerEntry, error) {
	return s.UpdateAnswerAsRead(ctx, userID, id, answer, approved, scope, jobID, nil, nil)
}

// UpdateAnswerAsRead is UpdateAnswer for the answer as it was stored at asOf,
// its updated_at when the user read it; ErrAnswerChanged when it is another
// one by now. With in, that application must still carry the answer as it was
// read, and stays as it is until the answer is stored; ErrDraftMoved otherwise.
func (s *Store) UpdateAnswerAsRead(ctx context.Context, userID, id, answer string, approved bool, scope, jobID string, asOf *time.Time, in *CarriedIn) (models.AnswerEntry, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.AnswerEntry{}, err
	}
	defer tx.Rollback(ctx)
	var carried models.OutboxAnswer
	if in != nil {
		// The application before the answer, as its own approval locks them.
		carrying, err := scanOutbox(tx.QueryRow(ctx, `SELECT `+outboxColumns+` FROM application_outbox WHERE user_id=$1 AND id::text=$2 FOR SHARE`, userID, in.ID))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return models.AnswerEntry{}, err
		}
		at := slices.IndexFunc(carrying.Answers, func(a models.OutboxAnswer) bool { return a.Field == in.Field && a.EntryID == id })
		if err != nil || carrying.Version != in.Version || at < 0 {
			return models.AnswerEntry{}, ErrDraftMoved
		}
		carried = carrying.Answers[at]
	}
	entry, err := scanAnswer(tx.QueryRow(ctx, `UPDATE answer_bank
		SET answer=COALESCE(NULLIF($3,''),answer), approved=$4, source=CASE WHEN $3='' OR `+sameWording("$3", "$7")+` THEN source ELSE 'human' END,
			scope=COALESCE(NULLIF($5,''),scope), job_id=COALESCE(NULLIF($6,'')::uuid,job_id), updated_at=now()
		WHERE user_id=$1 AND id=$2 AND (COALESCE(NULLIF($5,''),scope)<>'job' OR COALESCE(NULLIF($6,'')::uuid,job_id) IS NOT NULL)
			AND ($8::timestamptz IS NULL OR updated_at=$8)
		RETURNING `+answerColumns, userID, id, answer, approved, scope, jobID, spaces, asOf))
	if isUniqueViolation(err) {
		return models.AnswerEntry{}, ErrAnswerScopeTaken
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// Either this user has no such answer, or it changed, or the update
		// refused to narrow it to a job it does not know.
		var exists, changed bool
		if e := tx.QueryRow(ctx, `SELECT count(*)>0, COALESCE(bool_or(updated_at<>$3), false) FROM answer_bank WHERE user_id=$1 AND id=$2`, userID, id, asOf).Scan(&exists, &changed); e != nil {
			return models.AnswerEntry{}, e
		}
		if changed {
			return models.AnswerEntry{}, ErrAnswerChanged
		}
		if exists {
			return models.AnswerEntry{}, ErrAnswerScopeNeedsJob
		}
		return models.AnswerEntry{}, pgx.ErrNoRows
	}
	if err == nil && in != nil && draftsAnother(entry, carried) {
		return models.AnswerEntry{}, ErrDraftMoved // stored for another question since
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return models.AnswerEntry{}, err
	}
	s.syncAnswerApproval(ctx, userID, entry.ID)
	return entry, nil
}

// DeleteAnswer removes one answer; approved applications carrying it go back
// to review (syncAnswerApproval).
func (s *Store) DeleteAnswer(ctx context.Context, userID, id string) error {
	// The id as stored: the entries carry it in that spelling, and the path's
	// may be spelled otherwise (upper case, say) and still name the row.
	var deleted string
	if err := s.DB.QueryRow(ctx, `DELETE FROM answer_bank WHERE user_id=$1 AND id=$2 RETURNING id::text`, userID, id).Scan(&deleted); err != nil {
		return err
	}
	s.syncAnswerApproval(ctx, userID, deleted)
	return nil
}

func collectAnswers(rows pgx.Rows) ([]models.AnswerEntry, error) {
	out := []models.AnswerEntry{}
	for rows.Next() {
		entry, err := scanAnswer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}
