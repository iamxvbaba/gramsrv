ALTER TABLE public.polls
    ADD COLUMN IF NOT EXISTS answer_metadata jsonb NOT NULL DEFAULT '[]'::jsonb;

UPDATE public.polls
SET answer_metadata = COALESCE((
    SELECT jsonb_agg(jsonb_build_object('option', opt))
    FROM jsonb_array_elements(options) AS opt
), '[]'::jsonb)
WHERE answer_metadata = '[]'::jsonb
  AND jsonb_typeof(options) = 'array'
  AND jsonb_array_length(options) > 0;
