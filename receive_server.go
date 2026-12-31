package main

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"le-fi/internal/core"
)

// runReceiveServer implements `le-fi > out.bin`: brings up a tunnel, then
// waits for either a browser (GET, served the upload page) or an upload
// (POST/PUT, written straight to stdout). Single-shot: closes after one
// transfer attempt, successful or not.
//
// When password is non-empty, both the upload page (GET/HEAD) and the
// upload itself (PUT/POST) need HTTP basic auth with that password (any
// username). A failed login is only a 401 for that request, so it never
// uses up the single transfer attempt.
func runReceiveServer(password string) int {
	// Keep a working copy of the real stderr for OUR OWN status messages,
	// then silence the process's stderr so cloudflared's (hardcoded-on)
	// internal terminal logging doesn't clutter the output.
	ui, restore := silenceStderrKeepingCopy()
	defer restore()

	identity := localIdentity()
	pageBytes, err := core.RenderUploadPage(identity)
	if err != nil {
		fmt.Fprintln(ui, "error rendering upload page:", err)
		return 1
	}

	prog := core.NewProgress("receiving")
	handler, done := core.NewReceiveHandler(pageBytes, func(string) (io.Writer, error) {
		return os.Stdout, nil
	}, password, prog)

	sess := startTunnel(ui, handler)
	if sess == nil {
		return 1
	}

	fmt.Fprintln(ui, "If the remote party does NOT have this utility, they can send with:")
	fmt.Fprintln(ui)
	if password != "" {
		// Without the password on the command line, curl and wget ask
		// for it, so it isn't shown here.
		fmt.Fprintf(ui, "  curl -u %s -T - %s < file_to_be_send.bin\n", core.BasicAuthUser, sess.URL)
		fmt.Fprintf(ui, "  wget --user=%s --ask-password --method=PUT --body-file=file_to_be_send.bin %s -O -\n", core.BasicAuthUser, sess.URL)
	} else {
		fmt.Fprintf(ui, "  curl -T - %s < file_to_be_send.bin\n", sess.URL)
		fmt.Fprintf(ui, "  wget --method=PUT --body-file=file_to_be_send.bin %s -O -\n", sess.URL)
	}
	fmt.Fprintln(ui)
	fmt.Fprintln(ui, "...or just open this link in a browser and drop the file on the page:")
	fmt.Fprintln(ui)
	fmt.Fprintf(ui, "  %s\n", sess.URL)
	fmt.Fprintln(ui)
	fmt.Fprintln(ui, "If the remote party also has this utility, they can send with:")
	fmt.Fprintln(ui)
	fmt.Fprintf(ui, "  le-fi %s < file_to_be_send.bin\n", sess.Channel)
	fmt.Fprintln(ui)
	if password != "" {
		fmt.Fprintln(ui, "Password-protected: they'll be asked for the -p password, any username works.")
		fmt.Fprintln(ui, "Note: a wrong password doesn't end the receive, they can retry.")
		fmt.Fprintln(ui)
	}
	fmt.Fprintln(ui, "Channel name:")
	fmt.Fprintln(ui)
	fmt.Fprintf(ui, "  %s\n", sess.Channel)
	fmt.Fprintln(ui)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	stopSpinner := runSpinner(ui, prog)
	exitCode := 0

	select {
	case res := <-done:
		stopSpinner()
		switch {
		case res.Err != nil:
			printFinal(ui, "✗", "31", fmt.Sprintf(
				"transfer failed after %s (%s received): connection dropped: %v",
				formatDuration(prog.XferElapsed()), formatBytes(res.Bytes), res.Err))
			exitCode = 1
		case res.CRCChecked && !res.CRCOK:
			printFinal(ui, "✗", "31", fmt.Sprintf(
				"CHECKSUM MISMATCH after %s, %s received (expected crc32 %s, got %s) - data may be corrupted",
				formatDuration(prog.XferElapsed()), formatBytes(res.Bytes), res.Expected, res.Computed))
			exitCode = 1
		case res.CRCChecked:
			printFinal(ui, "✓", "32", fmt.Sprintf(
				"Received %s in %s - checksum verified (crc32 %s).",
				formatBytes(res.Bytes), formatDuration(prog.XferElapsed()), res.Computed))
		default:
			printFinal(ui, "✓", "32", fmt.Sprintf(
				"Received %s in %s. (no checksum to verify - sender likely used curl/wget/a browser)",
				formatBytes(res.Bytes), formatDuration(prog.XferElapsed())))
		}
	case err := <-sess.Lost:
		stopSpinner()
		printFinal(ui, "✗", "31", fmt.Sprintf("tunnel closed after %s: %v", formatDuration(time.Since(prog.WaitStart)), err))
		sess.Shutdown()
		return 1
	case <-sigCh:
		stopSpinner()
		phase := "waiting for a connection"
		if prog.IsActive() {
			phase = fmt.Sprintf("receiving (%s so far)", formatBytes(prog.Bytes.Load()))
		}
		printFinal(ui, "✗", "33", fmt.Sprintf("cancelled after %s, %s.", formatDuration(time.Since(prog.WaitStart)), phase))
		sess.Shutdown()
		return 1
	}

	sess.Shutdown()
	return exitCode
}
