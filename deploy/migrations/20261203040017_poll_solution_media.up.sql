-- Quiz explanation media (inputMediaPoll.solution_media / pollResults.solution_media).
ALTER TABLE public.polls
    ADD COLUMN IF NOT EXISTS solution_media jsonb DEFAULT '{}'::jsonb NOT NULL;
