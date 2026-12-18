ALTER TABLE public.group_calls
    DROP COLUMN IF EXISTS record_video_active,
    DROP COLUMN IF EXISTS record_start_date;
