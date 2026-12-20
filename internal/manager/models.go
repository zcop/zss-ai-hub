package manager

import (
	"context"
	"crypto/hmac"
	"errors"
	"time"

	"zss.local/zai/internal/manager/provider"
)

// Models lists visible models for a profile, defaulting to the active one.
// Discovery holds the same per-profile lease as usage checks while calling
// the provider.
func (m *Manager) Models(ctx context.Context, name string) ([]Model, error) {
	return m.models(ctx, name, false)
}

// RefreshModels bypasses the model catalog cache for this profile.
func (m *Manager) RefreshModels(ctx context.Context, name string) ([]Model, error) {
	return m.models(ctx, name, true)
}

func (m *Manager) models(ctx context.Context, ref string, refresh bool) ([]Model, error) {
	name, id, err := splitProfileRef(ref)
	if err != nil {
		return nil, err
	}
	adapter, ok := m.provider.(provider.Models)
	if !ok {
		return nil, errors.New("model discovery is unsupported for this provider or platform")
	}
	job, err := m.claimUsageForProfile(ctx, name, id, ref == "", nil)
	if err != nil {
		return nil, err
	}
	defer m.db.Exec("DELETE FROM usage_jobs WHERE profile_id=? AND job_id=?", job.record.ID, job.token)
	if job.raw == nil {
		return nil, errors.New("model discovery requires valid local credentials")
	}
	signature := m.modelCacheSignature(job.record)
	var models []Model
	if !refresh && signature != nil {
		models = m.cachedModels(ctx, job.record.ID, signature)
	}
	fromCache := models != nil
	if !fromCache {
		if err := m.allowNativeNetwork(ctx, m.db, job.record.ID); err != nil {
			return nil, err
		}
		models, err = adapter.ListModels(ctx, job.record.home, job.raw)
		if err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !m.jobActive(ctx, job) || m.unchanged(job.record, job.raw) != nil {
		return nil, errors.New("profile changed during model discovery, check the profile and retry")
	}
	if !fromCache && signature != nil && hmac.Equal(signature, m.modelCacheSignature(job.record)) {
		m.saveModels(ctx, job, signature, models, time.Now().UTC())
	}
	return models, nil
}
