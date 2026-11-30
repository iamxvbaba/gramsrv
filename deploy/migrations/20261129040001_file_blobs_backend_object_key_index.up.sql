-- file_blobs is keyed by location_key, so every read that groups or filters by
-- content identity was a sequential scan: the admin storage inventory
-- (GROUP BY backend, object_key plus ORDER BY over the whole table on each
-- page), the orphan purge's per-key reference check
-- (COUNT(*) WHERE backend = $1 AND object_key = $2), and the orphan report's
-- referenced-key set. The table grows with the deployment, so make those
-- index-backed.

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_file_blobs_backend_object_key
  ON public.file_blobs (backend, object_key);
