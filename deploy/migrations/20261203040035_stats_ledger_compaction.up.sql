-- Bounded retention helpers for the stats-only event ledgers and FK cascade
-- paths. channel_member_events has an ON DELETE CASCADE to users, so the
-- deletion path needs a user_id-leading index; the event-date indexes let the
-- retention worker compact expired rows in bounded batches.
CREATE INDEX IF NOT EXISTS channel_member_events_user_idx
    ON public.channel_member_events (user_id);

CREATE INDEX IF NOT EXISTS channel_member_events_retention_idx
    ON public.channel_member_events (event_date, id);

CREATE INDEX IF NOT EXISTS notify_setting_events_retention_idx
    ON public.notify_setting_events (event_date, id);

CREATE INDEX IF NOT EXISTS notify_setting_events_scope_replay_idx
    ON public.notify_setting_events (owner_user_id, scope_kind, peer_type, peer_id, topic_id, event_date, id);
