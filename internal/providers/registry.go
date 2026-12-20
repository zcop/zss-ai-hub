// Package providers lists the integrations compiled into ZAI. Discovery is
// local and never opens a profile, starts a process or checks the network.
package providers

import (
	"errors"
	"fmt"
	"runtime"

	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/providers/antigravity"
	"zss.local/zai/internal/providers/codex"
)

type Info struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`

	adapter provider.Adapter
}

// List returns a fresh catalog in display order. An available entry derives
// its ID from the same adapter the manager will use for account isolation.
func List() []Info {
	agy := available("Google Antigravity", antigravity.Adapter{})
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		agy.Status = "unsupported on this platform"
		agy.adapter = nil
	}
	return []Info{available("OpenAI Codex", codex.Adapter{}), agy}
}

func available(name string, a provider.Adapter) Info {
	return Info{ID: a.ID(), Name: name, Status: "available", adapter: a}
}

// Resolve requires an exact provider ID. A planned or unknown provider must
// never fall back to an installed provider's accounts.
func Resolve(id string) (provider.Adapter, error) {
	for _, p := range List() {
		if p.ID == id {
			if p.adapter == nil {
				return nil, fmt.Errorf("%s support is %s", p.Name, p.Status)
			}
			return p.adapter, nil
		}
	}
	return nil, errors.New("unknown provider, run zai providers")
}
