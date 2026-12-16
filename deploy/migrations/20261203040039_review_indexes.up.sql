-- Follow-up review index:
-- messages.getDocumentByHash looks up documents by content digest/size/mime
-- among doc:<id> blob rows; without this partial index every call scans file_blobs.
-- file_blobs grows with the deployment, so build the index concurrently outside
-- a transaction block (one statement per migration file).
CREATE INDEX CONCURRENTLY IF NOT EXISTS file_blobs_doc_hash_idx
    ON public.file_blobs (sha256, size, mime_type)
    WHERE location_key ~ '^doc:[0-9]+$';
