ALTER TABLE public.authorizations
    DROP COLUMN IF EXISTS session_ttl_days,
    DROP COLUMN IF EXISTS unconfirmed,
    DROP COLUMN IF EXISTS call_requests_disabled,
    DROP COLUMN IF EXISTS encrypted_requests_disabled;
