-- Stage 2 channel statistics (Stats-B): durable notification-setting history
-- for MuteGraph and mute-state replay. Only mute_until is needed for effective
-- channel mute state; other settings remain in notify_settings.
CREATE TABLE IF NOT EXISTS public.notify_setting_events (
    id bigserial PRIMARY KEY,
    owner_user_id bigint NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    event_type text NOT NULL,
    event_date integer NOT NULL,
    scope_kind text NOT NULL DEFAULT '',
    peer_type text NOT NULL DEFAULT '',
    peer_id bigint NOT NULL DEFAULT 0,
    topic_id integer NOT NULL DEFAULT 0,
    mute_until integer
);
CREATE INDEX IF NOT EXISTS notify_setting_events_stats_idx
    ON public.notify_setting_events (owner_user_id, event_date, id);
CREATE INDEX IF NOT EXISTS notify_setting_events_scope_idx
    ON public.notify_setting_events (owner_user_id, scope_kind, peer_type, peer_id, event_date);

-- Record whether pre-existing notify_settings rows had no history. If they
-- existed, snapshot their state at migration time and mark the history start:
-- periods beginning before that point cannot claim mute-state parity. A fresh
-- deployment with no legacy notification rows has complete history from the
-- beginning.
CREATE TABLE IF NOT EXISTS public.notify_setting_history_meta (
    id smallint PRIMARY KEY CHECK (id = 1),
    history_start integer NOT NULL,
    legacy_settings_present boolean NOT NULL
);
INSERT INTO public.notify_setting_history_meta (id, history_start, legacy_settings_present)
SELECT 1,
       CASE WHEN EXISTS (SELECT 1 FROM public.notify_settings) THEN extract(epoch FROM now())::integer ELSE 0 END,
       EXISTS (SELECT 1 FROM public.notify_settings)
ON CONFLICT (id) DO NOTHING;

INSERT INTO public.notify_setting_events (
    owner_user_id, event_type, event_date, scope_kind, peer_type, peer_id, topic_id, mute_until
)
SELECT n.owner_user_id, 'update', m.history_start, n.scope_kind,
       n.peer_type, n.peer_id, n.topic_id, n.mute_until
FROM public.notify_settings n
JOIN public.notify_setting_history_meta m ON m.id = 1
JOIN public.users u ON u.id = n.owner_user_id
WHERE m.legacy_settings_present
  AND m.history_start > 0;
