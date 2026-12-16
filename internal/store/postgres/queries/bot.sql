-- name: InsertBotUser :one
INSERT INTO users (access_hash, phone, first_name, last_name, username, country_code, is_bot, bot_info_version)
VALUES ($1, '', $2, '', $3, '', TRUE, 1)
RETURNING *;

-- name: InsertBot :exec
INSERT INTO bots (bot_user_id, owner_user_id, token_secret)
VALUES ($1, $2, $3);

-- name: GetBot :one
SELECT * FROM bots WHERE bot_user_id = $1;

-- name: ListBotsByOwner :many
-- Exclude the self-owner seed row (owned by the built-in BotFather), consistent
-- with the memory implementation: /mybots and the creation cap count only bots
-- users created via /newbot.
SELECT * FROM bots WHERE owner_user_id = $1 AND bot_user_id <> owner_user_id ORDER BY bot_user_id;

-- name: CountBotsByOwner :one
SELECT COUNT(*) FROM bots WHERE owner_user_id = $1 AND bot_user_id <> owner_user_id;

-- name: UpdateBotTokenSecret :execrows
UPDATE bots SET token_secret = $2, updated_at = now() WHERE bot_user_id = $1;

-- name: UpdateBotCommandsRow :execrows
UPDATE bots SET commands = $2, updated_at = now() WHERE bot_user_id = $1;

-- name: UpdateBotDescriptionRow :execrows
UPDATE bots SET description = $2, updated_at = now() WHERE bot_user_id = $1;

-- name: UpdateBotMenuButtonRow :execrows
UPDATE bots
SET menu_button_type = $2, menu_button_text = $3, menu_button_url = $4, updated_at = now()
WHERE bot_user_id = $1;

-- name: SetBotInlinePlaceholderRow :execrows
UPDATE bots SET inline_placeholder = $2, updated_at = now() WHERE bot_user_id = $1;

-- name: SetBotInlineGeoRow :execrows
UPDATE bots SET bot_inline_geo = $2, updated_at = now() WHERE bot_user_id = $1;

-- name: SetBotNochatsRow :execrows
UPDATE bots SET bot_nochats = $2, updated_at = now() WHERE bot_user_id = $1;

-- name: SetBotChatHistoryRow :execrows
UPDATE bots SET bot_chat_history = $2, updated_at = now() WHERE bot_user_id = $1;

-- name: UpdateBotSettingsRow :execrows
-- Partial bots.setBotSettings update: a NULL narg leaves that setting untouched.
UPDATE bots
SET inline_mode = COALESCE(sqlc.narg(inline_mode), inline_mode),
    inline_placeholder = COALESCE(sqlc.narg(inline_placeholder), inline_placeholder),
    bot_inline_geo = COALESCE(sqlc.narg(bot_inline_geo), bot_inline_geo),
    inline_feedback = COALESCE(sqlc.narg(inline_feedback), inline_feedback),
    bot_nochats = COALESCE(sqlc.narg(bot_nochats), bot_nochats),
    bot_chat_history = COALESCE(sqlc.narg(bot_chat_history), bot_chat_history),
    bot_business = COALESCE(sqlc.narg(bot_business), bot_business),
    bot_can_manage_bots = COALESCE(sqlc.narg(bot_can_manage_bots), bot_can_manage_bots),
    bot_guestchat = COALESCE(sqlc.narg(bot_guestchat), bot_guestchat),
    bot_guard = COALESCE(sqlc.narg(bot_guard), bot_guard),
    bot_forum_view = COALESCE(sqlc.narg(bot_forum_view), bot_forum_view),
    bot_forum_can_manage_topics = COALESCE(sqlc.narg(bot_forum_can_manage_topics), bot_forum_can_manage_topics),
    bot_forum_sidebar = COALESCE(sqlc.narg(bot_forum_sidebar), bot_forum_sidebar),
    bot_to_bot_communication_mode = COALESCE(sqlc.narg(bot_to_bot_communication_mode), bot_to_bot_communication_mode),
    callback_mode = COALESCE(sqlc.narg(callback_mode), callback_mode),
    updated_at = now()
WHERE bot_user_id = $1;

-- name: CanBotSendMessage :one
SELECT EXISTS (
    SELECT 1
    FROM bot_user_permissions
    WHERE bot_user_id = $1 AND user_id = $2
);

-- name: AllowBotSendMessage :one
WITH inserted AS (
    INSERT INTO bot_user_permissions (bot_user_id, user_id, from_request)
    VALUES ($1, $2, $3)
    ON CONFLICT (bot_user_id, user_id) DO NOTHING
    RETURNING 1
),
updated AS (
    UPDATE bot_user_permissions
    SET from_request = bot_user_permissions.from_request OR $3,
        updated_at = now()
    WHERE bot_user_id = $1 AND user_id = $2
      AND NOT EXISTS (SELECT 1 FROM inserted)
      AND $3
      AND NOT from_request
    RETURNING 1
)
SELECT EXISTS (SELECT 1 FROM inserted) AS created;

-- name: BumpBotInfoVersion :one
UPDATE users
SET bot_info_version = bot_info_version + 1, updated_at = now()
WHERE id = $1 AND is_bot
RETURNING bot_info_version;

-- name: UpdateBotProfileFields :one
-- Partially update a bot's users row (setBotInfo's name/about); a NULL parameter means leave that field unchanged.
UPDATE users
SET first_name = COALESCE(sqlc.narg(first_name), first_name),
    about      = COALESCE(sqlc.narg(about), about),
    updated_at = now()
WHERE id = $1 AND is_bot
RETURNING bot_info_version;

-- name: GetBotChatState :one
SELECT * FROM bot_chat_states WHERE bot_user_id = $1 AND user_id = $2;

-- name: UpsertBotChatState :exec
INSERT INTO bot_chat_states (bot_user_id, user_id, state, updated_at)
VALUES ($1, $2, $3, now())
ON CONFLICT (bot_user_id, user_id) DO UPDATE SET state = EXCLUDED.state, updated_at = now();

-- name: DeleteBotChatState :exec
DELETE FROM bot_chat_states WHERE bot_user_id = $1 AND user_id = $2;

-- name: UpsertBotCommandScopeRow :execrows
INSERT INTO bot_command_scopes (
    bot_user_id, scope_type, peer_type, peer_id, viewer_user_id, lang_code, commands, updated_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, now())
ON CONFLICT (bot_user_id, scope_type, peer_type, peer_id, viewer_user_id, lang_code)
DO UPDATE SET commands = EXCLUDED.commands, updated_at = now();

-- name: DeleteBotCommandScopeRow :execrows
DELETE FROM bot_command_scopes
WHERE bot_user_id = $1
  AND scope_type = $2
  AND peer_type = $3
  AND peer_id = $4
  AND viewer_user_id = $5
  AND lang_code = $6;

-- name: GetBotCommandScopeRow :one
SELECT commands
FROM bot_command_scopes
WHERE bot_user_id = $1
  AND scope_type = $2
  AND peer_type = $3
  AND peer_id = $4
  AND viewer_user_id = $5
  AND lang_code = $6;

-- name: CountBotCommandScopes :one
SELECT count(*)::int FROM bot_command_scopes WHERE bot_user_id = $1;

-- name: UpsertBotMenuButtonOverrideRow :execrows
INSERT INTO bot_menu_button_overrides (
    bot_user_id, user_id, menu_button_type, menu_button_text, menu_button_url, updated_at
)
VALUES ($1, $2, $3, $4, $5, now())
ON CONFLICT (bot_user_id, user_id) DO UPDATE SET
    menu_button_type = EXCLUDED.menu_button_type,
    menu_button_text = EXCLUDED.menu_button_text,
    menu_button_url = EXCLUDED.menu_button_url,
    updated_at = now();

-- name: GetBotMenuButtonOverrideRow :one
SELECT menu_button_type, menu_button_text, menu_button_url
FROM bot_menu_button_overrides
WHERE bot_user_id = $1 AND user_id = $2;

-- name: CountBotMenuButtonOverrides :one
SELECT count(*)::int FROM bot_menu_button_overrides WHERE bot_user_id = $1;
