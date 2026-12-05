-- Layer 235 feed subsystem: per-user read watermark, interest selections and
-- per-post like/dislike feedback. The posts themselves stay in channel_messages.
CREATE TABLE IF NOT EXISTS feed_read_state (
    user_id bigint NOT NULL,
    filter_id integer NOT NULL,
    position_date integer NOT NULL DEFAULT 0,
    peer_type text NOT NULL DEFAULT '',
    peer_id bigint NOT NULL DEFAULT 0,
    msg_id integer NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, filter_id)
);

CREATE TABLE IF NOT EXISTS feed_post_feedback (
    user_id bigint NOT NULL,
    peer_type text NOT NULL,
    peer_id bigint NOT NULL,
    msg_id integer NOT NULL,
    kind text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, peer_type, peer_id, msg_id)
);

CREATE TABLE IF NOT EXISTS feed_interest_categories (
    user_id bigint NOT NULL PRIMARY KEY,
    category_ids integer[] NOT NULL DEFAULT '{}',
    updated_at timestamptz NOT NULL DEFAULT now()
);
