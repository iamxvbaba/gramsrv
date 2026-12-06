-- Telegram Serverless (tgcloud) project store: one row per app plus its
-- deployed modules, static bundles and content-addressed blobs.
CREATE TABLE IF NOT EXISTS serverless_apps (
    app_id     TEXT PRIMARY KEY,
    bot_id     BIGINT NOT NULL DEFAULT 0,
    secret     TEXT NOT NULL,
    revision   BIGINT NOT NULL DEFAULT 0,
    site_hash  TEXT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS serverless_modules (
    app_id TEXT NOT NULL,
    name   TEXT NOT NULL,
    source TEXT NOT NULL,
    PRIMARY KEY (app_id, name)
);

CREATE TABLE IF NOT EXISTS serverless_bundles (
    app_id     TEXT NOT NULL,
    hash       TEXT NOT NULL,
    manifest   JSONB NOT NULL,
    config     JSONB,
    expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (app_id, hash)
);

CREATE TABLE IF NOT EXISTS serverless_blobs (
    app_id TEXT NOT NULL,
    hash   TEXT NOT NULL,
    data   BYTEA NOT NULL,
    PRIMARY KEY (app_id, hash)
);
