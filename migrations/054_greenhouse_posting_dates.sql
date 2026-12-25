-- The posting date a match was scored with. A job whose date changed since is scored again.
ALTER TABLE job_matches ADD COLUMN IF NOT EXISTS posted_at timestamptz;
UPDATE job_matches m SET posted_at=j.posted_at FROM jobs j WHERE j.id=m.job_id AND m.posted_at IS NULL AND j.posted_at IS NOT NULL;

-- And the text, by its digest: a repost without a date, or a posting its employer edited, is scored again as well. A
-- match without one was written by something that does not say, and counts as current.
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS description_key text GENERATED ALWAYS AS (md5(description)) STORED;
ALTER TABLE job_matches ADD COLUMN IF NOT EXISTS description_key text NOT NULL DEFAULT '';
UPDATE job_matches m SET description_key=j.description_key FROM jobs j WHERE j.id=m.job_id AND m.description_key='';

-- Greenhouse jobs were stored with the day their posting was last edited as the day it was posted. An unknown date is
-- true until the next discovery run reads the real one.
UPDATE jobs SET posted_at=NULL WHERE source_provider='greenhouse' AND posted_at IS NOT NULL;
