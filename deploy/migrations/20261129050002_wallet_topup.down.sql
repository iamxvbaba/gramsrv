DROP INDEX IF EXISTS public.ton_transactions_command_uniq;
ALTER TABLE public.ton_transactions
    DROP COLUMN IF EXISTS command_key;

ALTER TABLE public.payment_intents
    DROP COLUMN IF EXISTS crypto_amount_nanoton;
