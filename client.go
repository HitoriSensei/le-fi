package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"le-fi/internal/core"
)

// runClientReceive implements `le-fi <channel> > out`: a plain GET-pull
// from a remote send-server. This is also exactly what happens when the
// channel URL is opened directly in a browser.
//
// A password-protected sender gets its password sorted out first (see
// resolvePassword), so a wrong one fails here and the sender stays up.
func runClientReceive(channel, password string) int {
	url := core.TargetURL(channel)

	password, ok := resolvePassword(url, password, "sender",
		fmt.Sprintf("le-fi %s -p <password> > <output file>", channel))
	if !ok {
		return 1
	}

	resp, err := core.Pull(context.Background(), url, password)
	if errors.Is(err, core.ErrWrongDirection) {
		fmt.Fprintln(os.Stderr, "The other end is waiting to RECEIVE a file, not send one.")
		fmt.Fprintf(os.Stderr, "Did you mean: le-fi %s < <file to send>\n", channel)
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
	url := core.TargetURL(channel)

	password, ok := resolvePassword(url, password, "receiver",
		fmt.Sprintf("le-fi %s -p <password> < <file to send>", channel))
	if !ok {
		return 1
	}

	err := core.Push(context.Background(), url, password, name, body)
	if errors.Is(err, core.ErrWrongDirection) {
		fmt.Fprintln(os.Stderr, "The other end is offering to SEND a file, not receive one.")
		fmt.Fprintf(os.Stderr, "Did you mean: le-fi %s > <output file>\n", channel)
		fmt.Fprintf(os.Stderr, "...or just open %s in a browser.\n", url)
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
