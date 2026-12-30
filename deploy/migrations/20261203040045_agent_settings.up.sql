-- Layer 239 per-account agent configuration. Only connected-key metadata is
-- stored (provider, last four characters, connection date); provider API keys
-- are never persisted.
CREATE TABLE IF NOT EXISTS agent_settings (
    user_id bigint NOT NULL PRIMARY KEY,
    keys jsonb NOT NULL DEFAULT '[]'::jsonb,
    active_provider text NOT NULL DEFAULT '' CHECK (length(active_provider) <= 64),
    model text NOT NULL DEFAULT '' CHECK (length(model) <= 128),
    model_name text NOT NULL DEFAULT '' CHECK (length(model_name) <= 128),
    effort text NOT NULL DEFAULT '' CHECK (length(effort) <= 64),
    updated_at timestamptz NOT NULL DEFAULT now()
);
