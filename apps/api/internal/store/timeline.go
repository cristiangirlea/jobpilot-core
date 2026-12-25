package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"jobpilot/core/api/internal/auth"
	"jobpilot/core/api/internal/models"
)

// Kinds of application_events, beside created and status_changed. A withdrawn
// approval is recorded by the database (migration 050).
const (
	eventPrepared    = "prepared"
	eventCVChosen    = "cv_chosen"
	eventCorrected   = "facts_corrected"
	eventApproved    = "approved"
	eventWithdrawn   = "approval_withdrawn"
	eventCancelled   = "cancelled"
	eventSendAttempt = "send_attempted"
	eventSent        = "sent"
	eventNotSent     = "not_sent"
	eventProposed    = "wording_proposed"
	eventAccepted    = "wording_accepted"
	eventDeclined    = "wording_declined"
	eventTakenBack   = "wording_taken_back"
)

// eventData is what an application event keeps beside its time.
type eventData struct {
	Actor  string             `json:"actor,omitempty"`
	Reason string             `json:"reason,omitempty"`
	CV     *models.TimelineCV `json:"cv,omitempty"`
	// Arrived says of an application that was not sent whether the employer may
	// have it: no, refused by their form, or unknown.
	Arrived string `json:"arrived,omitempty"`
	Via     string `json:"via,omitempty"`
	// Correction is the ID of the proposed wording an event is about.
	Correction string `json:"correction,omitempty"`
}

// actorOf is who a request comes from: the user in a browser, or an agent with
// one of their tokens. It is empty outside a request.
func actorOf(ctx context.Context) string {
	switch {
	case auth.TokenID(ctx) != "":
		return "agent"
	case auth.IsSession(ctx):
		return "user"
	}
	return ""
}

// recordEvent adds to an application's timeline, with the change it records.
// An outbox entry without an application has none.
func recordEvent(ctx context.Context, q execer, userID, applicationID, kind string, data eventData) error {
	if applicationID == "" {
		return nil
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `INSERT INTO application_events(user_id,application_id,event_type,metadata,created_at)
		VALUES($1,$2,$3,$4,clock_timestamp())`, userID, applicationID, kind, raw)
	return err
}

// carriedFile is the CV an entry carries, for its timeline: nil without one,
// or when it is not among the user's.
func carriedFile(ctx context.Context, tx pgx.Tx, userID, cvID string) (*models.TimelineCV, error) {
	if cvID == "" {
		return nil, nil
	}
	cv := models.TimelineCV{DocumentID: cvID}
	err := tx.QueryRow(ctx, `SELECT encode(sha256(data),'hex') FROM cv_documents WHERE user_id=$1 AND id=$2`, userID, cvID).Scan(&cv.Fingerprint)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &cv, err
}

// MaxTimeline bounds one read of a timeline.
const MaxTimeline = 200

// ApplicationTimeline reads what happened to one application: what JobPilot
// recorded itself, the imported records of the same posting with their
// outcomes, and the profile corrections proposed while it was being prepared.
// It is pgx.ErrNoRows for an application that is not the user's.
func (s *Store) ApplicationTimeline(ctx context.Context, userID, id string, limit int) (models.Timeline, error) {
	if limit < 1 || limit > MaxTimeline {
		limit = MaxTimeline
	}
	out := models.Timeline{Events: []models.TimelineEvent{}}
	tx, err := s.DB.BeginTx(ctx, oneState)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	var found string
	if err := tx.QueryRow(ctx, `SELECT id FROM applications WHERE user_id=$1 AND id::text=$2`, userID, id).Scan(&found); err != nil {
		return out, err
	}
	if out.Events, out.Total, err = ownEvents(ctx, tx, userID, id, limit); err != nil {
		return out, err
	}
	corrections, total, err := correctionEvents(ctx, tx, userID, id, limit)
	if err != nil {
		return out, err
	}
	out.Events, out.Total = append(out.Events, corrections...), out.Total+total
	// These are few, and are not stored in the order they happened, so which are
	// the newest shows only once all are read.
	for _, part := range []func(context.Context, pgx.Tx, string, string) ([]models.TimelineEvent, error){importedEvents, outcomeEvents} {
		events, err := part(ctx, tx, userID, id)
		if err != nil {
			return out, err
		}
		out.Events, out.Total = append(out.Events, events...), out.Total+len(events)
	}
	slices.SortStableFunc(out.Events, func(a, b models.TimelineEvent) int {
		return cmp.Or(eventTime(a).Compare(eventTime(b)), a.RecordedAt.Compare(b.RecordedAt), strings.Compare(a.ID, b.ID))
	})
	if len(out.Events) > limit {
		out.Events = out.Events[len(out.Events)-limit:]
	}
	return out, nil
}

// eventTime places an event: a bare date at the end of its day, since what a
// receipt or an answer follows usually happened earlier that day, and one
// without a date before all others.
func eventTime(x models.TimelineEvent) time.Time {
	t, day, _ := historyDate(x.OccurredAt)
	if day {
		t = t.Add(24*time.Hour - time.Nanosecond)
	}
	return t
}

func ownEvents(ctx context.Context, tx pgx.Tx, userID, id string, limit int) ([]models.TimelineEvent, int, error) {
	// Older versions recorded the creation again at every preparation.
	rows, err := tx.Query(ctx, `SELECT e.id::text, e.event_type, e.from_status, e.to_status, e.metadata, e.created_at, count(*) OVER ()
		FROM application_events e WHERE e.user_id=$1 AND e.application_id=$2
			AND NOT (e.event_type='created' AND EXISTS(SELECT 1 FROM application_events f WHERE f.application_id=e.application_id
				AND f.event_type='created' AND (f.created_at,f.id) < (e.created_at,e.id)))
		ORDER BY e.created_at DESC, e.id DESC LIMIT $3`, userID, id, limit)
	if err != nil {
		return nil, 0, err
	}
	out, total := []models.TimelineEvent{}, 0
	var x models.TimelineEvent
	var from, to string
	var data eventData
	_, err = pgx.ForEachRow(rows, []any{&x.ID, &x.Kind, &from, &to, &data, &x.RecordedAt, &total}, func() error {
		event := describeEvent(x, from, to, data)
		out = append(out, event)
		data = eventData{}
		return nil
	})
	slices.Reverse(out)
	return out, total, err
}

// describeEvent words an event of JobPilot's own. An attempt, or a status
// somebody set, is never worded as proof that an application arrived.
func describeEvent(x models.TimelineEvent, from, to string, data eventData) models.TimelineEvent {
	x.ID = "application_event:" + x.ID
	x.OccurredAt = x.RecordedAt.UTC().Format(time.RFC3339Nano)
	x.Actor, x.Certainty, x.CV, x.Detail = data.Actor, "recorded", data.CV, data.Reason
	x.CorrectionID = data.Correction
	if x.CV != nil && x.CV.DocumentID == "" {
		x.CV = nil // the form took none
	}
	switch x.Kind {
	case "created":
		x.Summary = "Application record created"
	case eventPrepared:
		x.Summary = "Application prepared for review"
	case eventCVChosen:
		x.Summary = "CV chosen for this application"
	case eventCorrected:
		x.Summary = "Held back, because a fact in your profile was corrected"
	case eventApproved:
		x.Summary = "Approved for sending"
	case eventWithdrawn:
		x.Summary = "Approval withdrawn"
		if !slices.Contains(ownNotices, x.Detail) {
			x.Detail = ""
		}
	case eventProposed:
		x.Summary = "A corrected wording was proposed"
	case eventAccepted:
		x.Summary = "Corrected wording accepted"
	case eventDeclined:
		x.Summary = "Corrected wording declined"
	case eventTakenBack:
		x.Summary = "Accepted wording no longer used"
	case eventCancelled:
		x.Summary = "Taken out of the outbox"
	case eventSendAttempt:
		x.Summary, x.Certainty = "Sending to the employer's form began", "attempted"
	case eventSent:
		x.Summary, x.Certainty = "The employer's form accepted the application", "accepted"
	case eventNotSent:
		x.Summary, x.Certainty = "Not sent", "failed"
		switch data.Arrived {
		case "refused":
			x.Summary = "The employer's form did not take the application"
		case "unknown":
			x.Summary, x.Certainty = "No answer confirmed the application, so it may have arrived. Check with the employer", "unconfirmed"
		}
	case "status_changed":
		x.Summary, x.Certainty = "Status changed from "+from+" to "+to, "reported"
		if data.Via == "employer_form" {
			x.Actor, x.Certainty = "sender", "recorded"
		}
	default:
		x.Summary = strings.ReplaceAll(x.Kind, "_", " ")
	}
	return x
}

// samePosting selects the imported applications to the posting an application
// ($2, of user $1) is for, as the application history relates them.
const samePosting = `WITH same AS MATERIALIZED (SELECT DISTINCT e->>'id' AS id FROM applications a
	JOIN effective_job_matches m ON m.user_id=a.user_id AND m.job_id=a.job_id
	CROSS JOIN LATERAL jsonb_array_elements(m.application_history->'entries') e
	WHERE a.user_id=$1 AND a.id=$2 AND e->>'relation'='same_role' AND NOT e ? 'job_id') `

// importedEvents gives each import its application and, when it says more, the
// outcome it was imported with. One that proved no application by itself, such
// as an alert, says nothing here: only its later outcomes do.
func importedEvents(ctx context.Context, tx pgx.Tx, userID, id string) ([]models.TimelineEvent, error) {
	rows, err := tx.Query(ctx, samePosting+`SELECT h.id::text, h.record, h.imported_at
		FROM external_application_history h JOIN same ON same.id=h.id::text
		WHERE h.user_id=$1 AND h.record->>'status'<>'unknown' AND h.record->>'evidence_kind' NOT IN ('alert','generic_receipt')
		ORDER BY h.imported_at, h.id`, userID, id)
	if err != nil {
		return nil, err
	}
	out := []models.TimelineEvent{}
	var of string
	var in models.ExternalApplicationInput
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&of, &in, &at}, func() error {
		x := models.TimelineEvent{ID: "external_application:" + of, Kind: "external_application", OccurredAt: in.AppliedAt, RecordedAt: at,
			Summary: "Applied, says an imported record"}
		if in.EvidenceKind == "application_receipt" {
			x.Kind, x.Summary = "external_receipt", "The employer confirmed the application, says an imported receipt"
		}
		out = append(out, external(x, in.EvidenceKind))
		if in.Status != "applied" {
			x.ID += ":outcome"
			x.Kind, x.OccurredAt, x.Summary = "external_outcome", in.OutcomeAt, outcomeSummary(in.Status)
			out = append(out, external(x, in.EvidenceKind))
		}
		in = models.ExternalApplicationInput{}
		return nil
	})
	return out, err
}

func outcomeEvents(ctx context.Context, tx pgx.Tx, userID, id string) ([]models.TimelineEvent, error) {
	rows, err := tx.Query(ctx, samePosting+`SELECT o.id::text, o.event, o.recorded_at
		FROM external_application_outcomes o JOIN same ON same.id=o.history_id::text
		WHERE o.user_id=$1 ORDER BY o.recorded_at, o.id`, userID, id)
	if err != nil {
		return nil, err
	}
	out := []models.TimelineEvent{}
	var of string
	var in models.ExternalOutcomeInput
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&of, &in, &at}, func() error {
		out = append(out, external(models.TimelineEvent{ID: "external_outcome:" + of, Kind: "external_outcome", OccurredAt: in.OccurredAt,
			RecordedAt: at, Summary: outcomeSummary(in.Status)}, in.EvidenceKind))
		in = models.ExternalOutcomeInput{}
		return nil
	})
	return out, err
}

func outcomeSummary(status string) string {
	switch status {
	case "interview":
		return "Invited to an interview, says an imported record"
	case "rejected":
		return "Rejected, says an imported record"
	case "offer":
		return "Offer received, says an imported record"
	case "withdrawn":
		return "Application withdrawn, says an imported record"
	}
	return "Applied, says an imported record"
}

func external(x models.TimelineEvent, kind string) models.TimelineEvent {
	x.Actor, x.Certainty = "external", "reported"
	x.EvidenceKind = kind
	return x
}

// correctionEvents are the profile corrections proposed from the application's
// creation until it was made, the ones that could change what it says, and what
// the user decided about each. A decision from before its time was kept stands
// on the proposal, without a time.
func correctionEvents(ctx context.Context, tx pgx.Tx, userID, id string, limit int) ([]models.TimelineEvent, int, error) {
	rows, err := tx.Query(ctx, `SELECT r.id::text, r.status, coalesce(r.proposal->>'proposed_by'=$3, false), step.kind, step.at,
			r.applied_at IS NOT NULL, r.closed_at IS NOT NULL, count(*) OVER ()
		FROM profile_repairs r JOIN applications a ON a.user_id=r.user_id
			CROSS JOIN LATERAL (VALUES ('proposed', r.created_at), ('applied', r.applied_at),
				(CASE WHEN r.status='restored' THEN 'restored' ELSE 'rejected' END, r.closed_at)) step(kind, at)
		WHERE a.user_id=$1 AND a.id=$2 AND step.at IS NOT NULL AND r.created_at >= a.created_at
			AND r.created_at < COALESCE((SELECT min(e.created_at) FROM application_events e WHERE e.application_id=a.id
				AND e.event_type='status_changed' AND e.to_status NOT IN ('draft','ready')), 'infinity')
		ORDER BY step.at DESC, r.id DESC, step.kind DESC LIMIT $4`, userID, id, RepairByAgent, limit)
	if err != nil {
		return nil, 0, err
	}
	out, total := []models.TimelineEvent{}, 0
	var of, status, kind string
	var byAgent, applied, closed bool
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&of, &status, &byAgent, &kind, &at, &applied, &closed, &total}, func() error {
		x := models.TimelineEvent{ID: "profile_repair:" + of + ":" + kind, Kind: "correction_" + kind, OccurredAt: at.UTC().Format(time.RFC3339Nano), RecordedAt: at,
			Actor: "user", Certainty: "recorded", Summary: correctionSummary[kind]}
		if kind == "proposed" {
			if byAgent {
				x.Actor = "agent"
			}
			switch {
			case status == "pending":
				x.Detail = "It waits for your decision."
			case status == "applied" && !applied:
				x.Detail = "You applied it later."
			case status == "rejected" && !closed:
				x.Detail = "You rejected it later."
			case status == "restored" && !(applied && closed):
				x.Detail = "You applied it later, and then took it back."
			}
		}
		out = append(out, x)
		return nil
	})
	return out, total, err
}

var correctionSummary = map[string]string{
	"proposed": "A correction to your profile was proposed",
	"applied":  "A proposed correction to your profile was applied",
	"restored": "A correction to your profile was taken back",
	"rejected": "A proposed correction to your profile was rejected",
}
