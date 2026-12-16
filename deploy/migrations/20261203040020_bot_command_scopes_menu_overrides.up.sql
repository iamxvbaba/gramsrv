-- Scoped bot command lists (bots.setBotCommands / Bot API setMyCommands) and
-- per-user bot menu button overrides (bots.setBotMenuButton / Bot API
-- setChatMenuButton). The legacy default+empty-language command list stays in
-- bots.commands; every other scope/key lives here.
CREATE TABLE bot_command_scopes (
    bot_user_id bigint NOT NULL REFERENCES bots(bot_user_id) ON DELETE CASCADE,
    scope_type text NOT NULL,
    peer_type text NOT NULL DEFAULT '',
    peer_id bigint NOT NULL DEFAULT 0,
    viewer_user_id bigint NOT NULL DEFAULT 0,
    lang_code text NOT NULL DEFAULT '',
    commands jsonb NOT NULL DEFAULT '[]'::jsonb,
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT bot_command_scopes_pkey PRIMARY KEY (bot_user_id, scope_type, peer_type, peer_id, viewer_user_id, lang_code),
    CONSTRAINT bot_command_scopes_scope_type_check CHECK (scope_type = ANY (ARRAY[
        'default'::text, 'users'::text, 'chats'::text, 'chat_admins'::text,
        'peer'::text, 'peer_admins'::text, 'peer_user'::text
    ])),
    CONSTRAINT bot_command_scopes_peer_check CHECK (
        (peer_type = '' AND peer_id = 0) OR
        (peer_type = ANY (ARRAY['user'::text, 'channel'::text]) AND peer_id > 0)
    ),
    CONSTRAINT bot_command_scopes_viewer_check CHECK (viewer_user_id >= 0),
    CONSTRAINT bot_command_scopes_lang_check CHECK (length(lang_code) <= 32)
);

CREATE TABLE bot_menu_button_overrides (
    bot_user_id bigint NOT NULL REFERENCES bots(bot_user_id) ON DELETE CASCADE,
    user_id bigint NOT NULL,
    menu_button_type smallint NOT NULL DEFAULT 0,
    menu_button_text character varying(64) NOT NULL DEFAULT '',
    menu_button_url character varying(512) NOT NULL DEFAULT '',
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT bot_menu_button_overrides_pkey PRIMARY KEY (bot_user_id, user_id),
    CONSTRAINT bot_menu_button_overrides_user_check CHECK (user_id > 0)
);
