UPDATE public.unique_star_gifts
   SET owner_address = lower(owner_address)
 WHERE gift_address = '' AND owner_peer_type IS NULL AND owner_peer_id IS NULL
   AND owner_address ~ '^0:[0-9A-Fa-f]{64}$' AND owner_address <> lower(owner_address);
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
         OR NOT (
           (NEW.owner_address = '' AND NEW.owner_peer_type IS NOT DISTINCT FROM 'user' AND NEW.owner_peer_id IS NOT DISTINCT FROM u.id)
           OR (NEW.owner_address <> '' AND NEW.gift_address = ''
               AND (
                 NEW.owner_address = OLD.owner_address OR (
                   OLD.owner_address = '' AND OLD.owner_peer_type IS NOT DISTINCT FROM 'user' AND OLD.owner_peer_id IS NOT DISTINCT FROM u.id
                   AND COALESCE(current_setting('telesrv.local_wallet_status_bind', true), '') =
                       NEW.id::text || ':' || u.id::text || ':' || NEW.owner_address
                 )
               )
               AND NEW.owner_peer_type IS NULL AND NEW.owner_peer_id IS NULL
               AND EXISTS (
                 SELECT 1 FROM public.peer_star_gifts sg
                 WHERE sg.id=NEW.source_saved_gift_id AND sg.owner_peer_type='user'
                   AND sg.owner_peer_id=u.id AND sg.lifecycle_status='exported'
               ))
         )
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
AFTER UPDATE OF owner_peer_type, owner_peer_id, owner_address, burned, gift_address
ON public.unique_star_gifts
FOR EACH ROW EXECUTE FUNCTION public.telesrv_clear_invalid_collectible_emoji_status();
