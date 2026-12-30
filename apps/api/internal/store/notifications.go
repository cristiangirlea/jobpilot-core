package store

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"jobpilot/core/api/internal/models"
)

// Notification kinds that triggers on their own tables keep current
// (migrations 020 and 041). Other kinds are opened and resolved by
// their own code through OpenNotification and ResolveNotification.
const (
	NotificationAnswer     = "answer"      // an answer bank entry waiting for approval
	NotificationCV         = "cv"          // an uploaded or tailored CV waiting for approval
	NotificationOutbox     = "outbox"      // a composed application to review or approve
	NotificationHandedBack = "handed_back" // an application to finish on the employer's site
)

const notificationColumns = `id,kind,subject_id,title,detail,created_at,updated_at,resolved_at`

// feedShows leaves out an open hand-back while there is nothing to finish: the
// posting is closed, the match rejected, or the application made after all.
// It is not an EXISTS, which the database may answer by checking the entries of
// every account.
const feedShows = `(n.kind<>'handed_back' OR n.resolved_at IS NOT NULL OR COALESCE((
	SELECT handed_back_waits(o) FROM application_outbox o WHERE o.user_id=n.user_id AND o.id::text=n.subject_id),false))`

// feedDetail is a notification's detail as the feed shows it: an open hand-back
// also names the employer's page and the application, if there is one. The page
// is looked up on every read, so a rejected job's link is never shown.
const feedDetail = `n.detail||COALESCE((SELECT jsonb_strip_nulls(jsonb_build_object('employer_url',COALESCE(NULLIF(j.employer_url,''),j.apply_url),
		'application_id',(SELECT a.id FROM applications a WHERE a.user_id=o.user_id AND a.job_id=o.job_id)))
	FROM application_outbox o JOIN jobs j ON j.id=o.job_id
	WHERE n.kind='handed_back' AND n.resolved_at IS NULL AND o.user_id=n.user_id AND o.id::text=n.subject_id AND handed_back_waits(o)),'{}'::jsonb)`

// execer is a pool or a transaction, so a change and its notification can
// commit together.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// OpenNotification records that a thing of this kind now waits for the user.
// Opening one that is already open refreshes its title and detail.
func OpenNotification(ctx context.Context, q execer, userID, kind, subjectID, title string, detail map[string]any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `SELECT notification_open($1,$2,$3,$4,$5)`, userID, kind, subjectID, title, raw)
	return err
}

// ResolveNotification records that the thing no longer waits. Resolving one
// that is not open does nothing.
func ResolveNotification(ctx context.Context, q execer, userID, kind, subjectID string) error {
	_, err := q.Exec(ctx, `SELECT notification_resolve($1,$2,$3)`, userID, kind, subjectID)
	return err
}

// Notifications returns a page of the user's notifications and the number
// still open. state "all" includes resolved rows, newest first; anything else
// returns open ones, oldest first, which is the order to ask the user about
// them. after is the id of the last item of the previous page; Next is set
// when another page may follow. Paging by position rather than offset keeps a
// walk correct while items resolve under it.
func (s *Store) Notifications(ctx context.Context, userID, state, after string, limit int) (models.NotificationFeed, error) {
	if err := s.openQuietApplications(ctx, userID); err != nil {
		return models.NotificationFeed{}, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	feed := models.NotificationFeed{Items: []models.Notification{}}
	if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM notifications n WHERE user_id=$1 AND resolved_at IS NULL AND `+feedShows, userID).Scan(&feed.Open); err != nil {
		return models.NotificationFeed{}, err
	}
	query := `SELECT id,kind,subject_id,title,` + feedDetail + `,created_at,updated_at,resolved_at FROM notifications n WHERE user_id=$1 AND ` + feedShows
	order, cmp := ` ORDER BY created_at, id`, `>`
	if state == "all" {
		order, cmp = ` ORDER BY created_at DESC, id DESC`, `<`
	} else {
		query += ` AND resolved_at IS NULL`
	}
	args := []any{userID, limit}
	if after != "" {
		query += ` AND (created_at,id) ` + cmp + ` (SELECT created_at,id FROM notifications WHERE user_id=$1 AND id::text=$3)`
		args = append(args, after)
	}
	rows, err := s.DB.Query(ctx, query+order+` LIMIT $2`, args...)
	if err != nil {
		return models.NotificationFeed{}, err
	}
	defer rows.Close()
	for rows.Next() {
		n, scanErr := scanNotification(rows)
		if scanErr != nil {
			return models.NotificationFeed{}, scanErr
		}
		feed.Items = append(feed.Items, n)
	}
	if err := rows.Err(); err != nil {
		return models.NotificationFeed{}, err
	}
	if len(feed.Items) == limit {
		feed.Next = feed.Items[len(feed.Items)-1].ID
	}
	return feed, nil
}

func (s *Store) openQuietApplications(ctx context.Context, userID string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Marked, unlike a dismissal, so the reminder can reopen if a filter change lifts the rejection.
	// History never excludes an already-applied job, so the table flag is effective here.
	_, err = tx.Exec(ctx, `UPDATE notifications n SET resolved_at=now(), updated_at=now(),
            detail=n.detail||'{"resolved_by":"rejected"}'
        FROM applications a JOIN job_matches m ON m.user_id=a.user_id AND m.job_id=a.job_id
        WHERE n.user_id=$1 AND n.kind='quiet_application' AND n.resolved_at IS NULL
        AND a.user_id=n.user_id AND a.id::text=n.subject_id AND m.rejected=true`, userID)
	if err != nil {
		return err
	}
	// History never excludes an already-applied job, so the table flag is effective here.
	rows, err := tx.Query(ctx, `SELECT a.id FROM applications a
        LEFT JOIN discovery_settings d ON d.user_id=a.user_id
        LEFT JOIN job_matches m ON m.job_id=a.job_id AND m.user_id=a.user_id
        WHERE a.user_id=$1 AND a.status IN ('applied','interview')
        AND NOT COALESCE(m.rejected,false)
        AND a.status_changed_at <= now()-make_interval(days=>COALESCE(d.quiet_application_days,10))
        AND a.status_changed_at > now()-make_interval(days=>COALESCE(d.quiet_application_days,10)+60)
        AND NOT EXISTS (SELECT 1 FROM notifications n WHERE n.user_id=a.user_id AND n.kind='quiet_application'
            AND n.subject_id=a.id::text AND n.created_at>=a.status_changed_at
            AND n.detail->>'resolved_by' IS DISTINCT FROM 'rejected')
        ORDER BY a.id FOR UPDATE OF a`, userID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		// History never excludes an already-applied job, so the table flag is effective here.
		_, err = tx.Exec(ctx, `SELECT notification_open(a.user_id,'quiet_application',a.id::text,
            'Follow up on the application to '||j.title||' at '||j.company,
            jsonb_build_object('application_id',a.id,'status',a.status,'href','/applications/'||a.id),
            a.status_changed_at+make_interval(days=>COALESCE(d.quiet_application_days,10)))
            FROM applications a JOIN jobs j ON j.id=a.job_id LEFT JOIN discovery_settings d ON d.user_id=a.user_id
            LEFT JOIN job_matches m ON m.job_id=a.job_id AND m.user_id=a.user_id
            WHERE a.user_id=$1 AND a.id=$2 AND a.status IN ('applied','interview')
            AND NOT COALESCE(m.rejected,false)
            AND NOT EXISTS (SELECT 1 FROM notifications n WHERE n.user_id=a.user_id AND n.kind='quiet_application'
                AND n.subject_id=a.id::text AND n.created_at>=a.status_changed_at
                AND n.detail->>'resolved_by' IS DISTINCT FROM 'rejected')`, userID, id)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func scanNotification(row pgx.Row) (models.Notification, error) {
	var n models.Notification
	var detail []byte
	err := row.Scan(&n.ID, &n.Kind, &n.SubjectID, &n.Title, &detail, &n.CreatedAt, &n.UpdatedAt, &n.ResolvedAt)
	if err != nil {
		return n, err
	}
	n.Detail = map[string]any{}
	if len(detail) > 0 {
		_ = json.Unmarshal(detail, &n.Detail)
	}
	return n, nil
}
