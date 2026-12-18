ALTER TABLE public.account_settings
    DROP COLUMN IF EXISTS authorization_ttl_days,
    DROP COLUMN IF EXISTS auto_download_json;
