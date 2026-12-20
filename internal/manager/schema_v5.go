package manager

// The owner of the working file is independent of the launch selection.
// Disabling a profile must not make us lose track of its live token rotation.
// No binding is inferred from a pre-v5 default, which never touched this home.
const schemaV5 = `
CREATE TABLE working_homes (
	provider TEXT PRIMARY KEY NOT NULL,
	profile_id TEXT NOT NULL UNIQUE REFERENCES profiles(id),
	home_path TEXT NOT NULL,
	credential_path TEXT NOT NULL,
	saved_digest BLOB NOT NULL
);
`
