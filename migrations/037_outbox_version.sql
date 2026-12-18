-- Raised each time an application is prepared again; an approval given for an older version is refused.
ALTER TABLE application_outbox ADD COLUMN IF NOT EXISTS version bigint NOT NULL DEFAULT 1;
