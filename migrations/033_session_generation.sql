-- Raised by a password reset; a browser session signed for an earlier generation is refused.
ALTER TABLE users ADD COLUMN IF NOT EXISTS session_generation bigint NOT NULL DEFAULT 0;
