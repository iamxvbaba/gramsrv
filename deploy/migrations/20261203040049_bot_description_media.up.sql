-- Layer 239 bots.setBotInfo description_photo / description_document snapshots.
ALTER TABLE bots
    ADD COLUMN IF NOT EXISTS description_photo jsonb NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS description_document jsonb NOT NULL DEFAULT '{}'::jsonb;
