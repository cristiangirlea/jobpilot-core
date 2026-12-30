-- last_checked_at is the latest attempt to check a posting's link. verified_at is the last one that got an answer, and
-- check_problem says why the latest got none; checks before this migration did not record which it was.
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS verified_at timestamptz;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS check_problem text NOT NULL DEFAULT '';

-- Every time a posting closed, kept when it reopens.
CREATE TABLE IF NOT EXISTS job_closures (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    job_id uuid NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
    closed_at timestamptz NOT NULL,
    reason text NOT NULL,
    reopened_at timestamptz
);
CREATE INDEX IF NOT EXISTS job_closures_job_idx ON job_closures(job_id, closed_at DESC);

CREATE OR REPLACE FUNCTION keep_job_closure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='UPDATE' AND OLD.closed_at IS NOT NULL AND NEW.closed_at IS DISTINCT FROM OLD.closed_at THEN
        UPDATE job_closures SET reopened_at=now() WHERE job_id=NEW.id AND reopened_at IS NULL;
    END IF;
    IF NEW.closed_at IS NOT NULL AND (TG_OP='INSERT' OR NEW.closed_at IS DISTINCT FROM OLD.closed_at) THEN
        INSERT INTO job_closures(job_id, closed_at, reason) VALUES (NEW.id, NEW.closed_at, NEW.closed_reason);
    END IF;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS jobs_keep_closure ON jobs;
CREATE TRIGGER jobs_keep_closure AFTER INSERT OR UPDATE OF closed_at ON jobs
    FOR EACH ROW EXECUTE FUNCTION keep_job_closure();

INSERT INTO job_closures(job_id, closed_at, reason) SELECT id, closed_at, closed_reason FROM jobs j WHERE closed_at IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM job_closures c WHERE c.job_id=j.id);
