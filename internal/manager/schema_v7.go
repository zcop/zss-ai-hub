package manager

// A successful usage query says nothing about the last model request.
// Keep its outcome separately, subject to the same credential invalidation.
const schemaV7 = `
CREATE INDEX failing_checks ON live_checks(profile_id) WHERE consecutive_failures>0;
CREATE TABLE relay_checks (
 profile_id TEXT PRIMARY KEY NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
 health TEXT NOT NULL,
 http_status INTEGER NOT NULL,
 checked_at TIMESTAMP NOT NULL
);
CREATE TRIGGER invalidate_relay AFTER DELETE ON live_checks
BEGIN
 DELETE FROM relay_checks WHERE profile_id = OLD.profile_id;
END;
CREATE TRIGGER invalidate_relay_login AFTER UPDATE ON credential_observations
WHEN OLD.file_digest IS NOT NEW.file_digest OR OLD.status <> NEW.status
BEGIN
 DELETE FROM relay_checks WHERE profile_id = NEW.profile_id;
END;
`
