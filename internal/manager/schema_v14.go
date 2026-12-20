package manager

// Zero means unlimited. Replace only the constrained column so the foreign
// keys from profile_proxy_assignments stay intact. Keep every saved limit.
const schemaV14 = `
ALTER TABLE outbound_proxies RENAME COLUMN max_concurrent TO previous_limit;
ALTER TABLE outbound_proxies ADD COLUMN max_concurrent INTEGER NOT NULL DEFAULT 0 CHECK (max_concurrent >= 0);
UPDATE outbound_proxies SET max_concurrent = previous_limit;
ALTER TABLE outbound_proxies DROP COLUMN previous_limit;
`
