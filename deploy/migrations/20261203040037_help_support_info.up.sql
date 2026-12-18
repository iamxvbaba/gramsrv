-- Persisted help.editUserInfo content per support user so all instances see
-- the same support info and it survives restarts.
CREATE TABLE IF NOT EXISTS public.help_support_info (
    user_id bigint PRIMARY KEY REFERENCES public.users(id) ON DELETE CASCADE,
    message text NOT NULL DEFAULT '',
    entities jsonb NOT NULL DEFAULT '[]'::jsonb,
    author text NOT NULL DEFAULT '',
    date integer NOT NULL DEFAULT 0,
    updated_at timestamp with time zone NOT NULL DEFAULT now()
);
