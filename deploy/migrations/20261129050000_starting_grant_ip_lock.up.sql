-- Lock the one-time starting grants behind a rolling per-address budget so
-- recreating accounts cannot farm the Stars or internal-TON starting balance.
--
-- user_signup_ips records the address the server observed at signup -- the only
-- server-verified signal; the client-declared device tuple is intentionally not
-- trusted. It is the host address for IPv4 and the /64 network for IPv6, and
-- cascades with the account.
--
-- starting_grant_claims is the per-kind rolling budget. fingerprint is
-- HMAC-SHA256(server pepper, kind || address), so the low-entropy address space
-- cannot be enumerated offline from a database dump. A grant is allowed while
-- fewer than the configured budget of claims exist for (kind, fingerprint)
-- within the configured window. Rows are deliberately NOT linked to users: the
-- dangling user_id keeps the budget after an account is deleted, and a retention
-- sweep drops claims once they fall out of the window.
CREATE TABLE user_signup_ips (
    user_id    BIGINT      PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    ip         TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE starting_grant_claims (
    id          BIGSERIAL   PRIMARY KEY,
    kind        TEXT        NOT NULL,
    fingerprint TEXT        NOT NULL,
    user_id     BIGINT      NOT NULL,
    claimed_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX starting_grant_claims_budget_idx
    ON starting_grant_claims (kind, fingerprint, claimed_at);
