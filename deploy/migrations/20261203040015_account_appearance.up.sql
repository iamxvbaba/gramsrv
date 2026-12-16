-- Account saved notification sounds and wallpapers (saveRingtone/uploadRingtone,
-- saveWallPaper/installWallPaper/uploadWallPaper/resetWallPapers).
CREATE TABLE public.account_ringtones (
    user_id bigint NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    document_id bigint NOT NULL REFERENCES public.documents(id) ON DELETE CASCADE,
    sort_order integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT account_ringtones_pkey PRIMARY KEY (user_id, document_id)
);

CREATE INDEX account_ringtones_user_order_idx
    ON public.account_ringtones (user_id, sort_order DESC, document_id DESC);

CREATE TABLE public.account_custom_wallpapers (
    wallpaper_id bigint NOT NULL,
    access_hash bigint NOT NULL,
    slug text NOT NULL,
    creator_user_id bigint NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    document_id bigint NOT NULL REFERENCES public.documents(id) ON DELETE CASCADE,
    for_chat boolean DEFAULT false NOT NULL,
    settings_json text DEFAULT '' NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT account_custom_wallpapers_pkey PRIMARY KEY (wallpaper_id),
    CONSTRAINT account_custom_wallpapers_id_check CHECK (wallpaper_id > 0),
    CONSTRAINT account_custom_wallpapers_slug_check CHECK (char_length(btrim(slug)) > 0),
    CONSTRAINT account_custom_wallpapers_slug_key UNIQUE (slug)
);

CREATE INDEX account_custom_wallpapers_creator_idx
    ON public.account_custom_wallpapers (creator_user_id, created_at DESC, wallpaper_id DESC);

CREATE TABLE public.account_saved_wallpapers (
    user_id bigint NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    ref_kind text NOT NULL,
    ref_id bigint DEFAULT 0 NOT NULL,
    ref_access_hash bigint DEFAULT 0 NOT NULL,
    ref_slug text DEFAULT '' NOT NULL,
    settings_json text DEFAULT '' NOT NULL,
    installed boolean DEFAULT false NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT account_saved_wallpapers_pkey PRIMARY KEY (user_id, ref_kind, ref_id, ref_slug),
    CONSTRAINT account_saved_wallpapers_kind_check CHECK (ref_kind = ANY (ARRAY['custom'::text, 'catalog'::text, 'nofile'::text]))
);

CREATE INDEX account_saved_wallpapers_user_order_idx
    ON public.account_saved_wallpapers (user_id, sort_order DESC, ref_id DESC);
