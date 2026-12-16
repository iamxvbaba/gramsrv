-- Stage 2 channel statistics (Stats-B): durable join-source attribution.
-- Existing rows are backfilled as unknown because the source cannot be
-- reconstructed honestly from current channel_members state.
CREATE TABLE IF NOT EXISTS public.channel_member_events (
    id bigserial PRIMARY KEY,
    channel_id bigint NOT NULL REFERENCES public.channels(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    event_type text NOT NULL,
    event_date integer NOT NULL,
    source_kind text NOT NULL DEFAULT 'unknown',
    inviter_user_id bigint NOT NULL DEFAULT 0,
    invite_hash text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS channel_member_events_stats_idx
    ON public.channel_member_events (channel_id, event_type, event_date);
CREATE INDEX IF NOT EXISTS channel_member_events_source_idx
    ON public.channel_member_events (channel_id, source_kind, event_date);
INSERT INTO public.channel_member_events (
    channel_id, user_id, event_type, event_date, source_kind, inviter_user_id
)
SELECT m.channel_id, m.user_id, 'join', m.joined_at, 'unknown',
       CASE WHEN m.inviter_user_id <> m.user_id THEN m.inviter_user_id ELSE 0 END
FROM public.channel_members m
WHERE m.joined_at > 0;
