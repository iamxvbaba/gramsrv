-- Payment provider checkouts: one row per external invoice fronting a Stars or
-- Premium fiat form. The token is the public checkout identifier carried by the
-- web checkout URL and the client credentials; provider_payment_id is the
-- gateway's invoice id used to match callbacks. status is pending until a
-- verified callback flips it to paid.
CREATE TABLE public.payment_intents (
    token TEXT PRIMARY KEY,
    form_id BIGINT NOT NULL,
    buyer_user_id BIGINT NOT NULL,
    product TEXT NOT NULL,
    provider TEXT NOT NULL DEFAULT '',
    provider_payment_id TEXT NOT NULL DEFAULT '',
    pay_url TEXT NOT NULL DEFAULT '',
    display_currency TEXT NOT NULL DEFAULT '',
    display_amount BIGINT NOT NULL DEFAULT 0,
    charge_currency TEXT NOT NULL DEFAULT '',
    charge_amount TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'paid', 'failed', 'expired')),
    created_at BIGINT NOT NULL DEFAULT 0,
    expires_at BIGINT NOT NULL DEFAULT 0,
    paid_at BIGINT NOT NULL DEFAULT 0,
    settled_at BIGINT NOT NULL DEFAULT 0,
    settle_attempts INTEGER NOT NULL DEFAULT 0,
    needs_attention BOOLEAN NOT NULL DEFAULT FALSE
);

CREATE INDEX payment_intents_form_idx ON public.payment_intents (form_id);
CREATE INDEX payment_intents_buyer_idx ON public.payment_intents (buyer_user_id);
-- The reconciler reads paid, unsettled, not-yet-flagged rows in paid_at order.
CREATE INDEX payment_intents_reconcile_idx
    ON public.payment_intents (paid_at)
    WHERE status = 'paid' AND settled_at = 0 AND needs_attention = FALSE;
CREATE INDEX payment_intents_expiry_idx
    ON public.payment_intents (expires_at)
    WHERE status = 'pending';
CREATE UNIQUE INDEX payment_intents_provider_payment_idx
    ON public.payment_intents (provider, provider_payment_id)
    WHERE provider_payment_id <> '';
