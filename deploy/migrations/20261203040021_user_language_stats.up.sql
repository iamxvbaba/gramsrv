-- Stage 2 channel statistics (Stats-B): persist the normalized primary client
-- language for aggregate LanguagesGraph only. Never expose per-user language
-- attribution through stats responses.
ALTER TABLE public.users
    ADD COLUMN IF NOT EXISTS language_code character varying(16) DEFAULT ''::character varying NOT NULL;
