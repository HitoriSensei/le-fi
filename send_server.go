package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"le-fi/internal/core"
)

// runSendServer implements the GET-servable sending modes: opens a
// channel, waits for a GET, streams the source as the response body.
//
// When retry is true (a real file or directory, both trivially
// re-readable from the start), a dropped connection leaves the server up
// to wait for another attempt - only a successful transfer closes it.
//
// When retry is false (piped stdin: not seekable, and streamed directly
// with nothing buffered to disk or memory, so there's nothing left to
// retry from once a read has happened), any failure ends the run
// immediately, and a guard ensures only one request ever gets to read
// the source at all - without it, two concurrent GET requests could race
// to read the same underlying pipe and corrupt both transfers.
//
// When password is non-empty, every GET/HEAD must carry HTTP basic auth
// with that password (any username). A request that fails auth gets a 401
// and is otherwise ignored: it doesn't count as an attempt (so it can't
// use up piped stdin's single shot) and never ends the send.
func runSendServer(filename string, size int64, provider core.SourceProvider, retry bool, password string, qr qrMode) int {
	ui := os.Stderr
	prog := core.NewProgress("sending")
	handler, done := core.NewSendHandler(filename, size, provider, retry, password, prog)

	sess, err := core.Open(context.Background(), ui, handler, password)
	if err != nil {
		fmt.Fprintln(ui, "error:", err)
		return 1
	}

	fmt.Fprintln(ui, "If the remote party does NOT have this utility, they can receive with:")
	fmt.Fprintln(ui)
	if password != "" {
		// -u without ":password" / --ask-password make curl and wget
		// prompt for it, so the password isn't echoed here.
		fmt.Fprintf(ui, "  curl -u %s -OJ %s\n", core.BasicAuthUser, sess.URL)
		fmt.Fprintf(ui, "  wget --user=%s --ask-password --content-disposition %s\n", core.BasicAuthUser, sess.URL)
	} else {
		fmt.Fprintf(ui, "  curl -OJ %s\n", sess.URL)
		fmt.Fprintf(ui, "  wget --content-disposition %s\n", sess.URL)
	}
	fmt.Fprintln(ui)
	fmt.Fprintln(ui, "...or just open this link in a browser to download it directly:")
	fmt.Fprintln(ui)
	fmt.Fprintf(ui, "  %s\n", sess.URL)
	fmt.Fprintln(ui)
	fmt.Fprintln(ui, "If the remote party also has this utility, they can receive with:")
	fmt.Fprintln(ui)
	fmt.Fprintf(ui, "  le-fi %s%s > %s\n", core.ServerFlag(), sess.Channel, filename)
	fmt.Fprintln(ui)
	if password != "" {
		fmt.Fprintln(ui, "Password-protected: they'll be asked for the -p password, any username works.")
		fmt.Fprintln(ui, "Note: a wrong password doesn't end the send, they can retry.")
		fmt.Fprintln(ui)
	}
	fmt.Fprintln(ui, "Channel name:")
	fmt.Fprintln(ui)
	fmt.Fprintf(ui, "  %s\n", sess.Channel)
	fmt.Fprintln(ui)
	if !retry {
		fmt.Fprintln(ui, "Piped in from stdin: streamed directly, nothing buffered - a")
		fmt.Fprintln(ui, "dropped connection can't be retried, this will just exit.")
		fmt.Fprintln(ui)
	}

	// Last, so that nothing scrolls it away in a small terminal.
	printQR(ui, sess.URL, qr)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	stopSpinner := runSpinner(ui, prog)
	exitCode := 0

loop:
	for {
		select {
		case res := <-done:
			if res.Err == nil {
				res.Err = drain(sess, res)
			}
			if res.Err != nil {
				if retry {
					// Failed mid-transfer (dropped connection etc) - stay
					// up and wait for a retry, per spec: this server only
					// closes after a successful transfer.
					prog.Reset()
					continue loop
				}
				stopSpinner()
				printFinal(ui, "✗", "31", fmt.Sprintf(
					"transfer failed after %s (%s sent): connection dropped: %v - no retry for piped input.",
					formatDuration(prog.XferElapsed()), formatBytes(res.Bytes), res.Err))
				sess.Shutdown()
				return 1
			}
			stopSpinner()
			printFinal(ui, "✓", "32", fmt.Sprintf(
				"Sent %s in %s.", formatBytes(res.Bytes), formatDuration(prog.XferElapsed())))
			break loop
		case err := <-sess.Lost:
			stopSpinner()
			printFinal(ui, "✗", "31", fmt.Sprintf("connection to the server lost after %s: %v", formatDuration(time.Since(prog.WaitStart)), err))
			sess.Shutdown()
			return 1
		case <-sigCh:
			stopSpinner()
			phase := "waiting for a connection"
			if prog.IsActive() {
				phase = fmt.Sprintf("sending (%s so far)", formatBytes(prog.Bytes.Load()))
			}
			printFinal(ui, "✗", "33", fmt.Sprintf("cancelled after %s, %s.", formatDuration(time.Since(prog.WaitStart)), phase))
			sess.Shutdown()
			return 1
		}
	}

	sess.Shutdown()
	return exitCode
}

// runSendFromStdin implements `le-fi < file_to_send`. Streamed directly
// from stdin to the response with nothing buffered to disk or memory -
// stdin isn't seekable, so a dropped connection can't be retried; the
// tool just reports the failure and exits (see runSendServer's retry
// parameter).
func runSendFromStdin(password string, qr qrMode) int {
	user := slugify(currentUsername())
	if core.HighPrivacy() {
		user = "le-fi"
	}
	filename := fmt.Sprintf("%s-%s.bin", user, time.Now().Format("2006-01-02"))
	provider := func() (io.ReadCloser, error) {
		return io.NopCloser(os.Stdin), nil
	}
	return runSendServer(filename, -1, provider, false, password, qr)
}

// runSendFromFile implements `le-fi filetosend` (a real, existing file
// path, no piping involved).
func runSendFromFile(path, password string, qr qrMode) int {
	info, err := os.Stat(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	filename := info.Name()
	size := info.Size()
	provider := func() (io.ReadCloser, error) {
		return os.Open(path)
	}
	return runSendServer(filename, size, provider, true, password, qr)
}

// runSendFromDirectory implements `le-fi directory/`: the directory is
// stream-compressed to tar.gz (tar's sequential, no-central-directory
// format plus gzip both write straight through with no seeking needed,
// so this works for a directory of any size with nothing buffered to
// disk or memory) and sent as that single file.
func runSendFromDirectory(path, password string, qr qrMode) int {
	base := core.DirBaseName(path)
	filename := base + ".tar.gz"

	provider := func() (io.ReadCloser, error) {
		pr, pw := io.Pipe()
		go func() {
			err := core.StreamTarGz(pw, path)
			_ = pw.CloseWithError(err)
		}()
		return pr, nil
	}
	// Compressed size isn't known ahead of time - no Content-Length.
	return runSendServer(filename, -1, provider, true, password, qr)
}

// drain waits until the other side has got the whole file. Ctrl+C ends it
// too, and also gets to the caller's own signal channel.
func drain(sess *core.Session, res core.XferResult) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return sess.Drain(ctx, res)
}
