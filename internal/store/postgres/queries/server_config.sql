-- Configuration Center queries (see docs/configuration-center.md).
--
-- Applies are serialized by an advisory lock plus an optimistic version check,
-- so multiple instances converge on the same revision (Phase B exit criteria).

-- name: LockServerConfig :exec
SELECT pg_advisory_xact_lock(sqlc.arg(lock_key)::bigint);

-- name: CurrentServerConfigVersion :one
SELECT COALESCE(MAX(version), 0)::bigint AS version FROM config_revisions;

-- name: NextServerConfigVersion :one
SELECT nextval('server_config_version_seq')::bigint AS version;

-- name: InsertConfigRevision :exec
INSERT INTO config_revisions (version, snapshot, actor, reason)
VALUES ($1, $2, $3, $4);

-- name: MarkConfigRevisionsApplied :exec
UPDATE config_revisions
SET applied_at = now()
WHERE version <= $1 AND applied_at IS NULL;

-- name: InsertConfigChange :exec
INSERT INTO config_changes (version, feature_id, config_key, action, old_hash, new_hash)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: UpsertServerConfig :exec
INSERT INTO server_config (key, value, version, updated_by, updated_at)
VALUES ($1, $2, $3, $4, now())
ON CONFLICT (key) DO UPDATE
SET value = EXCLUDED.value, version = EXCLUDED.version,
    updated_by = EXCLUDED.updated_by, updated_at = now();

-- name: DeleteServerConfig :exec
DELETE FROM server_config WHERE key = $1;

-- name: ListServerConfig :many
SELECT key, value, version, updated_by, updated_at
FROM server_config
ORDER BY key;

-- name: GetServerConfigValue :one
SELECT value FROM server_config WHERE key = $1;

-- name: GetConfigRevision :one
SELECT version, snapshot, actor, reason, created_at, applied_at
FROM config_revisions
WHERE version = $1;

-- name: ListConfigRevisions :many
SELECT version, snapshot, actor, reason, created_at, applied_at
FROM config_revisions
ORDER BY version DESC
LIMIT $1 OFFSET $2;

-- name: ListConfigChangesByVersion :many
SELECT version, feature_id, config_key, action, old_hash, new_hash
FROM config_changes
WHERE version = $1
ORDER BY config_key;

-- name: ListConfigRevisionsForFeature :many
SELECT DISTINCT version
FROM config_changes
WHERE feature_id = $1
ORDER BY version DESC
LIMIT $2;

-- name: InsertRestartAck :exec
INSERT INTO config_restart_acks (version, actor, reason) VALUES ($1, $2, $3);

-- name: LatestRestartAckVersion :one
SELECT COALESCE(MAX(version), 0)::bigint AS version FROM config_restart_acks;
