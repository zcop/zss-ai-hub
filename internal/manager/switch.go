package manager

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var errNoActive = errors.New("no active profile, select one with zai switch or specify a profile to launch")

type SwitchOptions struct {
	RestartDaemon bool
}

// Switch installs the selected login in the shared working home. The
// provider's sessions and configuration stay in that home across switches.
func (m *Manager) Switch(ctx context.Context, name string) (Profile, error) {
	if !profileName.MatchString(name) {
		return Profile{}, errProfileName
	}
	return m.switchTarget(ctx, name, "", activationOptions{})
}

// SwitchProfile accepts a profile name or a ready profile's stable reference.
func (m *Manager) SwitchProfile(ctx context.Context, ref string, options SwitchOptions) (Profile, error) {
	opts := activationOptions{restartDaemon: options.RestartDaemon}
	if id, byID := strings.CutPrefix(ref, "@"); byID {
		opts.requireReady = true
		return m.switchTarget(ctx, "", id, opts)
	}
	if !profileName.MatchString(ref) {
		return Profile{}, errProfileName
	}
	return m.switchTarget(ctx, ref, "", opts)
}

// SwitchReady is for a UI selection by stable ID. Require a fresh successful
// live observation even if the selected row changed since the last redraw.
func (m *Manager) SwitchReady(ctx context.Context, id string) (Profile, error) {
	return m.switchTarget(ctx, "", id, activationOptions{requireReady: true})
}

// ActivateSavedProfileByID is an explicit activation of a saved login,
// including a profile that has just completed its sign-in.
func (m *Manager) ActivateSavedProfileByID(ctx context.Context, id string) (Profile, error) {
	if id == "" {
		return Profile{}, ErrProfileUnavailable
	}
	return m.switchTarget(ctx, "", id, activationOptions{})
}

// SwitchRelay only changes the relay selection. The worker lease is verified
// inside the activation transaction so a shutdown cannot cause a file swap.
func (m *Manager) SwitchRelay(ctx context.Context, id string) (Profile, error) {
	return m.switchTarget(ctx, "", id, activationOptions{requireReady: true, relayOnly: true})
}

func (m *Manager) switchTarget(ctx context.Context, name, id string, opts activationOptions) (Profile, error) {
	if opts.requireReady && id == "" {
		return Profile{}, errors.New("missing profile ID")
	}
	r, err := m.selectTarget(ctx, name, id, "manual", opts)
	if err != nil {
		return Profile{}, err
	}
	return r.display(), nil
}

func (m *Manager) selectTarget(ctx context.Context, name, id, reason string, opts activationOptions) (record, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return record{}, err
	}
	defer tx.Rollback()
	var r record
	switch {
	case id != "":
		r, err = m.lookupID(tx, id)
	case name != "":
		r, err = m.lookup(tx, name)
	default:
		r, err = m.active(tx)
	}
	if err != nil {
		return record{}, err
	}
	if err := r.canLaunch(); err != nil {
		return record{}, err
	}
	if r.busy(time.Now()) {
		return record{}, ErrProfileBusy
	}
	checkErr := m.observe(&r)
	if err := r.saveObservation(tx); err != nil {
		return record{}, err
	}
	if checkErr == nil && opts.requireReady && (r.health(time.Now()) != "ready" || r.familyHeld(r.PrimaryFamily(), time.Now())) {
		checkErr = errors.New("profile is not ready, refresh its usage before selecting")
	}
	if checkErr != nil {
		return record{}, errors.Join(checkErr, tx.Commit())
	}
	if err := m.activate(ctx, tx, &r, reason, opts); err != nil {
		return record{}, err
	}
	r.Active = true
	return r, nil
}

func (m *Manager) active(tx *sql.Tx) (record, error) {
	r, err := scanRecord(m.provider, tx.QueryRow(profileQuery+" AND p.removed_at IS NULL AND a.profile_id IS NOT NULL", m.provider.ID()))
	if errors.Is(err, sql.ErrNoRows) {
		return record{}, errNoActive
	}
	return r, err
}

func (m *Manager) selectProfile(tx *sql.Tx, id, reason string) error {
	provider := m.provider.ID()
	var previous sql.NullString
	err := tx.QueryRow("SELECT profile_id FROM active_profiles WHERE provider=?", provider).Scan(&previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if previous.String == id {
		return nil
	}
	// A pending or confirmed native rejection belongs to one activation.
	// Switching away and back must not revive it.
	if previous.Valid && quotaFamilies(m.provider).CombinedPoolLimits {
		if _, err := tx.Exec("DELETE FROM relay_checks WHERE profile_id=? AND (health GLOB ? OR health=?)", previous.String, workerQuotaPrefix+"*", workerAuthCheck); err != nil {
			return err
		}
	}
	if id == "" {
		_, err = tx.Exec("DELETE FROM active_profiles WHERE provider=?", provider)
	} else {
		_, err = tx.Exec(`INSERT INTO active_profiles(provider,profile_id) VALUES(?,?)
		    ON CONFLICT(provider) DO UPDATE SET profile_id=excluded.profile_id`, provider, id)
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO switch_history(provider,previous_id,profile_id,reason,switched_at,previous_name,profile_name)
		VALUES(?1,?2,NULLIF(?3,''),?4,?5,
			(SELECT name FROM profiles WHERE id=?2), (SELECT name FROM profiles WHERE id=?3))`, provider, previous, id, reason, time.Now().UTC())
	return err
}
