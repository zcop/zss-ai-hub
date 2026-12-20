package manager

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// ImportSource describes a file-backed profile in another manager. Its source
// paths and stable identifier are never part of the CLI report.
type ImportSource struct {
	Name, Original, Home, Reference string
	Enabled, WasActive              bool
	Hold                            *time.Time
	FamilyHolds                     map[string]time.Time
	RefreshIntervalSeconds          int64
}

// PreviewCatalog opens an existing catalog without migration, recovery or
// a writer lease. An empty installation needs no on-disk catalog to preview.
func PreviewCatalog(root string, adapter Provider) (*Manager, error) {
	path := filepath.Join(root, "catalog.sqlite3")
	if err := privateFile(path); errors.Is(err, os.ErrNotExist) {
		return &Manager{root: root, provider: adapter}, nil
	} else if err != nil {
		return nil, err
	}
	key, err := catalogKey(root, false)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", catalogURI(path)+"?mode=ro&_pragma=busy_timeout(5000)&_time_format=sqlite")
	if err != nil {
		return nil, err
	}
	return &Manager{root: root, provider: adapter, key: key, db: db}, nil
}

type ImportItem struct {
	RefreshIntervalSeconds int64                `json:"refresh_interval_seconds"`
	Source                 string               `json:"source"`
	Name                   string               `json:"name"`
	Enabled                bool                 `json:"enabled"`
	Result                 string               `json:"result"`
	Hold                   *time.Time           `json:"cooldown_until,omitempty"`
	FamilyHolds            map[string]time.Time `json:"family_holds,omitempty"`
}
type ImportReport struct {
	Applied  bool          `json:"applied"`
	Profiles []ImportItem  `json:"profiles"`
	Policy   *SwitchPolicy `json:"policy,omitempty"`
}

// ImportBatch copies only verified credential files into private homes.
// A matching native login stays linked so a newer rotated token wins. Do
// not activate a profile, copy historical health or trust an old session.
func (m *Manager) ImportBatch(ctx context.Context, sources []ImportSource, policy *SwitchPolicy, apply bool) (ImportReport, error) {
	var result ImportReport
	adapter, ok := m.provider.(provider.Activation)
	if !ok {
		return result, errors.New("profile migration requires Linux or macOS")
	}
	if policy != nil {
		if err := policy.validate(); err != nil {
			return result, err
		}
		result.Policy = policy
	}
	var tx *sql.Tx
	var err error
	var version int
	if m.db != nil {
		tx, err = m.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: !apply})
		if err != nil {
			return result, err
		}
		defer tx.Rollback()
		// Read-only previews must also work before the next catalog upgrade.
		if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			return result, err
		}
	} else if apply {
		return result, errors.New("a writable catalog is required")
	}
	if err = m.checkPendingSwitch(); err != nil {
		return result, err
	}
	var created []string
	defer func() {
		if !result.Applied {
			for _, dir := range created {
				os.RemoveAll(dir)
			}
		}
	}()
	var source rowQuerier
	if tx != nil {
		source = tx
	}
	liveHome, err := m.configuredHome(source)
	if err != nil {
		return result, err
	}
	var live record
	if resolved, err := filepath.EvalSymlinks(liveHome); err == nil {
		if err := m.provider.CheckStorage(resolved); err != nil {
			return result, fmt.Errorf("cannot verify file storage in the working home: %w", err)
		}
		live = m.newRecord("", resolved)
		if err = m.observe(&live); err != nil && live.Status != "missing" {
			if live.Status == "storage_error" {
				return result, fmt.Errorf("cannot verify file storage in the working home: %w", err)
			}
			return result, errors.New("cannot verify the existing working login")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	seen := map[string]bool{}
	logins := map[string]bool{}
	references := map[string]bool{}
	for _, s := range sources {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if !profileName.MatchString(s.Name) || seen[s.Name] || s.Reference == "" || references[s.Reference] {
			return result, errors.New("duplicate or invalid profile name after normalization")
		}
		seen[s.Name] = true
		references[s.Reference] = true
		item := ImportItem{Source: s.Original, Name: s.Name, Enabled: s.Enabled, Result: "copy"}
		item.RefreshIntervalSeconds = int64(DefaultRefreshInterval / time.Second)
		if s.Hold != nil && s.Hold.After(time.Now()) {
			item.Hold = s.Hold
		}
		key := m.provider.ID() + ".import." + hex.EncodeToString(m.digest([]byte(s.Reference)))
		var saved string
		err = sql.ErrNoRows
		if tx != nil {
			err = tx.QueryRow("SELECT value FROM settings WHERE key=?", key).Scan(&saved)
		}
		if err == nil {
			if err := m.loadImportedSettings(ctx, tx, &item, saved, version); err != nil {
				return result, err
			}
			item.Result = "already_imported"
			result.Profiles = append(result.Profiles, item)
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return result, err
		}
		if s.RefreshIntervalSeconds != 0 {
			if s.RefreshIntervalSeconds < 60 || s.RefreshIntervalSeconds > int64((1<<63-1)/time.Second) {
				return result, fmt.Errorf("invalid usage check interval for %s", s.Name)
			}
			item.RefreshIntervalSeconds = s.RefreshIntervalSeconds
		}
		item.FamilyHolds, err = m.importFamilyHolds(s.FamilyHolds, time.Now())
		if err != nil {
			return result, fmt.Errorf("profile %s: %w", s.Name, err)
		}
		r := m.newRecord(s.Name, s.Home)
		if resolved, e := filepath.EvalSymlinks(s.Home); e != nil || resolved != s.Home {
			return result, fmt.Errorf("missing or linked credential directory for %s", s.Name)
		}
		if err := m.provider.CheckStorage(s.Home); err != nil {
			return result, fmt.Errorf("source profile %s must use file storage: %w", s.Name, err)
		}
		raw, e := m.inspect(&r)
		if e != nil {
			return result, fmt.Errorf("cannot validate credentials for %s", s.Name)
		}
		source := r
		if live.Status == "saved" && (hmac.Equal(r.digest, live.digest) || s.WasActive && len(r.identity) > 0 && hmac.Equal(r.identity, live.identity)) {
			r = live
			r.Name = s.Name
			item.Result = "link_current"
		}
		if logins[string(r.digest)] {
			return result, fmt.Errorf("duplicate login for %s", s.Name)
		}
		logins[string(r.digest)] = true
		if tx != nil {
			if err = m.unregistered(tx, r.credential, r.digest); err != nil {
				return result, fmt.Errorf("login already registered for %s, check the destination catalog", s.Name)
			}
			var conflict bool
			if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM profiles WHERE provider=? AND name=?)", r.Provider, r.Name).Scan(&conflict); err != nil {
				return result, err
			}
			if conflict {
				return result, fmt.Errorf("profile %s already exists, resolve the name conflict before migration", s.Name)
			}
		}
		if item.Result == "copy" {
			if err = adapter.CheckCapture(r.home, raw); err != nil {
				return result, fmt.Errorf("unsupported credential or storage for %s", s.Name)
			}
			if apply {
				base := m.profileDirectory()
				if err = os.MkdirAll(base, 0700); err != nil {
					return result, err
				}
				dir, e := os.MkdirTemp(base, "profile-")
				if e != nil {
					return result, e
				}
				created = append(created, dir)
				if e = adapter.PrepareProfileHome(dir); e != nil {
					return result, e
				}
				r.home, r.credential = dir, m.provider.CredentialPath(dir)
				if e = replaceFile(r.credential, raw, func() error { return m.unchanged(source, raw) }); e != nil {
					return result, e
				}
				if _, e = m.validatedSnapshot(r); e != nil {
					return result, e
				}
			}
		} else if _, err = m.validatedSnapshot(r); err != nil {
			return result, err
		}
		result.Profiles = append(result.Profiles, item)
		if !apply {
			continue
		}
		r.Enabled = s.Enabled
		r.RefreshIntervalSeconds = item.RefreshIntervalSeconds
		if err = r.insert(tx); err != nil {
			return result, err
		}
		installationID := m.readInstallationID(source.home)
		if installationID == "" && item.Result == "link_current" && source.home != r.home {
			installationID = m.readInstallationID(r.home)
		}
		if err = saveProfileInstallation(tx, r.ID, installationID); err != nil {
			return result, err
		}
		if s.Hold != nil && s.Hold.After(time.Now()) {
			if _, err = tx.Exec("UPDATE profiles SET cooldown_until=? WHERE id=?", s.Hold.UTC(), r.ID); err != nil {
				return result, err
			}
		}
		for family, until := range item.FamilyHolds {
			if _, err = tx.ExecContext(ctx, "INSERT INTO family_holds(profile_id,family,until_at) VALUES(?,?,?)",
				r.ID, family, until.Format(time.RFC3339Nano)); err != nil {
				return result, err
			}
		}
		if _, err = tx.Exec("INSERT INTO settings(key,value) VALUES(?,?)", key, r.ID); err != nil {
			return result, err
		}
	}
	if !apply {
		return result, nil
	}
	if policy != nil {
		previous, err := m.readPolicy(tx)
		if err != nil {
			return result, err
		}
		if err = m.savePolicy(tx, previous, *policy); err != nil {
			return result, err
		}
	}
	if err = tx.Commit(); err != nil {
		return result, err
	}
	result.Applied = true
	return result, nil
}
