package manager

// Only selected metadata crosses the adapter boundary. Individual HTTP
// responses, credential documents and user identities never enter the catalog.
const schemaV2 = `
ALTER TABLE profiles ADD COLUMN removed_at TIMESTAMP;
CREATE TABLE active_profiles (
	provider TEXT PRIMARY KEY NOT NULL,
	profile_id TEXT NOT NULL REFERENCES profiles(id)
);
CREATE TABLE switch_history (
	id INTEGER PRIMARY KEY,
	provider TEXT NOT NULL,
	previous_id TEXT,
	profile_id TEXT,
	reason TEXT NOT NULL,
	switched_at TIMESTAMP NOT NULL
);
CREATE INDEX switches_by_provider ON switch_history(provider, id);
CREATE TABLE live_checks (
	profile_id TEXT PRIMARY KEY NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	health TEXT NOT NULL,
	http_status INTEGER NOT NULL,
	checked_at TIMESTAMP NOT NULL,
	next_check_at TIMESTAMP NOT NULL,
	retry_at TIMESTAMP
);
CREATE TABLE quota_snapshots (
	profile_id TEXT PRIMARY KEY NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	snapshot TEXT NOT NULL
);
CREATE TABLE usage_jobs (
	profile_id TEXT PRIMARY KEY NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	job_id TEXT NOT NULL,
	expires_at TIMESTAMP NOT NULL
);
CREATE TRIGGER invalidate_usage AFTER UPDATE ON credential_observations
WHEN OLD.file_digest IS NOT NEW.file_digest OR OLD.status <> NEW.status
BEGIN
	DELETE FROM live_checks WHERE profile_id = NEW.profile_id;
	DELETE FROM quota_snapshots WHERE profile_id = NEW.profile_id;
END;
CREATE TRIGGER cancel_usage AFTER UPDATE OF enabled, removed_at ON profiles
WHEN NEW.enabled = 0 OR NEW.removed_at IS NOT NULL
BEGIN
	DELETE FROM usage_jobs WHERE profile_id = NEW.id;
END;
`
