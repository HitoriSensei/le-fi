package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"le-fi/internal/core"
)

// startTunnel brings the tunnel up, and prints the reason and returns nil if
// it can't.
func startTunnel(ui io.Writer, handler http.Handler) *core.Session {
	// cloudflared catches Ctrl+C too, but then takes 30s to stop.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sess, err := core.StartTunnel(ctx, ui, func() {
		fmt.Fprintln(ui, "Waiting for Cloudflare to add the new address to DNS, this can take several minutes...")
	}, handler)
	switch {
	case ctx.Err() != nil:
		if sess != nil {
			sess.Shutdown()
		}
		fmt.Fprintln(ui, "cancelled")
		return nil
	case err != nil:
		fmt.Fprintln(ui, "error:", err)
		return nil
	}
	return sess
}
