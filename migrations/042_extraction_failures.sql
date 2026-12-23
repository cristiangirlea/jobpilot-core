-- Postings the model gave no answer for, kept apart so a failure never touches an answer.
CREATE TABLE IF NOT EXISTS extraction_failures (
    job_id uuid NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
    model text NOT NULL,
    prompt_version text NOT NULL,
    text_hash text NOT NULL,
    reason text NOT NULL CHECK (reason IN ('timeout', 'cut_off', 'bad_response', 'status')),
    failed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (job_id, model, prompt_version)
);
