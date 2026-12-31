package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"syscall"

	"le-fi/internal/core"
)

// connect connects to a channel, or prints why it can't and returns nil. ctx
// ends on Ctrl+C, so that done can tell the other end that we're gone.
func connect(channel string) (peer *core.Peer, ctx context.Context, done func()) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	peer, err := core.Connect(ctx, channel)
	if err != nil {
		stop()
		if errors.Is(err, core.ErrNotFound) {
			if u, parseErr := url.Parse(channel); parseErr == nil && u.Host != "" {
				fmt.Fprintf(os.Stderr, "error: this link is for another server. Add --server %s to use it.\n", u.Host)
				return nil, nil, nil
			}
			fmt.Fprintf(os.Stderr, "error: no one is on the channel %q. Check the name, or ask for a new one.\n", channel)
		} else {
			fmt.Fprintln(os.Stderr, "error connecting:", err)
		}
		return nil, nil, nil
	}
	return peer, ctx, func() {
		peer.Close()
		stop()
	}
}

// runClientReceive implements `le-fi <channel> > out`: a plain GET-pull
// from a remote send-server. This is also exactly what happens when the
// channel URL is opened directly in a browser.
//
// A password-protected sender gets its password sorted out first (see
// resolvePassword), so a wrong one fails here and the sender stays up.
func runClientReceive(channel, password string) int {
	peer, ctx, done := connect(channel)
	if peer == nil {
		return 1
	}
	defer done()

	password, ok := resolvePassword(ctx, peer, password, "sender",
		fmt.Sprintf("le-fi %s%s -p <password> > <output file>", core.ServerFlag(), channel))
	if !ok {
		return 1
	}

	resp, err := peer.Pull(ctx, password)
	if errors.Is(err, core.ErrWrongDirection) {
		fmt.Fprintln(os.Stderr, "The other end is waiting to RECEIVE a file, not send one.")
		fmt.Fprintf(os.Stderr, "Did you mean: le-fi %s%s < <file to send>\n", core.ServerFlag(), channel)
		return 1
	}
	if err != nil {
		printTransferError("error connecting:", err)
		return 1
	}
	defer resp.Body.Close()

	n, err := io.Copy(os.Stdout, resp.Body)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error receiving file:", err)
		return 1
	}
	peer.Confirm(ctx, resp)
	fmt.Fprintf(os.Stderr, "Received %s.\n", formatBytes(n))
	return 0
}

// runClientSend implements `le-fi <channel> < file` and
// `le-fi <channel> file`: a POST/PUT-push to a remote receive-server.
// body is os.Stdin for the piped form, or an opened file for the
// two-argument form, and name is "" for the piped one.
//
// A password-protected receiver gets its password sorted out with a HEAD
// before the PUT, as a 401 to the PUT itself could come after part of a
// piped stdin was already read and lost.
func runClientSend(channel string, body io.Reader, name, password string) int {
	peer, ctx, done := connect(channel)
	if peer == nil {
		return 1
	}
	defer done()

	password, ok := resolvePassword(ctx, peer, password, "receiver",
		fmt.Sprintf("le-fi %s%s -p <password> < <file to send>", core.ServerFlag(), channel))
	if !ok {
		return 1
	}

	err := peer.Push(ctx, password, name, body)
	if errors.Is(err, core.ErrWrongDirection) {
		fmt.Fprintln(os.Stderr, "The other end is offering to SEND a file, not receive one.")
		fmt.Fprintf(os.Stderr, "Did you mean: le-fi %s%s > <output file>\n", core.ServerFlag(), channel)
		fmt.Fprintf(os.Stderr, "...or just open %s in a browser.\n", core.TargetURL(channel))
		return 1
	}
	if err != nil {
		printTransferError("error sending file:", err)
		return 1
	}
	fmt.Fprintln(os.Stderr, "Transfer complete.")
	return 0
}

// printTransferError tells an HTTP error from the other end apart from a
// connection that failed, which is printed after prefix.
func printTransferError(prefix string, err error) {
	var status *core.StatusError
	if errors.As(err, &status) {
		fmt.Fprintf(os.Stderr, "transfer failed: HTTP %d\n%s\n", status.Code, status.Body)
		return
	}
	fmt.Fprintln(os.Stderr, prefix, err)
}
