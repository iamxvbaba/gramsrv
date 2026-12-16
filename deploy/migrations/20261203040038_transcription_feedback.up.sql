-- Persist messages.rateTranscribedAudio feedback per transcription.
ALTER TABLE public.message_transcriptions
    ADD COLUMN IF NOT EXISTS feedback_good boolean;
