-- Stage 2 channel statistics (Stats-B): daily rollup snapshots and lease table.
CREATE TABLE IF NOT EXISTS public.channel_stats_daily (
    channel_id bigint NOT NULL REFERENCES public.channels(id) ON DELETE CASCADE,
    day integer NOT NULL,
    rollup jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (channel_id, day)
);

CREATE INDEX IF NOT EXISTS channel_stats_daily_day_idx
    ON public.channel_stats_daily (day);

CREATE TABLE IF NOT EXISTS public.channel_stats_rollup_leases (
    lease_key text PRIMARY KEY,
    owner text NOT NULL,
    expires_at bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS channel_stats_rollup_leases_expires_idx
    ON public.channel_stats_rollup_leases (expires_at);
