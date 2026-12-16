-- Stage 2 paid-message privacy helpers: persist hashed no-paid-messages
-- exemption tokens so export/revoke/import is durable across instances.
CREATE TABLE IF NOT EXISTS public.no_paid_messages_tokens (
    owner_user_id bigint NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    token_hash bytea NOT NULL,
    expires integer NOT NULL DEFAULT 0,
    temporary boolean NOT NULL DEFAULT false,
    revoked boolean NOT NULL DEFAULT false,
    created_at integer NOT NULL DEFAULT 0,
    CONSTRAINT no_paid_messages_tokens_pkey PRIMARY KEY (owner_user_id, token_hash),
    CONSTRAINT no_paid_messages_tokens_hash_length_check CHECK (octet_length(token_hash) = 32)
);
CREATE INDEX IF NOT EXISTS no_paid_messages_tokens_owner_active_idx
    ON public.no_paid_messages_tokens (owner_user_id)
    WHERE NOT revoked;
