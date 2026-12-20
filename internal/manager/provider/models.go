package provider

import "context"

// Model contains only the provider's visible catalog metadata. Discovery
// does not establish that any particular request will be accepted.
type Model struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"is_default"`
}

type Models interface {
	ListModels(ctx context.Context, home string, expected []byte) ([]Model, error)
}

type ModelCache interface {
	ModelCacheKey(home string) string
}
