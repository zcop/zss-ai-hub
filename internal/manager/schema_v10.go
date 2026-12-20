package manager

const schemaV10 = `
CREATE TABLE model_cache (
    profile_id TEXT PRIMARY KEY REFERENCES profiles(id) ON DELETE CASCADE,
    signature BLOB NOT NULL,
    observed_at TIMESTAMP NOT NULL,
    models TEXT NOT NULL
);
CREATE TABLE external_usage (
    profile_id TEXT PRIMARY KEY REFERENCES profiles(id) ON DELETE CASCADE,
    snapshot TEXT NOT NULL
);`
