-- ERC-20 deposits store a token-local transaction ordinal in log_index. Two
-- watched tokens can emit transfers with the same ordinal in one transaction,
-- so the deposit identity must include token_symbol alongside the ordinal.
ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_tx_uniq;
ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_transfer_uniq;
ALTER TABLE public.donation_deposits
    ADD CONSTRAINT donation_deposits_transfer_uniq
    UNIQUE (chain_key, tx_hash, token_symbol, log_index);
