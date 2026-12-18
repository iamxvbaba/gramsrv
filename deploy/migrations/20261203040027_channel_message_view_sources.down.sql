DROP INDEX IF EXISTS public.channel_message_viewers_source_stats_idx;
ALTER TABLE public.channel_message_viewers
    DROP COLUMN IF EXISTS source_kind;
