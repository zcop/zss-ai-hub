package manager

// Weekly window events are bounded metadata used to evaluate the automatic
// start and defensive follow-up mechanisms. No prompts, credentials or
// provider response text are stored here.
const schemaV16 = `
CREATE TABLE IF NOT EXISTS weekly_window_events (
	 id INTEGER PRIMARY KEY AUTOINCREMENT,
	 provider TEXT NOT NULL,
	 profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	stage TEXT NOT NULL CHECK (stage IN ('observation', 'initial', 'defensive')),
	outcome TEXT NOT NULL CHECK (outcome IN ('observed', 'verified', 'unanchored', 'started', 'unverified', 'failed', 'skipped')),
	 observed_at TIMESTAMP NOT NULL,
	 reset_at TIMESTAMP,
	 reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS weekly_window_events_by_profile
	ON weekly_window_events(provider, profile_id, observed_at);
`
