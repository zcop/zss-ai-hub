package manager

// The streak belongs to the checked login. Credential replacement already
// clears its live_checks row, including this count.
const schemaV6 = `
ALTER TABLE live_checks ADD COLUMN consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_failures >= 0);
`
