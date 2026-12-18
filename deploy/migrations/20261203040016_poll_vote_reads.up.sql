-- Per-account read boundary for poll votes (messages.getUnreadPollVotes /
-- messages.readPollVotes), scoped by peer and optional forum topic root.
CREATE TABLE public.poll_vote_reads (
    user_id bigint NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    peer_type text NOT NULL,
    peer_id bigint NOT NULL,
    top_msg_id integer DEFAULT 0 NOT NULL,
    read_until integer DEFAULT 0 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT poll_vote_reads_pkey PRIMARY KEY (user_id, peer_type, peer_id, top_msg_id),
    CONSTRAINT poll_vote_reads_peer_check CHECK (peer_type = ANY (ARRAY['user'::text, 'channel'::text])),
    CONSTRAINT poll_vote_reads_ids_check CHECK (peer_id > 0 AND top_msg_id >= 0 AND read_until >= 0)
);
