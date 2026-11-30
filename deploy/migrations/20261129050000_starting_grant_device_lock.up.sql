-- Lock the one-time starting grants to a single account per signup client so
-- recreating accounts cannot farm the Stars or internal-TON starting balance.
--
-- user_signup_ips records the client IP the server observed at signup -- the
-- only server-verified signal; the client-declared device tuple is intentionally
-- not trusted. The row cascades with the account.
--
-- starting_grant_claims is the per-kind one-time claim. fingerprint is
-- HMAC-SHA256(server pepper, kind || ip), so the (low-entropy) address space
-- cannot be enumerated offline from a database dump. The first account that
-- actually receives a grant for an address wins the row; every account signed
-- up from the same address is denied. Rows are deliberately NOT linked to
-- users: the dangling user_id keeps the claim after an account is deleted, and
-- a retention sweep bounds how long an address is remembered.
CREATE TABLE user_signup_ips (
    user_id    BIGINT      PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    ip         TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE starting_grant_claims (
    kind        TEXT        NOT NULL,
    fingerprint TEXT        NOT NULL,
    user_id     BIGINT      NOT NULL,
    claimed_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (kind, fingerprint)
);

CREATE INDEX starting_grant_claims_claimed_at_idx
    ON starting_grant_claims (claimed_at);
