-- Layer 239 contacts.block until_date: optional temporary block expiry.
ALTER TABLE contact_blocks
    ADD COLUMN IF NOT EXISTS until_date integer NOT NULL DEFAULT 0 CHECK (until_date >= 0);
