-- Persist per-account featured sticker/emoji read state so messages.getFeaturedStickers
-- unread sets survive restarts and stay consistent across replicas.
CREATE TABLE IF NOT EXISTS public.featured_sticker_reads (
    user_id bigint NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    set_id bigint NOT NULL,
    read_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, set_id)
);

CREATE INDEX IF NOT EXISTS featured_sticker_reads_user_read_at_idx
    ON public.featured_sticker_reads (user_id, read_at DESC, set_id DESC);