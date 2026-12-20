package manager

const schemaV12 = `
CREATE TABLE profile_installations (
	profile_id TEXT PRIMARY KEY NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
	installation_id TEXT NOT NULL
);
`
