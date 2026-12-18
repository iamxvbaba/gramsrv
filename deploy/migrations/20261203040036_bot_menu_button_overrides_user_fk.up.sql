-- Per-user bot menu button overrides target real users: remove stale rows and
-- enforce the users FK so account deletion cascades the override rows.
DELETE FROM public.bot_menu_button_overrides o
WHERE NOT EXISTS (SELECT 1 FROM public.users u WHERE u.id = o.user_id);

ALTER TABLE ONLY public.bot_menu_button_overrides
    ADD CONSTRAINT bot_menu_button_overrides_user_fkey
    FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;

CREATE INDEX IF NOT EXISTS bot_menu_button_overrides_user_idx
    ON public.bot_menu_button_overrides (user_id);
