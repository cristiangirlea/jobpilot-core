-- What happened to an application is recorded as it happens in application_events. The outbox row keeps only its present
-- state, so these are the times it still holds. A row without one gets no event: nothing here is worked out or guessed.
-- What a failed one says may name a question of the employer's form, so it stays on the outbox row only.
-- Neither does one taken out of the outbox: its time moved each time that was asked for.
INSERT INTO application_events (user_id, application_id, event_type, metadata, created_at)
SELECT o.user_id, o.application_id, was.kind, was.metadata, was.at
FROM application_outbox o
CROSS JOIN LATERAL (VALUES
    ('prepared', '{}'::jsonb, o.created_at),
    ('approved', '{"actor":"user"}', o.approved_at),
    ('send_attempted', jsonb_strip_nulls(jsonb_build_object('actor', 'sender', 'cv', o.sent_cv - 'filename')), o.submit_attempted_at),
    ('sent', '{"actor":"sender"}', o.sent_at),
    ('not_sent', jsonb_build_object('actor', 'sender',
        'arrived', CASE WHEN o.submit_attempted_at IS NULL THEN 'no' ELSE 'unknown' END),
        CASE WHEN o.status = 'failed' THEN o.updated_at END)) was(kind, metadata, at)
WHERE o.application_id IS NOT NULL AND was.at IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM application_events e WHERE e.application_id = o.application_id AND e.event_type = was.kind);

-- When the user decided about a proposed correction to the profile, unknown for decisions from before.
ALTER TABLE profile_repairs ADD COLUMN IF NOT EXISTS applied_at timestamptz, ADD COLUMN IF NOT EXISTS closed_at timestamptz;

-- Many changes take an approval back: another CV, an answer, a corrected profile. Each says why in the last notice, even
-- when the entry carried the same one from an earlier time.
CREATE OR REPLACE FUNCTION record_approval_withdrawn() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO application_events (user_id, application_id, event_type, metadata, created_at)
    VALUES (NEW.user_id, NEW.application_id, 'approval_withdrawn', jsonb_strip_nulls(jsonb_build_object('actor', 'jobpilot',
        'reason', NEW.notices[cardinality(NEW.notices)])),
        clock_timestamp());
    RETURN NULL;
END
$$;
CREATE OR REPLACE TRIGGER record_approval_withdrawn AFTER UPDATE OF approved_at ON application_outbox
    FOR EACH ROW WHEN (OLD.approved_at IS NOT NULL AND NEW.approved_at IS NULL AND OLD.status IN ('approved', 'sending')
        AND NEW.application_id IS NOT NULL)
    EXECUTE FUNCTION record_approval_withdrawn();
