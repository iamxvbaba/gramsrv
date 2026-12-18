-- Follow-up review index:
-- messages.rateTranscribedAudio updates a completed row by public transcription_id;
-- without this index it scans message_transcriptions.
CREATE INDEX IF NOT EXISTS message_transcriptions_done_transcription_id_idx
    ON public.message_transcriptions (transcription_id)
    WHERE status = 'done';
