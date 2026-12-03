-- Layer 235 bot profile widgets and bots.setBotSettings capability settings.

-- bots.setBotSettings capability/profile flags stored on the bots row. The
-- capability flags are projected onto user.flags2 (bot_business,
-- bot_can_manage_bots, bot_guestchat, bot_guard, bot_forum_view,
-- bot_forum_can_manage_topics, bot_forum_sidebar).
ALTER TABLE public.bots
    ADD COLUMN inline_mode boolean DEFAULT false NOT NULL,
    ADD COLUMN inline_feedback integer DEFAULT 0 NOT NULL,
    ADD COLUMN bot_business boolean DEFAULT false NOT NULL,
    ADD COLUMN bot_can_manage_bots boolean DEFAULT false NOT NULL,
    ADD COLUMN bot_guestchat boolean DEFAULT false NOT NULL,
    ADD COLUMN bot_guard boolean DEFAULT false NOT NULL,
    ADD COLUMN bot_forum_view boolean DEFAULT false NOT NULL,
    ADD COLUMN bot_forum_can_manage_topics boolean DEFAULT false NOT NULL,
    ADD COLUMN bot_forum_sidebar boolean DEFAULT false NOT NULL,
    ADD COLUMN bot_to_bot_communication_mode boolean DEFAULT false NOT NULL,
    ADD COLUMN callback_mode text DEFAULT '' NOT NULL;

-- A bot owns at most one profile widget (botProfileWidget), keyed by its own
-- user id and separate from the message-attached bot_widgets table.
CREATE TABLE public.bot_profile_widgets (
    bot_user_id bigint PRIMARY KEY,
    can_query boolean DEFAULT true NOT NULL,
    background_query boolean DEFAULT false NOT NULL,
    payload bytea DEFAULT '\x' NOT NULL,
    public_data text DEFAULT '' NOT NULL,
    public_data_hash bigint DEFAULT 0 NOT NULL,
    cache_time integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);

-- Per-viewer chat_data attached to a bot's profile widget via
-- bots.editProfileWidgetChatData (projected to that viewer only).
CREATE TABLE public.bot_profile_widget_chat_data (
    bot_user_id bigint NOT NULL,
    user_id bigint NOT NULL,
    chat_data text DEFAULT '' NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    PRIMARY KEY (bot_user_id, user_id)
);
