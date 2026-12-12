-- Layer 237 News "Added" feed: the channels a viewer added via
-- channels.joinChannel with for_news. feed.getFeed assembles the Added page
-- from these channels.
CREATE TABLE IF NOT EXISTS feed_news_channels (
    user_id bigint NOT NULL,
    channel_id bigint NOT NULL,
    added_at integer NOT NULL DEFAULT 0,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, channel_id)
);

CREATE INDEX IF NOT EXISTS feed_news_channels_user_added_at_idx
    ON feed_news_channels (user_id, added_at DESC);

-- Channel deletion removes a channel from every viewer's News list by channel_id.
CREATE INDEX IF NOT EXISTS feed_news_channels_channel_id_idx
    ON feed_news_channels (channel_id);
