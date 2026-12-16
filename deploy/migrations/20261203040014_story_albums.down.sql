DROP INDEX IF EXISTS public.story_albums_owner_order_idx;
DROP TABLE IF EXISTS public.story_albums;
ALTER TABLE public.stories
    DROP COLUMN IF EXISTS music,
    DROP COLUMN IF EXISTS album_ids;
