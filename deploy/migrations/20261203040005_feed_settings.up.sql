-- Layer 237 feed settings and hidden channels. The feed posts still live in
-- channel_messages; these tables hold the per-user settings projection
-- (feedSettings) and the set of channels the viewer hid from the feed
-- (feed.hiddenChannel).
CREATE TABLE IF NOT EXISTS feed_settings (
    user_id bigint NOT NULL PRIMARY KEY,
    exclude_archive boolean NOT NULL DEFAULT false,
    open_added boolean NOT NULL DEFAULT false,
    expanded_view boolean NOT NULL DEFAULT false,
    filter_ids integer[] NOT NULL DEFAULT '{}',
    for_you_translate_to_lang text NOT NULL DEFAULT '',
    for_you_do_not_translate_langs text[] NOT NULL DEFAULT '{}',
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS feed_hidden_channels (
    user_id bigint NOT NULL,
    peer_type text NOT NULL,
    peer_id bigint NOT NULL,
    hidden_at integer NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, peer_type, peer_id)
);

CREATE INDEX IF NOT EXISTS feed_hidden_channels_user_hidden_at_idx
    ON feed_hidden_channels (user_id, hidden_at DESC);

-- Channel deletion removes a channel from every viewer's hidden set by peer, so
-- index the peer columns (the primary key's leading user_id makes
-- (peer_type, peer_id) unusable as a prefix).
CREATE INDEX IF NOT EXISTS feed_hidden_channels_peer_idx
    ON feed_hidden_channels (peer_type, peer_id);
