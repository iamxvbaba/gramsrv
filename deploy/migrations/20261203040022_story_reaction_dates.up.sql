-- Stage 2 channel statistics (Stats-B): separate story reaction event dates
-- from the original view date. Existing rows with a reaction use the shared
-- row date as the only available historical evidence; new writes preserve the
-- view date and update reaction_date independently.
ALTER TABLE public.story_views
    ADD COLUMN IF NOT EXISTS reaction_date integer DEFAULT 0 NOT NULL;

UPDATE public.story_views
SET reaction_date = date
WHERE reaction_date = 0
  AND reaction IS NOT NULL
  AND reaction <> '{}'::jsonb
  AND reaction <> 'null'::jsonb;

CREATE INDEX IF NOT EXISTS story_views_reaction_date_idx
    ON public.story_views (owner_peer_type, owner_peer_id, story_id, reaction_date);
