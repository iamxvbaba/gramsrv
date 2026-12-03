-- name: GetBotProfileWidget :one
SELECT * FROM bot_profile_widgets WHERE bot_user_id = $1;

-- name: UpsertBotProfileWidget :exec
INSERT INTO bot_profile_widgets (
    bot_user_id, can_query, background_query, payload, public_data, public_data_hash, cache_time, updated_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, now())
ON CONFLICT (bot_user_id) DO UPDATE SET
    can_query = EXCLUDED.can_query,
    background_query = EXCLUDED.background_query,
    payload = EXCLUDED.payload,
    public_data = EXCLUDED.public_data,
    public_data_hash = EXCLUDED.public_data_hash,
    cache_time = EXCLUDED.cache_time,
    updated_at = now();

-- name: GetBotProfileWidgetChatData :one
SELECT chat_data FROM bot_profile_widget_chat_data WHERE bot_user_id = $1 AND user_id = $2;

-- name: UpsertBotProfileWidgetChatData :exec
INSERT INTO bot_profile_widget_chat_data (bot_user_id, user_id, chat_data, updated_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (bot_user_id, user_id) DO UPDATE SET
    chat_data = EXCLUDED.chat_data,
    updated_at = now();
