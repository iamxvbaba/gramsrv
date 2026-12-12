-- Layer 237 account SIM-bind state and in-flight challenge. This deployment has
-- no telephony backend, so the server keeps only the account-level state and the
-- pending challenge token/code.
CREATE TABLE IF NOT EXISTS sim_bind_state (
    user_id bigint NOT NULL PRIMARY KEY,
    bound boolean NOT NULL DEFAULT false,
    primary_sim boolean NOT NULL DEFAULT false,
    weak boolean NOT NULL DEFAULT false,
    required boolean NOT NULL DEFAULT false,
    restricted boolean NOT NULL DEFAULT false,
    until_date integer NOT NULL DEFAULT 0,
    primary_auth_key text NOT NULL DEFAULT '' CHECK (length(primary_auth_key) <= 16),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS sim_bind_challenge (
    user_id bigint NOT NULL,
    kind text NOT NULL DEFAULT 'code',
    token text NOT NULL DEFAULT '',
    phone_code_hash text NOT NULL DEFAULT '',
    expires integer NOT NULL DEFAULT 0,
    numbers text[] NOT NULL DEFAULT '{}',
    attempts integer NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, kind)
);
