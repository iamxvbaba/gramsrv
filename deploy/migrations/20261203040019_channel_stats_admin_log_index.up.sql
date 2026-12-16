-- Stage 2 channel statistics: bounded admin-log scans by period and actor for
-- msg/action/top-admin/top-inviter graphs.
CREATE INDEX IF NOT EXISTS channel_admin_log_events_stats_period_idx
    ON public.channel_admin_log_events (channel_id, event_date, actor_user_id, event_type);
