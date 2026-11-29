DROP INDEX IF EXISTS ton_connect_sessions_token_idx;
ALTER TABLE ton_connect_sessions DROP COLUMN token;
