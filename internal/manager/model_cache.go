package manager

import (
	"context"
	"encoding/json"
	"time"

	"zss.local/zai/internal/manager/provider"
)

const modelCacheLifetime = 15 * time.Minute

func (m *Manager) modelCacheSignature(r record) []byte {
	if r.ExpiresAt != nil && !r.ExpiresAt.After(time.Now()) {
		return nil
	}
	adapter, ok := m.provider.(provider.ModelCache)
	if !ok {
		return nil
	}
	key := adapter.ModelCacheKey(r.home)
	if key == "" {
		return nil
	}
	return m.digest(append([]byte("model-cache\x00"+r.Provider+"\x00"+r.home+"\x00"+key+"\x00"), r.digest...))
}

func (m *Manager) cachedModels(ctx context.Context, id string, signature []byte) []Model {
	var observed time.Time
	var raw string
	if err := m.db.QueryRowContext(ctx, "SELECT observed_at,models FROM model_cache WHERE profile_id=? AND signature=?",
		id, signature).Scan(&observed, &raw); err != nil {
		return nil
	}
	age := time.Since(observed)
	if age < 0 || age >= modelCacheLifetime {
		return nil
	}
	var models []Model
	if json.Unmarshal([]byte(raw), &models) != nil {
		return nil
	}
	return models
}

func (m *Manager) saveModels(ctx context.Context, job *usageJob, signature []byte, models []Model, now time.Time) {
	if models == nil {
		return
	}
	raw, err := json.Marshal(models)
	if err != nil {
		return
	}
	// Cache persistence is optional. If the lease was cancelled after the
	// provider replied, leave any previous cache record alone.
	_, _ = m.db.ExecContext(ctx, `INSERT INTO model_cache(profile_id,signature,observed_at,models)
		SELECT profile_id,?,?,? FROM usage_jobs WHERE profile_id=? AND job_id=? AND cancelled=0
		AND julianday(expires_at)>julianday(?)
		ON CONFLICT(profile_id) DO UPDATE SET signature=excluded.signature,observed_at=excluded.observed_at,models=excluded.models`,
		signature, now, string(raw), job.record.ID, job.token, now)
}
