DROP INDEX IF EXISTS public.channel_member_events_period_idx;
DROP INDEX IF EXISTS public.channel_member_events_replay_idx;
-- Intentionally do not delete leave/kick/ban rows: the table also contains live
-- membership exit events written after the migration, and the backfilled rows
-- cannot be distinguished safely from runtime rows. Dropping the indexes is the
-- safe rollback boundary; the ledger data is harmless when the feature is off.
