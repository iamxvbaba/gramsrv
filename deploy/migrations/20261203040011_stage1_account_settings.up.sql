-- Stage 1 account settings persistence: auto-download presets and authorization TTL.
ALTER TABLE public.account_settings
    ADD COLUMN IF NOT EXISTS auto_download_json text DEFAULT '' NOT NULL,
    ADD COLUMN IF NOT EXISTS authorization_ttl_days integer DEFAULT 180 NOT NULL;
