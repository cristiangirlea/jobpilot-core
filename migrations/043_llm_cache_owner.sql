-- A cached answer is drafted from one account's profile or CV, so it belongs to that account and is
-- deleted with it.
ALTER TABLE llm_cache ADD COLUMN IF NOT EXISTS user_id uuid REFERENCES users(id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS llm_cache_user_idx ON llm_cache(user_id);

-- Rows from before name no account, and nothing can look them up any more: the key now holds the account.
DELETE FROM llm_cache WHERE user_id IS NULL;

-- An older API still running, or rolled back to, caches nothing rather than an answer nobody owns.
ALTER TABLE llm_cache ALTER COLUMN user_id SET NOT NULL;
