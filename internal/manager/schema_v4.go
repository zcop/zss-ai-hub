package manager

// A disabled or removed profile may still have a provider RPC in flight.
// Invalidate its result, retaining the lease until the worker actually exits
// or expires. Immediately re-enabling the profile cannot start a second RPC.
const schemaV4 = `
ALTER TABLE usage_jobs ADD COLUMN cancelled INTEGER NOT NULL DEFAULT 0;
DROP TRIGGER cancel_usage;
CREATE TRIGGER cancel_usage AFTER UPDATE OF enabled, removed_at ON profiles
WHEN NEW.enabled = 0 OR NEW.removed_at IS NOT NULL
BEGIN
	UPDATE usage_jobs SET cancelled=1 WHERE profile_id = NEW.id;
END;
`
