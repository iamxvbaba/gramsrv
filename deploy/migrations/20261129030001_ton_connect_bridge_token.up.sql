-- TON Connect bridge capability.
--
-- The session row id is BIGSERIAL, so it enumerates and cannot be used as a
-- capability: anyone could poll another user's request bodies and answers, or
-- inject requests into their session. The bridge now authenticates with an
-- unguessable token carried by the session. Existing rows keep '' and are not
-- reachable through the bridge until they are recreated.
ALTER TABLE ton_connect_sessions ADD COLUMN token TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX ton_connect_sessions_token_idx
    ON ton_connect_sessions (token)
    WHERE token <> '';
