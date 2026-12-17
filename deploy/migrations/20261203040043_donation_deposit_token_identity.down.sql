ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_transfer_uniq;
ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_tx_uniq;
ALTER TABLE public.donation_deposits
    ADD CONSTRAINT donation_deposits_tx_uniq
    UNIQUE (chain_key, tx_hash, log_index);
