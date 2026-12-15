-- Default administrator rights a bot requests for itself when added to a
-- group (for_channels = false) or a channel (for_channels = true). Backs the
-- Bot API setMyDefaultAdministratorRights / getMyDefaultAdministratorRights.
CREATE TABLE IF NOT EXISTS bot_default_admin_rights (
    bot_user_id BIGINT NOT NULL REFERENCES bots(bot_user_id) ON DELETE CASCADE,
    for_channels BOOLEAN NOT NULL,
    rights JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (bot_user_id, for_channels)
);
