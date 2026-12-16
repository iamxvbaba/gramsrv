DROP INDEX IF EXISTS public.bot_menu_button_overrides_user_idx;

ALTER TABLE ONLY public.bot_menu_button_overrides
    DROP CONSTRAINT IF EXISTS bot_menu_button_overrides_user_fkey;
