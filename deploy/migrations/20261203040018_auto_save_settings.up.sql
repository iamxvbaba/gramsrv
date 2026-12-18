-- Account media autosave settings (account.get/saveAutoSaveSettings and
-- account.deleteAutoSaveExceptions), stored as JSON alongside the other
-- account_settings singleton columns.
ALTER TABLE public.account_settings
    ADD COLUMN IF NOT EXISTS auto_save_json text DEFAULT '' NOT NULL;
