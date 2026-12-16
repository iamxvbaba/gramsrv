ALTER TABLE public.group_calls
    ADD COLUMN IF NOT EXISTS record_start_date integer DEFAULT 0 NOT NULL,
    ADD COLUMN IF NOT EXISTS record_video_active boolean DEFAULT false NOT NULL;
