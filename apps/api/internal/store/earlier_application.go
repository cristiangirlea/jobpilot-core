package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/models"
)

// earlierRefusal is why the user must not apply to the job again, or "". form
// is the employer's form read for the job, or nil: it names the posting where
// the job's address does not.
func earlierRefusal(ctx context.Context, db extractionDB, userID, jobID string, form map[string]any) (OutboxRefusal, error) {
	read, err := json.Marshal(form)
	if err != nil {
		return "", err
	}
	var kind int
	var title, company string
	err = db.QueryRow(ctx, `SELECT kind, title, company FROM earlier_application($1, $2, $3)`, userID, jobID, read).Scan(&kind, &title, &company)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return earlierMessage(kind, title, company), nil
}

func earlierMessage(kind int, title, company string) OutboxRefusal {
	role := "this same posting"
	if title != "" {
		role = fmt.Sprintf("this same posting, recorded as %q at %s", title, company)
	}
	switch kind {
	case 1:
		return "You already applied to this job, so JobPilot does not apply again. If you did not, set its application back to draft first."
	case 2:
		return OutboxRefusal("You already applied to " + role + ", so JobPilot does not apply again.")
	}
	return OutboxRefusal("JobPilot already tried to send an application to " + role + ". It may have arrived, so JobPilot does not apply again.")
}

// EarlierApplication is why the user must not apply to the job again, or "".
// form is as for earlierRefusal.
func (s *Store) EarlierApplication(ctx context.Context, userID, jobID string, form map[string]any) (string, error) {
	refusal, err := earlierRefusal(ctx, s.DB, userID, jobID, form)
	return string(refusal), err
}

// noteEarlier says on each entry handed back to the user that it is not theirs
// to finish either, when the posting its form is for, or the one its job leads
// to now, was already applied to.
func (s *Store) noteEarlier(ctx context.Context, userID string, entries []models.OutboxEntry) error {
	var failed []string
	for _, entry := range entries {
		if entry.Status == models.OutboxFailed {
			failed = append(failed, entry.ID)
		}
	}
	if len(failed) == 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT o.id, e.kind, e.title, e.company FROM application_outbox o
		CROSS JOIN LATERAL (SELECT * FROM earlier_application(o.user_id, o.job_id, o.form)
			UNION ALL SELECT * FROM earlier_application(o.user_id, o.job_id) LIMIT 1) e WHERE o.user_id=$1 AND o.id = ANY($2::uuid[])`, userID, failed)
	if err != nil {
		return err
	}
	defer rows.Close()
	notes := map[string]string{}
	for rows.Next() {
		var id, title, company string
		var kind int
		if err := rows.Scan(&id, &kind, &title, &company); err != nil {
			return err
		}
		notes[id] = string(earlierMessage(kind, title, company))
	}
	for i := range entries {
		entries[i].EarlierApplication = notes[entries[i].ID]
	}
	return rows.Err()
}
