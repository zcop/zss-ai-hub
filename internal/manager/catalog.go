package manager

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	_ "modernc.org/sqlite"
)

// Read a single catalog row either directly or within a transaction.
type rowQuerier interface {
	QueryRow(string, ...any) *sql.Row
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Each entry advances SQLite user_version by one. Schema changes and the
// initial directory registration commit together under a single writer lock.
var migrations = []string{`
	CREATE TABLE profiles (
		id TEXT PRIMARY KEY NOT NULL,
		provider TEXT NOT NULL,
		name TEXT NOT NULL,
		home_path TEXT NOT NULL,
		credential_path TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
		UNIQUE (provider, name),
		UNIQUE (provider, home_path),
		UNIQUE (provider, credential_path)
	);
	CREATE TABLE credential_observations (
		profile_id TEXT PRIMARY KEY NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
		status TEXT NOT NULL,
		checked_at TIMESTAMP NOT NULL,
		auth_mode TEXT NOT NULL,
		file_digest BLOB,
		identity_digest BLOB,
		last_token_refresh TIMESTAMP,
		expires_at TIMESTAMP
	);
	CREATE TABLE settings (
		key TEXT PRIMARY KEY NOT NULL,
		value TEXT NOT NULL
	);
	CREATE TABLE directory_migrations (
		provider TEXT PRIMARY KEY NOT NULL
	);
`, schemaV2, `ALTER TABLE profiles ADD COLUMN cooldown_until TIMESTAMP;`, schemaV4, schemaV5, schemaV6, schemaV7, schemaV8, schemaV9, schemaV10, schemaV11, schemaV12, schemaV13, schemaV14, schemaV15, schemaV16}

func openCatalog(root string) (*sql.DB, error) {
	path := filepath.Join(root, "catalog.sqlite3")
	// Precreate the file so metadata and SQLite journals are private even
	// when the user's umask would otherwise allow group or world access.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err == nil {
		if err := f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if err := privateFile(path); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", catalogURI(path)+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate&_time_format=sqlite")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Escape query characters in the directory and keep Windows drive letters
// inside the path component of the URI.
func catalogURI(path string) string {
	uri := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}
	return uri.String()
}

func privateFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return fmt.Errorf("%s must be a private regular file", filepath.Base(path))
	}
	return nil
}

func (m *Manager) initialize() error {
	// A normal listing can read the previous snapshot during a credential
	// check. Only request the writer lock when there's work to do.
	var version int
	if err := m.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("open catalog: %w", err)
	}
	if version == len(migrations) {
		var registered bool
		err := m.db.QueryRow("SELECT EXISTS(SELECT 1 FROM directory_migrations WHERE provider=?)", m.provider.ID()).Scan(&registered)
		if err != nil {
			return err
		}
		if registered {
			m.key, err = catalogKey(m.root, false)
			return err
		}
	}

	tx, err := m.db.Begin()
	if err != nil {
		return fmt.Errorf("open catalog: %w", err)
	}
	defer tx.Rollback()
	// A concurrent first run may have completed while we waited.
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > len(migrations) {
		return fmt.Errorf("unsupported catalog version %d", version)
	}
	m.key, err = catalogKey(m.root, version == 0)
	if err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		if _, err := tx.Exec(migrations[i]); err != nil {
			return fmt.Errorf("migrate catalog to version %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			return err
		}
	}
	if err := m.registerDirectories(tx); err != nil {
		return err
	}
	return tx.Commit()
}

const keySize = 32

func catalogKey(root string, firstRun bool) ([]byte, error) {
	path := filepath.Join(root, "catalog.key")
	if err := privateFile(path); err != nil {
		if firstRun && errors.Is(err, fs.ErrNotExist) {
			return createKey(path)
		}
		return nil, fmt.Errorf("restore the original catalog.key: %w", err)
	}
	key, err := readRegularFile(path, keySize)
	if err != nil || len(key) != keySize {
		return nil, errors.New("unusable catalog.key, restore the original file")
	}
	return key, nil
}

// The migration transaction serializes key creation. Only publish complete
// keys so a crash before the first catalog commit can be retried.
func createKey(path string) ([]byte, error) {
	key := make([]byte, keySize)
	rand.Read(key)
	f, err := os.CreateTemp(filepath.Dir(path), ".catalog-key-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(key); err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return nil, err
	}
	return key, nil
}
