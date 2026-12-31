-- Layer 239 transcriptionTimestamp vector for voice/upload transcriptions.
ALTER TABLE message_transcriptions
    ADD COLUMN IF NOT EXISTS timestamps jsonb NOT NULL DEFAULT '[]'::jsonb;
