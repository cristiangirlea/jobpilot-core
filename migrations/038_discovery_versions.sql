-- Raised by every edit of the discovery settings or a source; an edit that names an older version is refused.
ALTER TABLE discovery_settings ADD COLUMN IF NOT EXISTS version bigint NOT NULL DEFAULT 1;
ALTER TABLE discovery_sources ADD COLUMN IF NOT EXISTS version bigint NOT NULL DEFAULT 1;
