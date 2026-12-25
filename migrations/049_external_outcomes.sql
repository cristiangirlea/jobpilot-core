-- What became of an imported application, added later as events. The import itself, its dates and its evidence never
-- change, and neither does an event: there is no statement that updates or deletes one.
CREATE TABLE IF NOT EXISTS external_application_outcomes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    history_id uuid NOT NULL REFERENCES external_application_history(id) ON DELETE CASCADE,
    event_key text NOT NULL,
    event jsonb NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE(user_id, event_key)
);
CREATE INDEX IF NOT EXISTS external_outcomes_history ON external_application_outcomes(history_id, recorded_at, id);

-- The event the API works out as the latest, NULL while that is the import's own outcome, and whether the events
-- leave open which one is.
ALTER TABLE external_application_history ADD COLUMN IF NOT EXISTS latest_outcome jsonb;
ALTER TABLE external_application_history ADD COLUMN IF NOT EXISTS outcome_unclear boolean NOT NULL DEFAULT false;

-- As in 030, with the latest outcome and its evidence. A record that proved no application counts once an outcome does.
CREATE OR REPLACE VIEW application_history_imported AS
SELECT h.user_id, h.id::text AS fact_id, h.employer_keys AS company_keys, h.canonical_url AS posting_url,
    coalesce(h.record->>'title', '') AS title, history_day(h.record->>'applied_at') AS applied_day,
    jsonb_strip_nulls(jsonb_build_object('id', h.id::text, 'employer', h.record->>'employer', 'title', coalesce(h.record->>'title', ''),
        'requisition', h.requisition, 'canonical_url', h.canonical_url, 'applied_at', coalesce(h.record->>'applied_at', ''),
        'outcome_at', CASE WHEN h.latest_outcome IS NULL THEN coalesce(h.record->>'outcome_at', '') ELSE coalesce(h.latest_outcome->>'occurred_at', '') END,
        'status', now_known.o->>'status', 'source', now_known.o->>'source',
        'evidence_kind', now_known.o->>'evidence_kind', 'evidence_ref', now_known.o->>'evidence_ref',
        'outcome_unclear', CASE WHEN h.outcome_unclear THEN true END,
        'cv_label', nullif(h.record->>'cv_version', ''))) AS entry
FROM external_application_history h
CROSS JOIN LATERAL (SELECT coalesce(h.latest_outcome, h.record) AS o) now_known
WHERE now_known.o->>'status' <> 'unknown' AND now_known.o->>'evidence_kind' NOT IN ('alert', 'generic_receipt');
