-- Admin access lasts as long as the session, so when the provider last
-- authenticated the user no longer matters.
ALTER TABLE sessions DROP COLUMN authenticated_at;
ALTER TABLE sessions DROP COLUMN auth_time_known;
