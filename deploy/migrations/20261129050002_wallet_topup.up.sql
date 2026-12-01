-- Wallet on-ramp: the crypto amount that settlement credits to the buyer's
-- internal TON wallet for a wallet_topup intent. Zero for the Stars/Premium
-- products, which settle through their own aggregates.
ALTER TABLE public.payment_intents
    ADD COLUMN crypto_amount_nanoton BIGINT NOT NULL DEFAULT 0;

-- Settlement idempotency: the payment reconciler credits the wallet and then
-- marks the intent settled in two separate steps, so a retry after a lost mark
-- re-runs the credit. A per-command key on ton_transactions lets CreditWalletTon
-- dedupe, like the Stars/Premium products' stable command keys.
ALTER TABLE public.ton_transactions
    ADD COLUMN command_key text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX ton_transactions_command_uniq
    ON public.ton_transactions(user_id, reason, command_key)
    WHERE command_key <> '';
