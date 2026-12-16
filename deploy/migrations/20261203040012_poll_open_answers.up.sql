ALTER TABLE public.polls
    ADD COLUMN IF NOT EXISTS open_answers boolean DEFAULT false NOT NULL;
