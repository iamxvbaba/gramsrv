-- Lock the one-time starting grants to a single account per signup device so
-- recreating accounts cannot farm the Stars or internal-TON starting balance.
--
-- user_signup_fingerprints stores a hash of the client tuple observed at signup
-- (ip + device_model + system_version + platform), the same tuple the admin
-- "accounts sharing a device" report groups by. Hashing keeps raw client IPs
-- out of this table.
--
-- starting_grant_claims is the per-kind one-time claim: the first account that
-- actually receives a grant for a fingerprint wins the row, every other account
-- signed up from the same device is denied. Accounts without a recorded
-- fingerprint (legacy accounts, bots) are unaffected.
CREATE TABLE user_signup_fingerprints (
    user_id     BIGINT      PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    fingerprint TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX user_signup_fingerprints_fingerprint_idx
    ON user_signup_fingerprints (fingerprint);

CREATE TABLE starting_grant_claims (
    kind        TEXT        NOT NULL,
    fingerprint TEXT        NOT NULL,
    user_id     BIGINT      NOT NULL,
    claimed_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (kind, fingerprint)
);
