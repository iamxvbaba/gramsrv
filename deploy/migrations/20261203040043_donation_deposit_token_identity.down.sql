ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_transfer_uniq;
ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_tx_uniq;
-- The old constraint predates token-aware identities and cannot represent two
-- tokens sharing one transaction/log ordinal. Keep the earliest row per old key
-- so rollback succeeds deterministically instead of failing on such data.
DELETE FROM public.donation_deposits d
USING public.donation_deposits keep
WHERE d.chain_key = keep.chain_key
  AND d.tx_hash = keep.tx_hash
  AND d.log_index = keep.log_index
  AND d.id > keep.id;
ALTER TABLE public.donation_deposits
    ADD CONSTRAINT donation_deposits_tx_uniq
    UNIQUE (chain_key, tx_hash, log_index);
