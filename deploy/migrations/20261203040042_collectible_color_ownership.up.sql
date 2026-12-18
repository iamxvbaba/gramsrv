-- A collectible peer color is an immutable snapshot tied to a currently owned
-- local collectible gift. Clear it when that gift is transferred, sold, burned,
-- or exported/bound to a different local wallet, mirroring the existing
-- collectible emoji-status trigger. Start by clearing snapshots that became
-- stale before this trigger existed.
UPDATE public.users u
   SET color_collectible = '{}'::jsonb,
       updated_at = now()
 WHERE u.color_collectible <> '{}'::jsonb
   AND NOT EXISTS (
     SELECT 1
     FROM public.unique_star_gifts g
     WHERE u.color_collectible @> jsonb_build_object('collectible_id', g.id)
       AND NOT g.burned
       AND (
         (g.owner_address = '' AND g.owner_peer_type IS NOT DISTINCT FROM 'user' AND g.owner_peer_id IS NOT DISTINCT FROM u.id)
         OR (
           g.owner_address <> '' AND g.gift_address = ''
           AND g.owner_peer_type IS NULL AND g.owner_peer_id IS NULL
           AND EXISTS (
             SELECT 1 FROM public.peer_star_gifts sg
             WHERE sg.id = g.source_saved_gift_id AND sg.owner_peer_type = 'user'
               AND sg.owner_peer_id = u.id AND sg.lifecycle_status = 'exported'
           )
         )
       )
   );
CREATE OR REPLACE FUNCTION public.telesrv_clear_invalid_collectible_color()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE public.users u
     SET color_collectible = '{}'::jsonb,
         updated_at = now()
   WHERE u.color_collectible @> jsonb_build_object('collectible_id', NEW.id)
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
               WHERE sg.id = NEW.source_saved_gift_id AND sg.owner_peer_type = 'user'
                 AND sg.owner_peer_id = u.id AND sg.lifecycle_status = 'exported'
             ))
       )
     );
  RETURN NEW;
END
$$;
DROP TRIGGER IF EXISTS unique_star_gifts_clear_invalid_color ON public.unique_star_gifts;
CREATE TRIGGER unique_star_gifts_clear_invalid_color
AFTER UPDATE OF owner_peer_type, owner_peer_id, owner_address, burned, gift_address
ON public.unique_star_gifts
FOR EACH ROW EXECUTE FUNCTION public.telesrv_clear_invalid_collectible_color();
