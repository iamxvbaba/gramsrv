-- Layer 235 per-user peer spam marking: the reporter's messages.reportSpam /
-- messages.reportNotSpam classification of a peer. Viewer-scoped, so a peer can
-- be spam for one user and not another; dialog.spam and peerSettings.spam are
-- projected from this table for the viewing user.
CREATE TABLE IF NOT EXISTS peer_spam (
    user_id bigint NOT NULL,
    peer_type text NOT NULL,
    peer_id bigint NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, peer_type, peer_id)
);
