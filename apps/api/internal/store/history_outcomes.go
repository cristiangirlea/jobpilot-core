package store

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"jobpilot/core/api/internal/models"
)

var ErrOutcomeConflict = errors.New("this outcome needs reconciliation; preview it again and review the reasons; nothing was overwritten")

// ErrOutcomeInvalid is an outcome that can never be recorded as it is stated.
type ErrOutcomeInvalid string

func (e ErrOutcomeInvalid) Error() string { return string(e) }

// maxOutcomes bounds what one application collects, and so what a preview returns.
const maxOutcomes = 50

// ValidateOutcome checks an outcome on its own. A receipt or an alert proves
// none, and neither does a status without evidence of that kind.
func ValidateOutcome(in models.ExternalOutcomeInput) error {
	fields := []string{in.EventKey, in.Status, in.OccurredAt, in.Source, in.EvidenceRef, in.EvidenceKind}
	for i, v := range fields {
		if i != 2 && strings.TrimSpace(v) == "" {
			return ErrOutcomeInvalid("event_key, status, source, evidence_ref and evidence_kind are required")
		}
		if len(v) > 2000 || strings.ContainsAny(v, "\r\n\x00") {
			return ErrOutcomeInvalid("outcome fields must be single-line references of at most 2000 bytes; do not include email bodies or credentials")
		}
	}
	if _, _, e := historyDate(in.OccurredAt); e != nil {
		return ErrOutcomeInvalid("occurred_at must be empty, YYYY-MM-DD or RFC3339")
	}
	if !slices.Contains([]string{"interview", "rejected", "offer", "withdrawn"}, in.Status) {
		return ErrOutcomeInvalid("an outcome's status must be interview, rejected, offer or withdrawn")
	}
	proves, known := map[string]string{"rejection": "rejected", "interview": "interview", "offer": "offer", "user_confirmation": in.Status}[in.EvidenceKind]
	if !known {
		return ErrOutcomeInvalid("an outcome's evidence_kind must be rejection, interview, offer or user_confirmation; receipts and alerts prove no outcome")
	}
	if proves != in.Status {
		return ErrOutcomeInvalid(in.EvidenceKind + " evidence requires " + proves + " status")
	}
	return nil
}

// outcomeFollows reports whether the dates of two outcomes settle that b came after a.
func outcomeFollows(a, b models.ExternalOutcomeInput) bool {
	at, aDay, aErr := historyDate(a.OccurredAt)
	bt, bDay, bErr := historyDate(b.OccurredAt)
	return aErr == nil && bErr == nil && a.OccurredAt != "" && b.OccurredAt != "" && outcomePrecedes(bt, at, bDay, aDay)
}

func outcomeStage(status string) int {
	switch status {
	case "applied":
		return 0
	case "interview":
		return 1
	}
	return 2
}

// latestOutcome is the last thing known of an application, or nil when that
// is what its import says. The dates come first; between those they leave
// open, a decision follows an interview, and that a receipt. It is unclear
// when different outcomes could still each be the last; a dated one then
// stands before an undated one, and else the one recorded first, so that
// evidence nobody can place replaces no other.
func latestOutcome(record models.ExternalApplicationInput, outcomes []models.ExternalOutcomeInput) (latest *models.ExternalOutcomeInput, unclear bool) {
	all := outcomes
	imported := record.Status != "unknown"
	if imported {
		all = append([]models.ExternalOutcomeInput{{Status: record.Status, OccurredAt: record.OutcomeAt}}, outcomes...)
	}
	last, stage := []int{}, 0
	for i, x := range all {
		if !slices.ContainsFunc(all, func(y models.ExternalOutcomeInput) bool { return outcomeFollows(x, y) }) {
			last, stage = append(last, i), max(stage, outcomeStage(x.Status))
		}
	}
	at := -1
	for _, i := range last {
		if outcomeStage(all[i].Status) < stage {
			continue
		}
		unclear = unclear || at >= 0 && all[at].Status != all[i].Status
		if at < 0 || all[at].OccurredAt == "" && all[i].OccurredAt != "" {
			at = i
		}
	}
	if at < 0 || (imported && at == 0) {
		return nil, unclear
	}
	return &all[at], unclear
}

// addOutcomes gives each application its outcomes in the order they were recorded.
func addOutcomes(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, user string, items []models.ExternalApplication) error {
	at, ids := map[string]int{}, []string{}
	for i, x := range items {
		at[x.ID] = i
		ids = append(ids, x.ID)
	}
	rows, err := db.Query(ctx, `SELECT history_id::text, id::text, event, recorded_at FROM external_application_outcomes
		WHERE user_id=$1 AND history_id=ANY($2::uuid[]) ORDER BY recorded_at, id`, user, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var of string
		var x models.ExternalOutcome
		if err = rows.Scan(&of, &x.ID, &x.ExternalOutcomeInput, &x.RecordedAt); err != nil {
			return err
		}
		items[at[of]].Outcomes = append(items[at[of]].Outcomes, x)
	}
	return rows.Err()
}

// AddExternalOutcome previews or records a later outcome of an imported
// application. Like an import it is serialized per account and committed only
// as it was previewed, against the outcomes stored then.
func (s *Store) AddExternalOutcome(ctx context.Context, user, id string, in models.OutcomeImport, key []byte) (models.OutcomePreview, error) {
	out := models.OutcomePreview{Action: "create", Reasons: []string{}}
	if len(key) == 0 {
		return out, errors.New("history preview key is not set")
	}
	if e := ValidateOutcome(in.Outcome); e != nil {
		return out, e
	}
	if in.Mode != "preview" && in.Mode != "commit" {
		return out, ErrOutcomeInvalid("mode must be preview or commit")
	}
	var application pgtype.UUID
	if application.Scan(id) != nil {
		return out, pgx.ErrNoRows
	}
	// A preview reads one state of the account; a commit reads after its lock.
	options := pgx.TxOptions{}
	if in.Mode == "preview" {
		options = oneState
	}
	tx, e := s.DB.BeginTx(ctx, options)
	if e != nil {
		return out, e
	}
	defer tx.Rollback(ctx)
	if in.Mode == "commit" {
		if _, e = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,169))`, user); e != nil {
			return out, e
		}
	}
	read := func() (models.ExternalApplication, error) {
		x, e := scanHistory(tx.QueryRow(ctx, `SELECT `+historyColumns+` FROM external_application_history WHERE user_id=$1 AND id=$2`, user, application))
		if e != nil {
			return x, e
		}
		one := []models.ExternalApplication{x}
		e = addOutcomes(ctx, tx, user, one)
		return one[0], e
	}
	if out.Application, e = read(); e != nil {
		return out, e
	}
	x, o := out.Application, in.Outcome
	if applied, day, e := historyDate(x.AppliedAt); e == nil && x.AppliedAt != "" && o.OccurredAt != "" {
		if at, atDay, e := historyDate(o.OccurredAt); e == nil && outcomePrecedes(applied, at, day, atDay) {
			return out, ErrOutcomeInvalid("occurred_at cannot precede the application's applied_at")
		}
	}

	var holder string
	var held models.ExternalOutcomeInput
	e = tx.QueryRow(ctx, `SELECT history_id::text, event FROM external_application_outcomes WHERE user_id=$1 AND event_key=$2`, user, o.EventKey).Scan(&holder, &held)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return out, e
	}
	known := []models.ExternalOutcomeInput{}
	for _, y := range x.Outcomes {
		known = append(known, y.ExternalOutcomeInput)
	}
	if e == nil {
		if holder == x.ID && held == o {
			out.Action = "unchanged"
		} else {
			out.Action = "conflict"
			out.Reasons = append(out.Reasons, "This event_key already names another outcome.")
		}
		out.LatestStatus, out.LatestOutcomeAt, out.OutcomeUnclear = x.LatestStatus, x.LatestOutcomeAt, x.OutcomeUnclear
	} else {
		latest, unclear := latestOutcome(x.ExternalApplicationInput, append(slices.Clone(known), o))
		out.LatestStatus, out.LatestOutcomeAt, out.OutcomeUnclear = x.Status, x.OutcomeAt, unclear
		if latest != nil {
			out.LatestStatus, out.LatestOutcomeAt = latest.Status, latest.OccurredAt
		}
		if len(known) >= maxOutcomes {
			out.Action = "conflict"
			out.Reasons = append(out.Reasons, "This application already has as many outcomes as JobPilot keeps.")
		}
		if x.Status == "unknown" {
			out.Reasons = append(out.Reasons, "The imported record does not prove that an application was made; this outcome would.")
		}
		if (x.Source == o.Source && x.EvidenceRef == o.EvidenceRef) || slices.ContainsFunc(known, func(y models.ExternalOutcomeInput) bool {
			return y.Source == o.Source && y.EvidenceRef == o.EvidenceRef
		}) {
			out.Reasons = append(out.Reasons, "The same evidence is already recorded for this application.")
		}
		if unclear {
			out.Reasons = append(out.Reasons, "The evidence does not settle which outcome is the latest.")
		}
		if out.Action == "create" && len(out.Reasons) > 0 {
			out.Action = "review"
		}
	}
	out.PreviewToken = previewToken(key, "history-outcome", struct {
		User        string
		Outcome     models.ExternalOutcomeInput
		Action      string
		Reasons     []string
		Application models.ExternalApplication
	}{user, o, out.Action, out.Reasons, x})
	if in.Mode == "preview" || out.Action == "unchanged" {
		return out, nil
	}
	if (out.Action != "create" && !(out.Action == "review" && in.Reviewed)) || !hmac.Equal([]byte(in.PreviewToken), []byte(out.PreviewToken)) {
		return out, ErrOutcomeConflict
	}
	event, _ := json.Marshal(o)
	if _, e = tx.Exec(ctx, `INSERT INTO external_application_outcomes(user_id,history_id,event_key,event,recorded_at) VALUES($1,$2,$3,$4,$5)`,
		user, application, o.EventKey, event, time.Now()); e != nil {
		return out, e
	}
	latest, unclear := latestOutcome(x.ExternalApplicationInput, append(known, o))
	var stored []byte
	if latest != nil {
		stored, _ = json.Marshal(latest)
	}
	if _, e = tx.Exec(ctx, `UPDATE external_application_history SET latest_outcome=$3, outcome_unclear=$4 WHERE user_id=$1 AND id=$2`, user, application, stored, unclear); e != nil {
		return out, e
	}
	if out.Application, e = read(); e != nil {
		return out, e
	}
	return out, tx.Commit(ctx)
}
