package manager

// Relay turns contain metadata only. Prompts, responses, credentials and
// provider diagnostics never enter the catalog. An open row blocks a retry
// until the frontend explicitly acknowledges the uncertain outcome.
const schemaV15 = `
CREATE TABLE IF NOT EXISTS relay_turns (
	provider TEXT NOT NULL,
	session_id TEXT NOT NULL,
	request_id TEXT NOT NULL,
	profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	activation INTEGER NOT NULL,
	backend_id TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL CHECK (state IN ('pending', 'completed', 'acknowledged')),
	started_at TIMESTAMP NOT NULL,
	completed_at TIMESTAMP,
	acknowledged_at TIMESTAMP,
	PRIMARY KEY (provider, session_id, request_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS relay_turn_open ON relay_turns(provider, session_id)
	WHERE state <> 'acknowledged';
CREATE INDEX IF NOT EXISTS relay_turns_by_session ON relay_turns(provider, session_id, started_at);
`
