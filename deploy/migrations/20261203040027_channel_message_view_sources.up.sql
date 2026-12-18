-- Stage 2 channel statistics (Stats-B): view source attribution.
-- Existing rows are backfilled as unknown because the original view source
-- cannot be reconstructed from stored message view rows.
ALTER TABLE public.channel_message_viewers
    ADD COLUMN IF NOT EXISTS source_kind text NOT NULL DEFAULT 'unknown';

CREATE INDEX IF NOT EXISTS channel_message_viewers_source_stats_idx
    ON public.channel_message_viewers (channel_id, viewed_at, source_kind);
