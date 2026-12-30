-- Proposed wording for the cover letter or one form answer of a prepared
-- application. A proposal changes nothing until the user accepts it in the web
-- app, and stays as a record afterwards: accepted, declined or replaced.
CREATE TABLE IF NOT EXISTS outbox_corrections (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    outbox_id     uuid NOT NULL REFERENCES application_outbox(id) ON DELETE CASCADE,
    target        text NOT NULL CHECK (target IN ('cover_letter', 'answer')),
    field         text NOT NULL DEFAULT '',  -- the form field of an answer
    label         text NOT NULL DEFAULT '',  -- its question when proposed
    before        text NOT NULL,             -- the wording it was proposed against
    wording       text NOT NULL CHECK (wording <> ''),
    selections    text[] NOT NULL DEFAULT '{}',
    basis         text NOT NULL CHECK (basis <> ''),
    proposed_by   text NOT NULL CHECK (proposed_by IN ('agent', 'user')),
    status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted', 'declined', 'replaced')),
    entry_version bigint NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    accepted_at   timestamptz,               -- kept when it is replaced or taken back later
    decided_at    timestamptz                -- when it got its present status
);

-- One proposal waits, and one stands accepted, for each text of an application.
CREATE UNIQUE INDEX IF NOT EXISTS outbox_corrections_open
    ON outbox_corrections (outbox_id, target, field, status) WHERE status IN ('pending', 'accepted');
CREATE INDEX IF NOT EXISTS outbox_corrections_entry ON outbox_corrections (outbox_id, created_at DESC);
