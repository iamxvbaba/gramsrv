-- Story albums (Layer 237 stories.*Album RPCs), per-story album membership
-- projection, and inline story music documents.
ALTER TABLE public.stories
    ADD COLUMN album_ids integer[] DEFAULT '{}'::integer[] NOT NULL,
    ADD COLUMN music jsonb DEFAULT '{}'::jsonb NOT NULL;

CREATE TABLE public.story_albums (
    owner_peer_type text NOT NULL,
    owner_peer_id bigint NOT NULL,
    album_id integer NOT NULL,
    title text NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    story_ids integer[] DEFAULT '{}'::integer[] NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT story_albums_pkey PRIMARY KEY (owner_peer_type, owner_peer_id, album_id),
    CONSTRAINT story_albums_peer_check CHECK (
        owner_peer_type = ANY (ARRAY['user'::text, 'channel'::text])
        AND owner_peer_id > 0
    ),
    CONSTRAINT story_albums_id_check CHECK (album_id > 0),
    CONSTRAINT story_albums_sort_order_check CHECK (sort_order >= 0),
    CONSTRAINT story_albums_title_check CHECK (char_length(btrim(title)) > 0)
);

CREATE INDEX story_albums_owner_order_idx
    ON public.story_albums (owner_peer_type, owner_peer_id, sort_order, album_id);
