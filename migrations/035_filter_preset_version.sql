-- Raised by every change to a preset; a save that names an older version is refused.
ALTER TABLE filter_presets ADD COLUMN IF NOT EXISTS version bigint NOT NULL DEFAULT 1;
