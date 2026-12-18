UPDATE public.donation_deposits SET status = 'orphaned' WHERE status = 'ignored';
ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_status_check;
ALTER TABLE public.donation_deposits
    ADD CONSTRAINT donation_deposits_status_check
    CHECK (status IN ('pending','confirmed','credited','orphaned'));
