-- Per-session authorization settings for account.changeAuthorizationSettings
-- and account.setAuthorizationTTL. session_ttl_days=0 inherits the account's
-- authorization_ttl_days default; a positive value overrides it for this session.
ALTER TABLE public.authorizations
    ADD COLUMN IF NOT EXISTS encrypted_requests_disabled boolean DEFAULT false NOT NULL,
    ADD COLUMN IF NOT EXISTS call_requests_disabled boolean DEFAULT false NOT NULL,
    ADD COLUMN IF NOT EXISTS unconfirmed boolean DEFAULT false NOT NULL,
    ADD COLUMN IF NOT EXISTS session_ttl_days integer DEFAULT 0 NOT NULL;
