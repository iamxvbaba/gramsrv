ALTER TABLE sim_bind_state
    DROP COLUMN IF EXISTS last_seq,
    DROP COLUMN IF EXISTS next_check,
    DROP COLUMN IF EXISTS prompt,
    DROP COLUMN IF EXISTS limited;
