-- TON Connect wallet sessions and their dapp request queues.
--
-- The session id is a random 63-bit value assigned by the server (not a
-- sequence): the id is the capability the wallet client shares with the dapp,
-- and a sequential id would enumerate.
CREATE TABLE ton_connect_sessions (
    id                BIGINT PRIMARY KEY,
    user_id           BIGINT      NOT NULL,
    dapp_client_id    TEXT        NOT NULL,
    client_id         TEXT        NOT NULL DEFAULT '',
    nonce             BYTEA       NOT NULL DEFAULT ''::bytea,
    manifest_url      TEXT        NOT NULL DEFAULT '',
    manifest_name     TEXT        NOT NULL DEFAULT '',
    manifest_icon_url TEXT        NOT NULL DEFAULT '',
    manifest_error    INT         NOT NULL DEFAULT 0,
    pending           BOOLEAN     NOT NULL DEFAULT TRUE,
    closing           BOOLEAN     NOT NULL DEFAULT FALSE,
    closed            BOOLEAN     NOT NULL DEFAULT FALSE,
    event_id          BIGINT      NOT NULL DEFAULT 0,
    challenge         BYTEA       NOT NULL DEFAULT ''::bytea,
    public_key        BYTEA       NOT NULL DEFAULT ''::bytea,
    address           TEXT        NOT NULL DEFAULT '',
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    date              TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX ton_connect_sessions_user_idx ON ton_connect_sessions (user_id, id DESC);

CREATE TABLE ton_connect_requests (
    session_id       BIGINT      NOT NULL REFERENCES ton_connect_sessions (id) ON DELETE CASCADE,
    msg_id           INT         NOT NULL,
    app_request_id   TEXT        NOT NULL DEFAULT '',
    body             BYTEA       NOT NULL DEFAULT ''::bytea,
    expires_at       TIMESTAMPTZ,
    topic            TEXT        NOT NULL DEFAULT '',
    trace_id         TEXT        NOT NULL DEFAULT '',
    state            TEXT        NOT NULL DEFAULT 'pending',
    challenge_answer BYTEA       NOT NULL DEFAULT ''::bytea,
    response         BYTEA       NOT NULL DEFAULT ''::bytea,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (session_id, msg_id)
);
