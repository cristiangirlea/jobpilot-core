-- When an aggregator may be asked again where its posting applies, after an answer that named no employer page or a
-- failed request. NULL: never asked.
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS employer_lookup_after TIMESTAMPTZ;
