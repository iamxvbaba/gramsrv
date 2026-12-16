DROP INDEX IF EXISTS public.story_views_reaction_date_idx;

ALTER TABLE public.story_views
    DROP COLUMN IF EXISTS reaction_date;
