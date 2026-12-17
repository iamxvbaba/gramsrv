-- The old constraint predates token-aware identities and cannot represent two
-- tokens sharing one transaction/log ordinal. Never delete financial deposit
-- rows to force rollback; stop with an explicit remediation path instead.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM public.donation_deposits
        GROUP BY chain_key, tx_hash, log_index
        HAVING count(*) > 1
    ) THEN
        RAISE EXCEPTION 'cannot downgrade donation deposit token identity while duplicate transaction/log identities exist; reconcile duplicate deposits or restore a pre-upgrade backup';
    END IF;
END $$;
ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_transfer_uniq;
ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_tx_uniq;
ALTER TABLE public.donation_deposits
    ADD CONSTRAINT donation_deposits_tx_uniq
    UNIQUE (chain_key, tx_hash, log_index);
