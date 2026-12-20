package manager

import (
	"context"
	"errors"

	"zss.local/zai/internal/manager/provider"
)

// Identity reads the selected local login, defaulting to the active profile.
// Parsing the inspected bytes avoids showing another user's details after a
// file swap.
func (m *Manager) Identity(ctx context.Context, name string) (AccountIdentity, error) {
	if name != "" && !profileName.MatchString(name) {
		return AccountIdentity{}, errProfileName
	}
	return m.identity(ctx, m.lookup, name)
}

// IdentityByID resolves the selected profile inside the credential read transaction.
func (m *Manager) IdentityByID(ctx context.Context, id string) (AccountIdentity, error) {
	if id == "" {
		return AccountIdentity{}, ErrProfileUnavailable
	}
	return m.identity(ctx, m.lookupID, id)
}

func (m *Manager) identity(ctx context.Context, lookup profileLookup, target string) (AccountIdentity, error) {
	adapter, ok := m.provider.(provider.Identity)
	if !ok {
		return AccountIdentity{}, errors.New("this provider does not support identity details")
	}
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return AccountIdentity{}, err
	}
	defer tx.Rollback()
	var r record
	if target == "" {
		r, err = m.active(tx)
	} else {
		r, err = lookup(tx, target)
	}
	if err != nil {
		return AccountIdentity{}, err
	}
	raw, checkErr := m.inspect(&r)
	if err := r.saveObservation(tx); err != nil {
		return AccountIdentity{}, err
	}
	if err := tx.Commit(); err != nil {
		return AccountIdentity{}, err
	}
	if checkErr != nil {
		return AccountIdentity{}, checkErr
	}
	details, err := adapter.ParseIdentity(raw, r.AuthMode)
	if err != nil {
		return AccountIdentity{}, err
	}
	details.ID, details.Provider, details.Name = r.ID, r.Provider, r.Name
	details.Active, details.AuthMode, details.ExpiresAt = r.Active, r.AuthMode, r.ExpiresAt
	return details, nil
}
