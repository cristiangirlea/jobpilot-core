package store

import (
	"context"
	"time"

	"jobpilot/core/api/internal/models"
)

// What became of the file an earlier application was sent with.
const (
	SentCVAvailable  = "available"  // the same file, still approved
	SentCVWithdrawn  = "withdrawn"  // the same file, no longer approved
	SentCVChanged    = "changed"    // the document holds another file now
	SentCVDeleted    = "deleted"    // the document is gone
	SentCVUnverified = "unverified" // sent before the file's fingerprint was recorded
)

// DescribeSentCVs says of each CV in the application history of jobs whether
// it can be used again, and names a newer version of it. It only reads, and
// says nothing of any of them when it fails.
func (s *Store) DescribeSentCVs(ctx context.Context, userID string, jobs ...*models.Job) error {
	named, ids := map[string][]*models.HistoryCV{}, []string{}
	for _, job := range jobs {
		if job == nil || job.ApplicationHistory == nil {
			continue
		}
		for _, entry := range job.ApplicationHistory.Entries {
			if cv := entry.CV; cv != nil && cv.DocumentID != "" {
				if named[cv.DocumentID] == nil {
					ids = append(ids, cv.DocumentID)
				}
				named[cv.DocumentID] = append(named[cv.DocumentID], cv)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	type document struct {
		file, family string
		approved     bool
		newer        *models.NewerCV
	}
	// The stored bytes say which file it is, as when it is attached. A newer
	// version is a later upload, or a later approved CV tailored for the same
	// kind of role.
	rows, err := s.DB.Query(ctx, `SELECT c.id::text, encode(sha256(c.data),'hex'), c.approved, c.role_family,
			n.id::text, n.filename, n.role_family, n.approved, n.created_at
		FROM cv_documents c LEFT JOIN LATERAL (SELECT * FROM cv_documents n
			WHERE n.user_id=c.user_id AND n.kind=c.kind AND n.created_at>c.created_at
			AND (n.kind<>'tailored' OR n.approved AND n.role_family=c.role_family)
			ORDER BY n.created_at DESC, n.id LIMIT 1) n ON true
		WHERE c.user_id=$1 AND c.id::text=ANY($2)`, userID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	stored := map[string]document{}
	for rows.Next() {
		var id string
		var doc document
		var newerID, newerName, newerFamily *string
		var newerApproved *bool
		var newerAt *time.Time
		if err := rows.Scan(&id, &doc.file, &doc.approved, &doc.family, &newerID, &newerName, &newerFamily, &newerApproved, &newerAt); err != nil {
			return err
		}
		if newerID != nil {
			doc.newer = &models.NewerCV{DocumentID: *newerID, Filename: *newerName, RoleFamily: *newerFamily, Approved: *newerApproved, CreatedAt: *newerAt}
		}
		stored[id] = doc
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, cvs := range named {
		doc, there := stored[id]
		for _, cv := range cvs {
			switch {
			case !there:
				cv.State = SentCVDeleted
			case cv.Fingerprint == "":
				cv.State = SentCVUnverified
			case cv.Fingerprint != doc.file:
				cv.State = SentCVChanged
			case !doc.approved:
				cv.State = SentCVWithdrawn
			default:
				cv.State = SentCVAvailable
			}
			cv.RoleFamily, cv.Newer = doc.family, doc.newer
		}
	}
	return nil
}
