DROP TABLE IF EXISTS public.bot_profile_widget_chat_data;
DROP TABLE IF EXISTS public.bot_profile_widgets;

ALTER TABLE public.bots
    DROP COLUMN IF EXISTS inline_mode,
    DROP COLUMN IF EXISTS inline_feedback,
    DROP COLUMN IF EXISTS bot_business,
    DROP COLUMN IF EXISTS bot_can_manage_bots,
    DROP COLUMN IF EXISTS bot_guestchat,
    DROP COLUMN IF EXISTS bot_guard,
    DROP COLUMN IF EXISTS bot_forum_view,
    DROP COLUMN IF EXISTS bot_forum_can_manage_topics,
    DROP COLUMN IF EXISTS bot_forum_sidebar,
    DROP COLUMN IF EXISTS bot_to_bot_communication_mode,
    DROP COLUMN IF EXISTS callback_mode;
