-- One active filter preset per account. Saves keep to it under the account's lock; an account
-- left with several keeps its newest (on a tie, the lowest id, as the history policy view picks),
-- and the database refuses a second one from now on.
UPDATE filter_presets f SET active = false, version = version + 1
WHERE f.active AND EXISTS (
    SELECT 1 FROM filter_presets n
    WHERE n.user_id = f.user_id AND n.active
      AND (n.created_at > f.created_at OR (n.created_at = f.created_at AND n.id < f.id))
);
CREATE UNIQUE INDEX IF NOT EXISTS filter_presets_one_active ON filter_presets(user_id) WHERE active;
