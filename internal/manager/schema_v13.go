package manager

const schemaV13 = `
CREATE TABLE IF NOT EXISTS outbound_proxies (
	id TEXT PRIMARY KEY NOT NULL,
	name TEXT NOT NULL UNIQUE,
	url TEXT NOT NULL,
	ip TEXT NOT NULL,
	username TEXT NOT NULL DEFAULT '',
	password TEXT NOT NULL DEFAULT '',
	pool TEXT NOT NULL DEFAULT 'manual' CHECK (pool IN ('manual', 'auto-fill', 'dynamic')),
	seats INTEGER NOT NULL CHECK (seats >= 1),
	max_concurrent INTEGER NOT NULL CHECK (max_concurrent >= 1),
	enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
	revision INTEGER NOT NULL DEFAULT 1,
	retry_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS profile_proxy_assignments (
	queue_id INTEGER PRIMARY KEY AUTOINCREMENT,
	profile_id TEXT NOT NULL UNIQUE REFERENCES profiles(id) ON DELETE CASCADE,
	mode TEXT NOT NULL CHECK (mode IN ('manual', 'auto-fill', 'dynamic')),
	proxy_id TEXT REFERENCES outbound_proxies(id) ON DELETE SET NULL,
	CHECK (mode <> 'dynamic' OR proxy_id IS NULL)
);
CREATE INDEX IF NOT EXISTS profile_proxy_members ON profile_proxy_assignments(proxy_id);
`
