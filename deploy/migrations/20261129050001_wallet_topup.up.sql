-- Wallet on-ramp: the crypto amount that settlement credits to the buyer's
-- internal TON wallet for a wallet_topup intent. Zero for the Stars/Premium
-- products, which settle through their own aggregates.
ALTER TABLE public.payment_intents
    ADD COLUMN crypto_amount_nanoton BIGINT NOT NULL DEFAULT 0;
