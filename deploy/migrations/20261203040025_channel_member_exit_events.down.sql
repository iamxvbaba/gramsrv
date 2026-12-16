DROP INDEX IF EXISTS public.channel_member_events_period_idx;
DROP INDEX IF EXISTS public.channel_member_events_replay_idx;
DELETE FROM public.channel_member_events WHERE event_type IN ('leave', 'kick', 'ban');
