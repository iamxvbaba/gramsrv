-- Configuration Center: restart acknowledgement.
--
-- A revision that changed a Restart-class setting leaves its feature showing
-- "Restart pending" until a start records that the persisted configuration was
-- applied. telesrv records one row at boot with the version it applied; the
-- admin derives "pending" from Restart changes newer than the latest ack.
CREATE TABLE config_restart_acks (
    id        bigserial PRIMARY KEY,
    version   bigint NOT NULL,
    actor     text NOT NULL,
    reason    text NOT NULL,
    acked_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX config_restart_acks_version_idx ON config_restart_acks (version);
