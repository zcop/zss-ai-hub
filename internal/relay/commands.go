package relay

import (
	"context"

	"zss.local/zai/internal/manager"
	"zss.local/zai/internal/manager/provider"
	"zss.local/zai/internal/relay/commands"
)

func (s *worker) command(ctx context.Context, session *commandSession, line string) string {
	handler := commands.Handler{
		Catalog: s.backend, Provider: "codex", AuthMode: "chatgpt", Label: "ChatGPT",
		Clients: func() int { return s.state().Clients },
		Switch: func(ctx context.Context, id string) (manager.Profile, error) {
			if !s.turns.TryLock() {
				return manager.Profile{}, provider.ErrWorkerBusy
			}
			defer s.turns.Unlock()
			return s.backend.SwitchRelay(ctx, id)
		},
		Refill: func(ctx context.Context, active manager.Profile, args []string) string {
			return session.refill(ctx, s.backend, active, args)
		},
	}
	return handler.Run(ctx, line)
}
