-- Sign-ups waiting for their emailed link, while the server sends email. The
-- account is created only when the link is opened, with the password chosen
-- there, so a sign-up for an address that already has an account is answered
-- the same way as one for a new address. Only the sha256 digests of the
-- link's token and of the invite code are stored; rows past their expiry are
-- deleted by the next sign-up.
CREATE TABLE IF NOT EXISTS pending_signups (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email text NOT NULL,
    invite_hash text,
    token_hash text NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz
);

CREATE INDEX IF NOT EXISTS pending_signups_expires_idx ON pending_signups(expires_at);
