-- When a correction last replaced facts of the profile that applications are written from.
ALTER TABLE user_profiles ADD COLUMN IF NOT EXISTS facts_corrected_at timestamptz;

-- The correction a tailored CV was written after. One from before the latest is not picked for an application by itself.
ALTER TABLE cv_documents ADD COLUMN IF NOT EXISTS facts_as_of timestamptz;
