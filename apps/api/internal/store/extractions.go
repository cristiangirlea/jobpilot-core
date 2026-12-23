package store

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"jobpilot/core/api/internal/models"
)

// extractionTextHash must equal extraction.Hash of the job's title and description.
const extractionTextHash = `encode(sha256(convert_to(j.title || E'\n' || j.description, 'UTF8')), 'hex')`

// failureWaits says that the model gave no answer for the job's text as it is now, too recently to ask again.
const failureWaits = `f.text_hash=` + extractionTextHash + ` AND f.failed_at>now()-interval '7 days'`

// extractionCursor is a place in the pending list: when a job was stored, in microseconds, and its id.
var extractionCursor = regexp.MustCompile(`^[0-9]{1,17}_[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// ValidExtractionCursor reports whether the pending list can go on after this place.
func ValidExtractionCursor(after string) bool { return extractionCursor.MatchString(after) }

// extractionDB is the pool, or a transaction in tests so their jobs stay invisible to other tests.
type extractionDB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// PendingExtractions lists open discovered jobs without an answer for their text as it is now, newest first,
// and leaves out those the model failed on in the last week. A pasted-in job stays with its account and is
// never listed. next is where a full page ends, to be passed as after for the one that follows.
func (s *Store) PendingExtractions(ctx context.Context, model, promptVersion, after string, limit int) (jobs []models.PendingExtraction, next string, err error) {
	return pendingExtractions(ctx, s.DB, model, promptVersion, after, limit)
}

func pendingExtractions(ctx context.Context, db extractionDB, model, promptVersion, after string, limit int) (jobs []models.PendingExtraction, next string, err error) {
	var stored *time.Time
	var id *string
	if after != "" {
		micros, afterID, _ := strings.Cut(after, "_")
		n, err := strconv.ParseInt(micros, 10, 64)
		if err != nil {
			return nil, "", err
		}
		at := time.UnixMicro(n)
		stored, id = &at, &afterID
	}
	rows, err := db.Query(ctx, `SELECT j.id, j.title, j.description, `+extractionTextHash+`, j.created_at
		FROM jobs j
		WHERE j.closed_at IS NULL AND j.discovered_at IS NOT NULL
		AND NOT EXISTS (
			SELECT 1 FROM job_extractions x
			WHERE x.job_id=j.id AND x.model=$1 AND x.prompt_version=$2 AND x.text_hash=`+extractionTextHash+`
		)
		AND NOT EXISTS (
			SELECT 1 FROM extraction_failures f
			WHERE f.job_id=j.id AND f.model=$1 AND f.prompt_version=$2 AND `+failureWaits+`
		)
		AND ($4::timestamptz IS NULL OR j.created_at<$4 OR (j.created_at=$4 AND j.id>$5::uuid))
		ORDER BY j.created_at DESC, j.id LIMIT $3`, model, promptVersion, limit, stored, id)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	jobs = []models.PendingExtraction{}
	var last time.Time
	for rows.Next() {
		var job models.PendingExtraction
		if err := rows.Scan(&job.ID, &job.Title, &job.Description, &job.TextHash, &last); err != nil {
			return nil, "", err
		}
		jobs = append(jobs, job)
	}
	if len(jobs) == limit {
		next = strconv.FormatInt(last.UnixMicro(), 10) + "_" + jobs[limit-1].ID
	}
	return jobs, next, rows.Err()
}

// ExtractionSource is the text of a discovered job, the only kind an answer is stored for.
func (s *Store) ExtractionSource(ctx context.Context, jobID string) (title, description string, err error) {
	return extractionSource(ctx, s.DB, jobID)
}

func extractionSource(ctx context.Context, db extractionDB, jobID string) (title, description string, err error) {
	if !uuidPattern.MatchString(jobID) {
		return "", "", pgx.ErrNoRows
	}
	err = db.QueryRow(ctx, `SELECT title, description FROM jobs WHERE id=$1 AND discovered_at IS NOT NULL`, jobID).Scan(&title, &description)
	return title, description, err
}

// SaveExtraction stores an answer only while the job's text still has the answer's hash, and says whether it
// has. A rejected answer never replaces an accepted one for the same text.
func (s *Store) SaveExtraction(ctx context.Context, x models.JobExtraction) (bool, error) {
	return saveExtraction(ctx, s.DB, x)
}

func saveExtraction(ctx context.Context, db extractionDB, x models.JobExtraction) (bool, error) {
	// Lock the source text until the upsert finishes so a concurrent edit cannot slip past the hash check.
	var current bool
	err := db.QueryRow(ctx, `WITH source AS (`+currentSource+`), saved AS (
			INSERT INTO job_extractions AS x (job_id, model, prompt_version, text_hash, status, reason, extraction)
			SELECT id, $2, $3, $4, $5, $6, $7::jsonb FROM source
			ON CONFLICT (job_id, model, prompt_version) DO UPDATE
			SET text_hash=EXCLUDED.text_hash, status=EXCLUDED.status, reason=EXCLUDED.reason,
				extraction=EXCLUDED.extraction, created_at=now()
			WHERE NOT (EXCLUDED.status='rejected' AND x.status='ok' AND x.text_hash=EXCLUDED.text_hash)
		)
		SELECT EXISTS (SELECT 1 FROM source)`,
		x.JobID, x.Model, x.PromptVersion, x.TextHash, x.Status, x.Reason, x.Extraction).Scan(&current)
	return current, err
}

// currentSource is job $1 while its text has the hash $4, locked so that no edit comes in between.
const currentSource = `SELECT j.id FROM jobs j
	WHERE j.id=$1 AND j.discovered_at IS NOT NULL AND ` + extractionTextHash + `=$4
	FOR SHARE OF j`

// SaveExtractionFailure records that the model gave no answer for the job's text, only while that is still its
// text, so the job is not asked about again for a week.
func (s *Store) SaveExtractionFailure(ctx context.Context, jobID, model, promptVersion, textHash, reason string) (bool, error) {
	return saveExtractionFailure(ctx, s.DB, jobID, model, promptVersion, textHash, reason)
}

func saveExtractionFailure(ctx context.Context, db extractionDB, jobID, model, promptVersion, textHash, reason string) (bool, error) {
	tag, err := db.Exec(ctx, `WITH source AS (`+currentSource+`)
		INSERT INTO extraction_failures (job_id, model, prompt_version, text_hash, reason)
		SELECT id, $2, $3, $4, $5 FROM source
		ON CONFLICT (job_id, model, prompt_version) DO UPDATE
		SET text_hash=EXCLUDED.text_hash, reason=EXCLUDED.reason, failed_at=now()`,
		jobID, model, promptVersion, textHash, reason)
	return tag.RowsAffected() != 0, err
}
