package core

import (
	"context"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

// Opens real tunnels, so it needs LEFI_NET_TEST=1 and internet access.
func TestTunnelsInOneProcess(t *testing.T) {
	if os.Getenv("LEFI_NET_TEST") == "" {
		t.Skip("LEFI_NET_TEST isn't set")
	}
	for range 2 {
		sess, err := StartTunnel(context.Background(), io.Discard, nil, http.NotFoundHandler())
		if err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-sess.Lost:
			t.Logf("%s closed: %v", sess.URL, err)
		case <-time.After(3 * time.Second):
		}
		start := time.Now()
		sess.Shutdown()
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("shutdown took %s", d)
		}
	}
}
