-- Durable wallet movement records resolvable by the client's random_id / message hash.
CREATE TABLE wallet_chain_transactions (
    id             BIGSERIAL   PRIMARY KEY,
    user_id        BIGINT      NOT NULL,
    random_id      BIGINT      NOT NULL DEFAULT 0,
    msg_hash       TEXT        NOT NULL DEFAULT '',
    peer_user_id   BIGINT      NOT NULL DEFAULT 0,
    peer_address   TEXT        NOT NULL DEFAULT '',
    comment        TEXT        NOT NULL DEFAULT '',
    amount_nanoton BIGINT      NOT NULL DEFAULT 0,
    incoming       BOOLEAN     NOT NULL DEFAULT FALSE,
    date           INT         NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX wallet_chain_transactions_user_random_idx
    ON wallet_chain_transactions (user_id, random_id) WHERE random_id <> 0;
CREATE INDEX wallet_chain_transactions_user_msghash_idx
    ON wallet_chain_transactions (user_id, msg_hash) WHERE msg_hash <> '';
