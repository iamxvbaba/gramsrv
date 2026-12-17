-- Stage 2 channel statistics (Stats-B): durable membership exit events.
-- Backfill the final inactive interval for member rows that currently carry a
-- left_at timestamp. Earlier intervals lost by rejoin overwrites before this
-- ledger existed cannot be reconstructed honestly and remain absent.
INSERT INTO public.channel_member_events (
    channel_id, user_id, event_type, event_date, source_kind, inviter_user_id, invite_hash
)
SELECT m.channel_id, m.user_id,
       CASE m.status
           WHEN 'kicked' THEN 'kick'
           WHEN 'banned' THEN 'ban'
           ELSE 'leave'
       END,
       m.left_at, 'unknown', 0, ''
FROM public.channel_members m
WHERE m.left_at > 0
  AND NOT EXISTS (
    SELECT 1 FROM public.channel_member_events e
    WHERE e.channel_id = m.channel_id
      AND e.user_id = m.user_id
      AND e.event_date = m.left_at
      AND e.event_type = CASE m.status
            WHEN 'kicked' THEN 'kick'
            WHEN 'banned' THEN 'ban'
            ELSE 'leave'
          END
      AND e.source_kind = 'unknown'
  );

CREATE INDEX IF NOT EXISTS channel_member_events_replay_idx
    ON public.channel_member_events (channel_id, user_id, event_date, id);

CREATE INDEX IF NOT EXISTS channel_member_events_period_idx
    ON public.channel_member_events (channel_id, event_date, id);
