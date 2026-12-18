-- The donations watcher marks confirmed deposits that can never be priced or
-- credited (unparseable amount or zero Stars) as ignored so they are not
-- re-verified forever on every poll tick.
ALTER TABLE public.donation_deposits
    DROP CONSTRAINT IF EXISTS donation_deposits_status_check;
ALTER TABLE public.donation_deposits
    ADD CONSTRAINT donation_deposits_status_check
    CHECK (status IN ('pending','confirmed','credited','orphaned','ignored'));
