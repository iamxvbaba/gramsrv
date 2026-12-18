-- Stage 2 channel statistics (Stats-B): event-date indexes for bounded stats
-- scans that group across stories/messages, plus poll vote-event retention.
CREATE INDEX IF NOT EXISTS channel_message_reactions_stats_date_idx
    ON public.channel_message_reactions (channel_id, reaction_date);

CREATE INDEX IF NOT EXISTS story_views_owner_view_date_idx
    ON public.story_views (owner_peer_type, owner_peer_id, date);

CREATE INDEX IF NOT EXISTS story_views_owner_reaction_date_idx
    ON public.story_views (owner_peer_type, owner_peer_id, reaction_date);

CREATE INDEX IF NOT EXISTS stories_owner_date_idx
    ON public.stories (owner_peer_type, owner_peer_id, date DESC)
    WHERE NOT deleted;

CREATE INDEX IF NOT EXISTS poll_vote_events_retention_idx
    ON public.poll_vote_events (event_date, id);
