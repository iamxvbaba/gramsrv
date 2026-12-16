-- Per-user, per-channel default group-call join-as identity
-- (phone.saveDefaultGroupCallJoinAs / channelFull.groupcall_default_join_as).
CREATE TABLE IF NOT EXISTS public.channel_default_join_as (
    user_id bigint NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    channel_id bigint NOT NULL REFERENCES public.channels(id) ON DELETE CASCADE,
    peer_type text NOT NULL,
    peer_id bigint NOT NULL,
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT channel_default_join_as_pkey PRIMARY KEY (user_id, channel_id),
    CONSTRAINT channel_default_join_as_peer_type_check CHECK (peer_type = ANY (ARRAY['user'::text, 'channel'::text])),
    CONSTRAINT channel_default_join_as_peer_id_check CHECK (peer_id > 0)
);
