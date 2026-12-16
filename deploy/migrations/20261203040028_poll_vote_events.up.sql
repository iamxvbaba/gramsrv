-- Stage 2 channel statistics (Stats-B): durable poll vote-event history.
-- Existing poll_votes rows backfill one vote event at their stored vote_date;
-- earlier overwritten re-votes and retractions cannot be reconstructed.
CREATE TABLE IF NOT EXISTS public.poll_vote_events (
    id bigserial PRIMARY KEY,
    poll_id bigint NOT NULL REFERENCES public.polls(poll_id) ON DELETE CASCADE,
    user_id bigint NOT NULL,
    event_type text NOT NULL,
    event_date integer NOT NULL
);

CREATE INDEX IF NOT EXISTS poll_vote_events_stats_idx
    ON public.poll_vote_events (poll_id, event_date, event_type);

INSERT INTO public.poll_vote_events (poll_id, user_id, event_type, event_date)
SELECT poll_id, user_id, 'vote', vote_date
FROM public.poll_votes
WHERE vote_date > 0;
