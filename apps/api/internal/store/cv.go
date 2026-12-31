package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/models"
)

var ErrCVReviewBlocked = errors.New("CV approval is blocked by PDF text layer findings")

func cvReviewBlockers(doc models.CVDocument) []string {
	raw, _ := json.Marshal(doc.Parsed["blockers"])
	var blockers []string
	_ = json.Unmarshal(raw, &blockers)
	return blockers
}

// cvColumns deliberately omits the file bytes: listings and detail views never
// need them, and loading megabytes per row to render a list would be wasteful.
const cvColumns = `id,kind,label,filename,format,content_type,size_bytes,extracted_text,parsed,role_family,technologies,approved,approved_at,parent_id,fingerprint,created_at,updated_at,facts_as_of`

func scanCV(row pgx.Row) (models.CVDocument, error) {
	var doc models.CVDocument
	var parsed []byte
	var parent *string
	err := row.Scan(&doc.ID, &doc.Kind, &doc.Label, &doc.Filename, &doc.Format, &doc.ContentType,
		&doc.SizeBytes, &doc.ExtractedText, &parsed, &doc.RoleFamily, &doc.Technologies,
		&doc.Approved, &doc.ApprovedAt, &parent, &doc.Fingerprint, &doc.CreatedAt, &doc.UpdatedAt, &doc.FactsAsOf)
	if err != nil {
		return doc, err
	}
	if parent != nil {
		doc.ParentID = *parent
	}
	if len(parsed) > 0 {
		_ = json.Unmarshal(parsed, &doc.Parsed)
	}
	return doc, nil
}

// SaveCV stores an uploaded or generated CV. Re-uploading a byte-identical file
// refreshes the existing row rather than creating a duplicate to review, but it
// clears approval, because the parse may now differ. Regenerating an identical
// tailored CV preserves an existing approval, including one granted during reuse.
func (s *Store) SaveCV(ctx context.Context, userID string, doc models.CVDocument, data []byte) (models.CVDocument, error) {
	return s.saveCV(ctx, userID, doc, data, false)
}

// ErrCVApproved refuses an upload of an approved CV's own file.
var ErrCVApproved = errors.New("this exact file is already stored and approved")

// SaveCVUnlessApproved is SaveCV, except that the file of an approved CV changes
// nothing: it returns that CV with ErrCVApproved. The row is locked while it is
// compared, so an approval given a moment before counts.
func (s *Store) SaveCVUnlessApproved(ctx context.Context, userID string, doc models.CVDocument, data []byte) (models.CVDocument, error) {
	return s.saveCV(ctx, userID, doc, data, true)
}

func (s *Store) saveCV(ctx context.Context, userID string, doc models.CVDocument, data []byte, keepApproved bool) (models.CVDocument, error) {
	if len(cvReviewBlockers(doc)) > 0 {
		doc.Approved = false
	}
	parsed, err := json.Marshal(doc.Parsed)
	if err != nil {
		return models.CVDocument{}, err
	}
	if doc.Technologies == nil {
		doc.Technologies = []string{}
	}
	var parent any
	if doc.ParentID != "" {
		parent = doc.ParentID
	}
	// The queued applications carrying the CV follow its approval in the same
	// transaction, as SetCVApproval does: a re-upload clears it, and an entry
	// already approved with this CV must not stay approved without it.
	var saved models.CVDocument
	save := func(tx pgx.Tx) (err error) {
		saved, err = saveCVIn(ctx, tx, userID, doc, data, parsed, parent, keepApproved)
		return err
	}
	if doc.Kind == "tailored" {
		err = pgx.BeginFunc(ctx, s.DB, save)
	} else {
		// An upload is what tailored CVs are compared with.
		err = s.withProfileLock(ctx, userID, save)
	}
	if err != nil && !errors.Is(err, ErrCVApproved) {
		return models.CVDocument{}, err
	}
	return saved, err
}

func saveCVIn(ctx context.Context, tx pgx.Tx, userID string, doc models.CVDocument, data, parsed []byte, parent any, keepApproved bool) (models.CVDocument, error) {
	saved, err := scanCV(tx.QueryRow(ctx, `INSERT INTO cv_documents
		(user_id,kind,label,filename,format,content_type,size_bytes,data,extracted_text,parsed,role_family,technologies,parent_id,fingerprint,approved,facts_as_of)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$17)
		ON CONFLICT (user_id,fingerprint) WHERE fingerprint <> '' DO UPDATE SET
			label=EXCLUDED.label, filename=EXCLUDED.filename, format=EXCLUDED.format,
			content_type=EXCLUDED.content_type, size_bytes=EXCLUDED.size_bytes, data=EXCLUDED.data,
			extracted_text=EXCLUDED.extracted_text,
			parsed=CASE WHEN cv_documents.kind='tailored' AND EXCLUDED.kind<>'tailored' THEN cv_documents.parsed ELSE EXCLUDED.parsed END,
			role_family=EXCLUDED.role_family, technologies=EXCLUDED.technologies,
			parent_id=CASE WHEN EXCLUDED.kind='tailored' THEN EXCLUDED.parent_id ELSE cv_documents.parent_id END,
			approved=false, approved_at=NULL, updated_at=now(), facts_as_of=greatest(cv_documents.facts_as_of,EXCLUDED.facts_as_of)
		WHERE NOT (cv_documents.approved AND ($16 OR cv_documents.kind='tailored' AND EXCLUDED.kind='tailored'))
		RETURNING `+cvColumns,
		userID, doc.Kind, doc.Label, doc.Filename, doc.Format, doc.ContentType, doc.SizeBytes,
		data, doc.ExtractedText, parsed, doc.RoleFamily, doc.Technologies, parent, doc.Fingerprint, doc.Approved, keepApproved, doc.FactsAsOf))
	if errors.Is(err, pgx.ErrNoRows) {
		// The conflict row is locked but unchanged: reuse it without moving
		// its outbox entries or rewriting the original posting's review.
		saved, err = scanCV(tx.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 AND fingerprint=$2`, userID, doc.Fingerprint))
		if err != nil {
			return models.CVDocument{}, err
		}
		if keepApproved {
			return saved, ErrCVApproved
		}
		return saved, nil
	}
	if err != nil {
		return models.CVDocument{}, err
	}
	return saved, syncCVBlocker(ctx, tx, userID, saved)
}

// ListCVs lists the user's CVs, approved ones first and then by age, at most
// 100 of them.
func (s *Store) ListCVs(ctx context.Context, userID string) ([]models.CVDocument, error) {
	return s.ListCVsFrom(ctx, userID, 0)
}

// ListCVsFrom is ListCVs after the first offset CVs.
func (s *Store) ListCVsFrom(ctx context.Context, userID string, offset int) ([]models.CVDocument, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 ORDER BY approved DESC, created_at DESC, id LIMIT 100 OFFSET $2`, userID, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []models.CVDocument{}
	for rows.Next() {
		doc, scanErr := scanCV(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		// A listing shows metadata only; the full text belongs to the detail view.
		doc.ExtractedText = ""
		out = append(out, doc)
	}
	return out, rows.Err()
}

// BaseCVTechnologies returns the technologies found in the user's newest base
// CV, preferring an approved one, or nothing when no CV has been uploaded.
func (s *Store) BaseCVTechnologies(ctx context.Context, userID string) ([]string, error) {
	var technologies []string
	err := s.DB.QueryRow(ctx, `SELECT technologies FROM cv_documents WHERE user_id=$1 AND kind='base' ORDER BY approved DESC, created_at DESC LIMIT 1`, userID).Scan(&technologies)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return technologies, err
}

func (s *Store) CV(ctx context.Context, userID, id string) (models.CVDocument, error) {
	return scanCV(s.DB.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 AND id=$2`, userID, id))
}

// CVFile returns the original bytes for download or for attaching to an
// application.
func (s *Store) CVFile(ctx context.Context, userID, id string) (models.CVDocument, []byte, error) {
	var doc models.CVDocument
	var data []byte
	err := s.DB.QueryRow(ctx, `SELECT id,filename,content_type,format,approved,updated_at,data FROM cv_documents WHERE user_id=$1 AND id=$2`, userID, id).
		Scan(&doc.ID, &doc.Filename, &doc.ContentType, &doc.Format, &doc.Approved, &doc.UpdatedAt, &data)
	return doc, data, err
}

// SetCVApproval records the user's decision. Approval is what makes a CV
// eligible to be sent, so it is stored explicitly with its timestamp, and the
// queued applications carrying the CV follow it in the same transaction. It
// does not look at what the CV says: an approval of the user's is ApproveCV.
func (s *Store) SetCVApproval(ctx context.Context, userID, id string, approved bool) (models.CVDocument, error) {
	return s.setCVApproval(ctx, userID, id, approved, false)
}

// ApproveCV approves a CV, except a tailored one that says what the profile and
// the uploaded CV do not back, which is refused with a CVRefusal. The profile
// lock keeps a correction, and an uploaded CV that comes or goes, from landing
// between that check and the approval.
func (s *Store) ApproveCV(ctx context.Context, userID, id string) (models.CVDocument, error) {
	return s.setCVApproval(ctx, userID, id, true, true)
}

func (s *Store) setCVApproval(ctx context.Context, userID, id string, approved, compare bool) (models.CVDocument, error) {
	var doc models.CVDocument
	err := s.withProfileLock(ctx, userID, func(tx pgx.Tx) (err error) {
		doc, err = setCVApprovalIn(ctx, tx, userID, id, approved, compare)
		return err
	})
	if err != nil {
		return models.CVDocument{}, err
	}
	return doc, nil
}

func setCVApprovalIn(ctx context.Context, tx pgx.Tx, userID, id string, approved, compare bool) (models.CVDocument, error) {
	current, err := scanCV(tx.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 AND id=$2 FOR UPDATE`, userID, id))
	if err != nil {
		return models.CVDocument{}, err
	}
	if blockers := cvReviewBlockers(current); approved && len(blockers) > 0 {
		return models.CVDocument{}, fmt.Errorf("%w: %s", ErrCVReviewBlocked, strings.Join(blockers, " "))
	}
	if compare {
		if unbacked, err := (&cvSources{db: tx, userID: userID}).unbacked(ctx, current); err != nil {
			return models.CVDocument{}, err
		} else if unbacked != "" {
			return models.CVDocument{}, CVRefusal("This CV cannot be approved. " + unbacked + " Correct your profile, or upload a corrected CV, then prepare the application again.")
		}
	}
	doc, err := scanCV(tx.QueryRow(ctx, `UPDATE cv_documents
		SET approved=$3, approved_at=CASE WHEN $3 THEN now() ELSE NULL END, updated_at=now()
		WHERE user_id=$1 AND id=$2 RETURNING `+cvColumns, userID, id, approved))
	if errors.Is(err, pgx.ErrNoRows) {
		return models.CVDocument{}, pgx.ErrNoRows
	}
	if err != nil {
		return models.CVDocument{}, err
	}
	return doc, syncCVBlocker(ctx, tx, userID, doc)
}

// RefreshCVReview preserves approved files and the original posting's review.
// A CV without parts that can be compared gets them, since the file is the same.
func (s *Store) RefreshCVReview(ctx context.Context, userID string, doc models.CVDocument) (models.CVDocument, error) {
	blockers := cvReviewBlockers(doc)
	if blockers == nil {
		blockers = []string{}
	}
	parsed, err := json.Marshal(blockers)
	if err != nil {
		return models.CVDocument{}, err
	}
	var parts []byte
	if HasParts(doc) {
		if parts, err = json.Marshal(doc.Parsed["tailored"]); err != nil {
			return models.CVDocument{}, err
		}
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return models.CVDocument{}, err
	}
	defer tx.Rollback(ctx)
	current, err := scanCV(tx.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 AND id=$2 AND fingerprint=$3 FOR UPDATE`, userID, doc.ID, doc.Fingerprint))
	if err != nil {
		return models.CVDocument{}, err
	}
	if current.Kind != "tailored" || HasParts(current) {
		parts = nil
	}
	// The same file written from the profile again states the facts of then.
	current, err = scanCV(tx.QueryRow(ctx, `UPDATE cv_documents SET facts_as_of=greatest(facts_as_of,$3),
			parsed=CASE WHEN $4::jsonb IS NULL THEN parsed ELSE coalesce(nullif(parsed,'null'::jsonb),'{}'::jsonb) || jsonb_build_object('tailored',$4::jsonb) END
		WHERE user_id=$1 AND id=$2 RETURNING `+cvColumns, userID, doc.ID, doc.FactsAsOf, parts))
	if err != nil {
		return models.CVDocument{}, err
	}
	if current.Approved {
		return current, tx.Commit(ctx)
	}
	saved, err := scanCV(tx.QueryRow(ctx, `UPDATE cv_documents SET
		parsed=coalesce(nullif(parsed,'null'::jsonb),'{}'::jsonb) || jsonb_build_object('blockers',$3::jsonb,
			'text_layer',coalesce(nullif(parsed->'text_layer','null'::jsonb),'{}'::jsonb) || jsonb_build_object('blockers',$3::jsonb)),
		updated_at=now()
		WHERE user_id=$1 AND id=$2 AND fingerprint=$4 RETURNING `+cvColumns,
		userID, doc.ID, parsed, doc.Fingerprint))
	if err != nil {
		return models.CVDocument{}, err
	}
	return saved, tx.Commit(ctx)
}

// DeleteCV removes a CV and, as withdrawing its approval does, takes back the
// approval of every application carrying it that has not been posted.
func (s *Store) DeleteCV(ctx context.Context, userID, id string) error {
	return s.withProfileLock(ctx, userID, func(tx pgx.Tx) error { return deleteCVIn(ctx, tx, userID, id) })
}

func deleteCVIn(ctx context.Context, tx pgx.Tx, userID, id string) error {
	var locked string
	if err := tx.QueryRow(ctx, `SELECT id FROM cv_documents WHERE user_id=$1 AND id=$2 FOR UPDATE`, userID, id).Scan(&locked); err != nil {
		return err
	}
	// Locked first, so an approval given at this moment is seen below.
	if _, err := tx.Exec(ctx, `SELECT id FROM application_outbox WHERE user_id=$1 AND cv_document_id=$2 ORDER BY id FOR UPDATE`, userID, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE application_outbox SET status='needs_review', approved_at=NULL,
			notices=array_append(notices,$3), updated_at=now()
		WHERE user_id=$1 AND cv_document_id=$2 AND `+approvalStands, userID, id, CVDeletedNotice); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM cv_documents WHERE user_id=$1 AND id=$2`, userID, id)
	return err
}

// LatestBaseCV returns the user's uploaded CV that applications draw on: the
// most recently approved one, or else the newest. An unapproved CV can still
// supply facts for a tailored CV, which waits for approval itself; only an
// approved one may be sent as it is.
func (s *Store) LatestBaseCV(ctx context.Context, userID string) (models.CVDocument, error) {
	return latestBaseCV(ctx, s.DB, userID)
}

func latestBaseCV(ctx context.Context, db profileDB, userID string) (models.CVDocument, error) {
	return scanCV(db.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents
		WHERE user_id=$1 AND kind='base' ORDER BY approved DESC, approved_at DESC NULLS LAST, created_at DESC LIMIT 1`, userID))
}

// ApprovedTailoredCVs returns approved tailored CVs for reuse, the ones written
// for the same kind of role first. Only approved rows are returned, so an
// unreviewed draft can never be attached to an application, none from before
// the last correction of the profile's facts, and none that says what the
// profile and the uploaded CV do not back.
func (s *Store) ApprovedTailoredCVs(ctx context.Context, userID, roleFamily string, limit int) ([]models.CVDocument, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	sources := cvSources{db: s.DB, userID: userID}
	out := []models.CVDocument{}
	for offset := 0; ; offset += limit {
		rows, err := s.DB.Query(ctx, `SELECT `+cvColumns+` FROM cv_documents
			WHERE user_id=$1 AND kind='tailored' AND approved
				AND facts_as_of IS NOT DISTINCT FROM (SELECT facts_corrected_at FROM user_profiles WHERE user_id=$1)
			ORDER BY (role_family=$2) DESC, approved_at DESC NULLS LAST, id LIMIT $3 OFFSET $4`, userID, roleFamily, limit, offset)
		if err != nil {
			return nil, err
		}
		page, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (models.CVDocument, error) { return scanCV(row) })
		if err != nil {
			return nil, err
		}
		for _, doc := range page {
			unbacked, err := sources.unbacked(ctx, doc)
			if err != nil {
				return nil, err
			}
			if unbacked == "" && len(out) < limit {
				doc.ExtractedText = ""
				out = append(out, doc)
			}
		}
		if len(page) < limit || len(out) == limit {
			return out, nil
		}
	}
}

// CVByFingerprint finds a stored CV by its exact bytes. Regenerating a CV that
// is byte-identical to one already approved must reuse that approval rather
// than reset it.
func (s *Store) CVByFingerprint(ctx context.Context, userID, fingerprint string) (models.CVDocument, bool, error) {
	if fingerprint == "" {
		return models.CVDocument{}, false, nil
	}
	doc, err := scanCV(s.DB.QueryRow(ctx, `SELECT `+cvColumns+` FROM cv_documents WHERE user_id=$1 AND fingerprint=$2`, userID, fingerprint))
	if errors.Is(err, pgx.ErrNoRows) {
		return models.CVDocument{}, false, nil
	}
	if err != nil {
		return models.CVDocument{}, false, err
	}
	return doc, true, nil
}
