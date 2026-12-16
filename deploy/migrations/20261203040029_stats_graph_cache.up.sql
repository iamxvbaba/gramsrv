-- Stage 2/3 statistics (Stats-C): shared short-lived async graph cache.
-- Entries are bounded by expires_at and reclaimed by the retention worker.
CREATE TABLE IF NOT EXISTS public.stats_graph_cache (
    cache_key text PRIMARY KEY,
    graph_json text NOT NULL,
    expires_at bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS stats_graph_cache_expires_idx
    ON public.stats_graph_cache (expires_at);
