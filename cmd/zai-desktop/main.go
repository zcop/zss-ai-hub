package main

import (
	"context"
	"os"
	"os/signal"

	"zss.local/zai/internal/ui/desktop"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := desktop.Run(ctx); err != nil {
		desktop.ReportError(err)
		os.Exit(1)
	}
}
