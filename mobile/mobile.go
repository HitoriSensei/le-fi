// Package mobile is the API the Android app uses, bound with gomobile. It
// only has types gomobile can translate.
package mobile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"le-fi/internal/core"
	"le-fi/internal/wire"
)

// Kinds of failures, passed to Listener.OnFailed.
const (
	FailedCancelled      = "cancelled"
	FailedPassword       = "password"        // needed, but none was given
	FailedWrongPassword  = "wrong_password"  // given, but not accepted
	FailedWrongDirection = "wrong_direction" // both ends send, or both receive
	FailedNotFound       = "not_found"       // no le-fi on that channel
	FailedChecksum       = "checksum"
	FailedOther          = "other"
)

// Listener follows a transfer. Its methods are called from background
// threads. Exactly one of OnDone and OnFailed is called, then OnClosed.
type Listener interface {
	// OnReady is called when the other side can open the link.
	OnReady(channel, url string)
	// OnProgress reports the bytes moved so far. total is -1 when unknown.
	OnProgress(bytes, total int64)
	// OnWaiting is called when an attempt dropped and the link still works.
	OnWaiting()
	OnDone(bytes int64)
	OnFailed(kind, message string)
	// OnClosed is called when the channel is closed and nothing runs anymore.
	OnClosed()
}

// Files is what gets sent. Open returns a file descriptor that we close.
type Files interface {
	Len() int
	// Path is relative and slash-separated.
	Path(i int) string
	IsDir(i int) bool
	// Size is -1 when unknown.
	Size(i int) int64
	// ModTime is in milliseconds since the epoch.
	ModTime(i int) int64
	Open(i int) (int, error)
}

// Sink is where a received file goes. Create returns a file descriptor
// that we close before OnDone or OnFailed. name is "" when the sender
// didn't give one.
type Sink interface {
	Create(name string) (int, error)
}

// Transfer is a running transfer.
type Transfer struct {
	cancel context.CancelFunc
}

// Cancel stops the transfer. The listener gets FailedCancelled, unless the
// transfer has finished already.
func (t *Transfer) Cancel() { t.cancel() }

// running allows one transfer at a time. A new one waits until the previous
// one has closed its channel.
var running sync.Mutex

func start(l Listener, run func(ctx context.Context) (int64, func(), error)) *Transfer {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer cancel()
		running.Lock()
		defer running.Unlock()
		n, cleanup, err := run(ctx)
		switch {
		case err == nil:
			l.OnDone(n)
		case ctx.Err() != nil:
			l.OnFailed(FailedCancelled, "")
		default:
			l.OnFailed(failureKind(err), err.Error())
		}
		if cleanup != nil {
			cleanup()
		}
		l.OnClosed()
	}()
	return &Transfer{cancel: cancel}
}

// failure is an error with one of the Failed kinds.
type failure struct {
	kind string
	msg  string
}

func (f *failure) Error() string { return f.msg }

func failureKind(err error) string {
	var f *failure
	switch {
	case errors.As(err, &f):
		return f.kind
	case errors.Is(err, core.ErrWrongDirection):
		return FailedWrongDirection
	}
	return FailedOther
}

const progressInterval = 200 * time.Millisecond

// reportProgress calls OnProgress while bytes are flowing, until stopped.
func reportProgress(l Listener, prog *core.Progress, total func() int64) (stop func()) {
	quit, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(progressInterval)
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ticker.C:
				if prog.IsActive() {
					l.OnProgress(prog.Bytes.Load(), total())
				}
			}
		}
	}()
	return func() {
		close(quit)
		<-stopped
	}
}

// Send opens a channel and waits for someone to download the files. name
// is the filename they get. With archive on, the files are packed into a
// .tar.gz, otherwise only the first one is sent.
func Send(name string, archive bool, files Files, password string, l Listener) *Transfer {
	return start(l, func(ctx context.Context) (int64, func(), error) {
		size, provider := source(files, archive)
		prog := core.NewProgress("sending")
		handler, done := core.NewSendHandler(name, size, provider, true, password, prog)
		sess, err := core.Open(ctx, io.Discard, handler, password)
		if err != nil {
			return 0, nil, err
		}
		l.OnReady(sess.Channel, sess.URL)
		stop := reportProgress(l, prog, func() int64 { return size })
		defer func() { stop() }()
		for {
			select {
			case <-ctx.Done():
				return 0, sess.Shutdown, ctx.Err()
			case err := <-sess.Lost:
				return 0, sess.Shutdown, serverLost(err)
			case res := <-done:
				if res.Err == nil {
					res.Err = sess.Drain(ctx, res)
				}
				if ctx.Err() != nil {
					return 0, sess.Shutdown, ctx.Err()
				}
				if res.Err != nil {
					stop()
					prog.Reset()
					l.OnWaiting()
					stop = reportProgress(l, prog, func() int64 { return size })
					continue
				}
				return res.Bytes, sess.Shutdown, nil
			}
		}
	})
}

// Receive opens a channel and waits for someone to upload a file. identity
// is shown to them on the upload page.
func Receive(identity, password string, sink Sink, l Listener) *Transfer {
	return start(l, func(ctx context.Context) (int64, func(), error) {
		out := &output{sink: sink}
		prog := core.NewProgress("receiving")
		handler, done := core.NewReceiveHandler(identity, out.create, password, prog)
		sess, err := core.Open(ctx, io.Discard, handler, password)
		if err != nil {
			return 0, nil, err
		}
		l.OnReady(sess.Channel, sess.URL)
		stop := reportProgress(l, prog, func() int64 { return -1 })
		defer stop()
		select {
		case <-ctx.Done():
			out.close()
			return 0, sess.Shutdown, ctx.Err()
		case err := <-sess.Lost:
			out.close()
			return 0, sess.Shutdown, serverLost(err)
		case res := <-done:
			closeErr := out.close()
			_ = sess.Drain(ctx, res)
			switch {
			case res.Err != nil:
				return 0, sess.Shutdown, res.Err
			case res.CRCChecked && !res.CRCOK:
				return 0, sess.Shutdown, &failure{FailedChecksum, "checksum mismatch"}
			}
			return res.Bytes, sess.Shutdown, closeErr
		}
	})
}

// SendTo uploads the files to a channel someone else opened. See Send for
// name and archive.
func SendTo(channel, password, name string, archive bool, files Files, l Listener) *Transfer {
	return start(l, func(ctx context.Context) (int64, func(), error) {
		peer, err := connect(ctx, channel, password, core.RoleReceiver)
		if err != nil {
			return 0, nil, err
		}
		defer peer.Close()
		size, provider := source(files, archive)
		src, err := provider()
		if err != nil {
			return 0, nil, err
		}
		defer src.Close()
		prog := core.NewProgress("sending")
		stop := reportProgress(l, prog, func() int64 { return size })
		defer stop()
		if err := peer.Push(ctx, password, name, prog.Reader(src)); err != nil {
			return 0, nil, err
		}
		return prog.Bytes.Load(), nil, nil
	})
}

// ReceiveFrom downloads the file from a channel someone else opened.
func ReceiveFrom(channel, password string, sink Sink, l Listener) *Transfer {
	return start(l, func(ctx context.Context) (int64, func(), error) {
		peer, err := connect(ctx, channel, password, core.RoleSender)
		if err != nil {
			return 0, nil, err
		}
		defer peer.Close()
		resp, err := peer.Pull(ctx, password)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		out := &output{sink: sink}
		dst, err := out.create(core.ResponseFilename(resp))
		if err != nil {
			return 0, nil, err
		}
		prog := core.NewProgress("receiving")
		stop := reportProgress(l, prog, func() int64 { return resp.ContentLength })
		defer stop()
		n, err := io.Copy(dst, prog.Reader(resp.Body))
		if closeErr := out.close(); err == nil {
			err = closeErr
		}
		if err == nil {
			peer.Confirm(ctx, resp)
		}
		return n, nil, err
	})
}

// connect connects to a channel and checks that it wants the opposite of
// what we do, and that the password is right.
func connect(ctx context.Context, channel, password, wantRole string) (*core.Peer, error) {
	peer, err := core.Connect(ctx, channel)
	if errors.Is(err, core.ErrNotFound) {
		return nil, &failure{FailedNotFound, err.Error()}
	}
	if err != nil {
		return nil, err
	}
	role, unauthorized, err := peer.Probe(ctx, password)
	switch {
	case err != nil:
	case role == "":
		err = &failure{FailedNotFound, "no le-fi on this channel"}
	case role != wantRole:
		err = core.ErrWrongDirection
	case unauthorized && password == "":
		err = &failure{FailedPassword, "password needed"}
	case unauthorized:
		err = &failure{FailedWrongPassword, "wrong password"}
	}
	if err != nil {
		peer.Close()
		return nil, err
	}
	peer.GoDirect(ctx, password)
	return peer, nil
}

func serverLost(err error) error {
	return fmt.Errorf("lost the connection to the server: %v", err)
}

// output is the file being received.
type output struct {
	sink Sink

	mu     sync.Mutex
	file   *os.File
	closed bool
}

func (o *output) create(name string) (io.Writer, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil, os.ErrClosed
	}
	fd, err := o.sink.Create(cleanFilename(name))
	if err != nil {
		return nil, err
	}
	o.file = os.NewFile(uintptr(fd), "received")
	return o.file, nil
}

func (o *output) close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
	if o.file == nil {
		return nil
	}
	err := o.file.Close()
	o.file = nil
	return err
}

// cleanFilename keeps only the last part of a name that came from the other
// side, without control characters and the ones that
// change the text direction, which can make an .apk look like a .jpg.
func cleanFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '\n' {
			return -1
		}
		return r
	}, wire.Printable(name))
	name = strings.TrimSpace(name[strings.LastIndexAny(name, `/\`)+1:])
	if name == "." || name == ".." {
		return ""
	}
	return name
}

// ParseChannel returns the channel name from what was typed or scanned,
// either the name itself or a link to the current server, and "" for
// anything else.
func ParseChannel(s string) string { return core.ParseChannel(s) }

// DefaultServer is the server used until SetServer is called.
const DefaultServer = core.DefaultServer

// SetServer changes the server, given as a domain or a URL. "" is the
// default one.
func SetServer(server string) error { return core.SetServer(server) }

// SetHighPrivacy keeps our addresses and names from the other side, all data
// goes through the server then.
func SetHighPrivacy(on bool) { core.SetHighPrivacy(on) }

// SetLocalMode turns LEFI_LOCAL on, for tests.
func SetLocalMode() {
	os.Setenv(core.EnvLocalMode, "1")
}

// SetTempDir tells Go where temporary files go, as Android has no /tmp.
func SetTempDir(dir string) {
	os.Setenv("TMPDIR", dir)
}
