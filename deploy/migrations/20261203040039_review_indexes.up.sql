-- Follow-up review indexes:
-- messages.getDocumentByHash looks up documents by content digest/size/mime
-- among doc:<id> blob rows; without this partial index every call scans file_blobs.
CREATE INDEX IF NOT EXISTS file_blobs_doc_hash_idx
    ON public.file_blobs (sha256, size, mime_type)
    WHERE location_key ~ '^doc:[0-9]+$';

-- messages.rateTranscribedAudio updates a completed row by public transcription_id;
-- without this index it scans message_transcriptions.
CREATE INDEX IF NOT EXISTS message_transcriptions_done_transcription_id_idx
    ON public.message_transcriptions (transcription_id)
    WHERE status = 'done';