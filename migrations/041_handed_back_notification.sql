-- An application the sender handed back waits for the user to finish it on the employer's site: one notification of
-- its own kind, until it is prepared again, cancelled, deleted or recorded as applied. The feed leaves it out while
-- there is nothing to finish, and looks up the employer's link itself: it is never stored here.

-- Whether there is something to finish: the posting is open, the match is not rejected, and no application to the
-- job was made or withdrawn.
CREATE OR REPLACE FUNCTION handed_back_waits(o application_outbox) RETURNS boolean LANGUAGE sql STABLE AS $$
    SELECT o.status = 'failed'
        AND EXISTS (SELECT 1 FROM jobs j WHERE j.id = o.job_id AND j.closed_at IS NULL)
        AND NOT EXISTS (SELECT 1 FROM effective_job_matches m WHERE m.user_id = o.user_id AND m.job_id = o.job_id AND m.rejected)
        AND NOT EXISTS (SELECT 1 FROM applications a WHERE a.user_id = o.user_id AND a.job_id = o.job_id AND a.status NOT IN ('draft', 'ready'))
        AND NOT EXISTS (SELECT 1 FROM application_history_recorded r WHERE r.user_id = o.user_id AND r.job_id = o.job_id);
$$;

CREATE OR REPLACE FUNCTION notification_open_handed_back(o application_outbox, since timestamptz DEFAULT now())
RETURNS void LANGUAGE sql AS $$
    SELECT notification_open(o.user_id, 'handed_back', o.id::text,
        'Finish the application to ' || j.title || ' at ' || j.company || ' on the employer''s site',
        jsonb_build_object('reason', o.error, 'job_id', o.job_id, 'job_title', j.title, 'company', j.company, 'href', '/outbox'),
        since)
    FROM jobs j WHERE j.id = o.job_id
        AND NOT EXISTS (SELECT 1 FROM application_history_recorded r WHERE r.user_id = o.user_id AND r.job_id = o.job_id);
$$;

CREATE OR REPLACE FUNCTION notify_application_outbox() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'INSERT' AND OLD.status IN ('needs_review', 'ready')
        AND (TG_OP = 'DELETE' OR NEW.status NOT IN ('needs_review', 'ready')) THEN
        PERFORM notification_resolve(OLD.user_id, 'outbox', OLD.id::text);
    END IF;
    IF TG_OP <> 'INSERT' AND OLD.status = 'failed' AND (TG_OP = 'DELETE' OR NEW.status <> 'failed') THEN
        PERFORM notification_resolve(OLD.user_id, 'handed_back', OLD.id::text);
    END IF;
    IF TG_OP <> 'DELETE' AND NEW.status IN ('needs_review', 'ready') THEN
        PERFORM notification_open_outbox(NEW);
    END IF;
    IF TG_OP <> 'DELETE' AND NEW.status = 'failed' AND (TG_OP = 'INSERT' OR OLD.status <> 'failed') THEN
        PERFORM notification_open_handed_back(NEW);
    END IF;
    RETURN NULL;
END
$$;

CREATE OR REPLACE FUNCTION notify_applications() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM notification_resolve(o.user_id, 'handed_back', o.id::text)
        FROM application_outbox o WHERE o.user_id = NEW.user_id AND o.job_id = NEW.job_id;
    RETURN NULL;
END
$$;

CREATE OR REPLACE TRIGGER notify_applications AFTER UPDATE ON applications
    FOR EACH ROW WHEN (NEW.status NOT IN ('draft', 'ready') AND NEW.status IS DISTINCT FROM OLD.status)
    EXECUTE FUNCTION notify_applications();

-- Those handed back before this, dated from then; a rerun adds nothing.
SELECT notification_open_handed_back(o, o.updated_at) FROM application_outbox o
    WHERE o.status = 'failed' AND NOT EXISTS (SELECT 1 FROM notifications n WHERE n.user_id = o.user_id AND n.kind = 'handed_back' AND n.subject_id = o.id::text);
