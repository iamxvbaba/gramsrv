-- Layer 239 account.simBindState additions: limited, prompt, next_check and
-- last_seq. Existing rows default to no restriction and no prompt.
ALTER TABLE sim_bind_state
    ADD COLUMN IF NOT EXISTS limited boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS prompt text NOT NULL DEFAULT '' CHECK (length(prompt) <= 32),
    ADD COLUMN IF NOT EXISTS next_check integer NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_seq bigint NOT NULL DEFAULT 0;
