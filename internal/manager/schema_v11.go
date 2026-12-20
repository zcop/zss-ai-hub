package manager

// Legacy events identify both profiles, but their original names may already
// have changed. Leave those snapshots unknown instead of guessing.
const schemaV11 = `
ALTER TABLE switch_history ADD COLUMN previous_name TEXT;
ALTER TABLE switch_history ADD COLUMN profile_name TEXT;
`
