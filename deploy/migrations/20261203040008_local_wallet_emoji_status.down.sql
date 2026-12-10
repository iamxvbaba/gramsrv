WITH cleared AS (
  UPDATE public.users u
     SET emoji_status_document_id = 0,
         emoji_status_until = 0,
         emoji_status_collectible_id = NULL,
         emoji_status_collectible = '{}'::jsonb,
         updated_at = now()
    FROM public.unique_star_gifts g
   WHERE u.emoji_status_collectible_id = g.id AND g.owner_address <> ''
  RETURNING u.id
), advanced AS (
  INSERT INTO public.user_update_watermarks (user_id, contiguous_pts)
  SELECT id, 1 FROM cleared
  ON CONFLICT (user_id) DO UPDATE
     SET contiguous_pts = user_update_watermarks.contiguous_pts + 1, updated_at = now()
  RETURNING user_id, contiguous_pts
), events AS (
  INSERT INTO public.user_update_events (
    user_id, pts, pts_count, date, event_type, peer_type, peer_id, emoji_status_payload
  )
  SELECT user_id, contiguous_pts, 1, EXTRACT(EPOCH FROM clock_timestamp())::integer,
         'user_emoji_status', 'user', user_id, '{}'::jsonb
    FROM advanced
  RETURNING user_id, pts
)
INSERT INTO public.dispatch_outbox (
  target_user_id, pts, event_type, exclude_auth_key_id, exclude_session_id
)
SELECT user_id, pts, 'user_emoji_status', 0, 0 FROM events;
CREATE OR REPLACE FUNCTION public.telesrv_clear_invalid_collectible_emoji_status()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  cleared_user_id bigint;
  cleared_pts integer;
  event_date integer;
BEGIN
  event_date := EXTRACT(EPOCH FROM clock_timestamp())::integer;
  FOR cleared_user_id IN
    UPDATE public.users u
       SET emoji_status_document_id = 0,
           emoji_status_until = 0,
           emoji_status_collectible_id = NULL,
           emoji_status_collectible = '{}'::jsonb,
           updated_at = now()
     WHERE u.emoji_status_collectible_id = NEW.id
       AND (
         NEW.burned
         OR NEW.owner_address <> ''
         OR NEW.owner_peer_type IS DISTINCT FROM 'user'
         OR NEW.owner_peer_id IS DISTINCT FROM u.id
       )
     RETURNING u.id
  LOOP
    INSERT INTO public.user_update_watermarks (user_id, contiguous_pts)
    VALUES (cleared_user_id, 0)
    ON CONFLICT (user_id) DO NOTHING;
    UPDATE public.user_update_watermarks
       SET contiguous_pts = contiguous_pts + 1,
           updated_at = now()
     WHERE user_id = cleared_user_id
     RETURNING contiguous_pts INTO cleared_pts;
    INSERT INTO public.user_update_events (
      user_id, pts, pts_count, date, event_type,
      peer_type, peer_id, emoji_status_payload
    ) VALUES (
      cleared_user_id, cleared_pts, 1, event_date, 'user_emoji_status',
      'user', cleared_user_id, '{}'::jsonb
    );
    INSERT INTO public.dispatch_outbox (
      target_user_id, pts, event_type, exclude_auth_key_id, exclude_session_id
    ) VALUES (
      cleared_user_id, cleared_pts, 'user_emoji_status', 0, 0
    );
  END LOOP;
  RETURN NEW;
END
$$;
DROP TRIGGER unique_star_gifts_clear_invalid_emoji_status ON public.unique_star_gifts;
CREATE TRIGGER unique_star_gifts_clear_invalid_emoji_status
AFTER UPDATE OF owner_peer_type, owner_peer_id, owner_address, burned
ON public.unique_star_gifts
FOR EACH ROW EXECUTE FUNCTION public.telesrv_clear_invalid_collectible_emoji_status();
