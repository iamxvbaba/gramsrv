-- Configuration Center persistence (see docs/configuration-center.md).
--
-- server_config holds the live, effective non-secret overrides (one row per
-- key). config_revisions is the immutable history; config_changes records the
-- per-key diff of each revision using only SHA-256 hashes (CFG-013), so no
-- value -- secret or not -- is duplicated outside server_config/revisions.
CREATE TABLE server_config (
    key         text PRIMARY KEY,
    value       text NOT NULL,
    version     bigint NOT NULL,
    updated_by  text NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE config_revisions (
    version     bigint PRIMARY KEY,
    snapshot    jsonb NOT NULL,
    actor       text NOT NULL,
    reason      text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    applied_at  timestamptz
);

CREATE TABLE config_changes (
    id          bigserial PRIMARY KEY,
    version     bigint NOT NULL REFERENCES config_revisions(version) ON DELETE CASCADE,
    feature_id  text NOT NULL,
    config_key  text NOT NULL,
    action      text NOT NULL,
    old_hash    text,
    new_hash    text
);

CREATE SEQUENCE server_config_version_seq;

CREATE INDEX config_changes_version_idx ON config_changes (version);
CREATE INDEX config_changes_feature_idx ON config_changes (feature_id);
