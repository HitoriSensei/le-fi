// Package mobile is the API the Android app uses, bound with gomobile. It
// only has types gomobile can translate.
package mobile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"le-fi/internal/core"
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
	// OnPublishing is called when the tunnel is connected, but Cloudflare
	// hasn't added its address to DNS yet. It can take minutes.
	OnPublishing()
	// OnReady is called when the other side can open the link.
	OnReady(channel, url string)
	// OnProgress reports the bytes moved so far. total is -1 when unknown.
	OnProgress(bytes, total int64)
	// OnWaiting is called when an attempt dropped and the link still works.
	OnWaiting()
	OnDone(bytes int64)
	OnFailed(kind, message string)
	// OnClosed is called when the tunnel is down and nothing runs anymore.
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

// running allows one transfer at a time, as cloudflared keeps global state.
// A new transfer waits until the previous one's tunnel is down.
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
		sess, err := core.StartTunnel(ctx, io.Discard, l.OnPublishing, handler)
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
				return 0, sess.Shutdown, tunnelLost(err)
			case res := <-done:
				if res.Err != nil {
					stop()
					prog.Reset()
					l.OnWaiting()
					stop = reportProgress(l, prog, func() int64 { return size })
					continue
				}
				if err := sess.Drain(ctx); err != nil {
					return 0, sess.Shutdown, err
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
		page, err := core.RenderUploadPage(identity)
		if err != nil {
			return 0, nil, err
		}
		out := &output{sink: sink}
		prog := core.NewProgress("receiving")
		handler, done := core.NewReceiveHandler(page, out.create, password, prog)
		sess, err := core.StartTunnel(ctx, io.Discard, l.OnPublishing, handler)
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
			return 0, sess.Shutdown, tunnelLost(err)
		case res := <-done:
			closeErr := out.close()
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
		url := core.TargetURL(channel)
		if err := connect(ctx, url, password, core.RoleReceiver); err != nil {
			return 0, nil, err
		}
		size, provider := source(files, archive)
		src, err := provider()
		if err != nil {
			return 0, nil, err
		}
		defer src.Close()
		prog := core.NewProgress("sending")
		stop := reportProgress(l, prog, func() int64 { return size })
		defer stop()
		if err := core.Push(ctx, url, password, name, prog.Reader(src)); err != nil {
			return 0, nil, err
		}
		return prog.Bytes.Load(), nil, nil
	})
}

// ReceiveFrom downloads the file from a channel someone else opened.
func ReceiveFrom(channel, password string, sink Sink, l Listener) *Transfer {
	return start(l, func(ctx context.Context) (int64, func(), error) {
		url := core.TargetURL(channel)
		if err := connect(ctx, url, password, core.RoleSender); err != nil {
			return 0, nil, err
		}
		resp, err := core.Pull(ctx, url, password)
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
		return n, nil, err
	})
}

// A new link takes a few seconds to start working on Cloudflare's side, and
// scanning its QR code is faster than that.
const (
	connectAttempts = 8
	connectDelay    = 2 * time.Second
)

// connect waits until a le-fi answers at url and checks that it wants the
// opposite of what we do, and that the password is right.
func connect(ctx context.Context, url, password, wantRole string) error {
	var lastErr error
	for i := 0; i < connectAttempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(connectDelay):
			}
		}
		role, unauthorized, err := core.Probe(ctx, url, password)
		switch {
		case err != nil:
			lastErr = err
		case role == "":
			lastErr = errors.New("no le-fi on this channel")
		case role != wantRole:
			return core.ErrWrongDirection
		case unauthorized && password == "":
			return &failure{FailedPassword, "password needed"}
		case unauthorized:
			return &failure{FailedWrongPassword, "wrong password"}
		default:
			return nil
		}
	}
	return &failure{FailedNotFound, lastErr.Error()}
}

func tunnelLost(err error) error {
	return fmt.Errorf("tunnel closed: %v", err)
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
// side, without control characters.
func cleanFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name[strings.LastIndexAny(name, `/\`)+1:])
	if name == "." || name == ".." {
		return ""
	}
	return name
}

var channelRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

const tunnelDomain = ".trycloudflare.com"

// ParseChannel returns the channel name from what was typed or scanned,
// either the name itself or a link. It returns "" for anything else, so
// that a scanned code can't make the app connect to another site.
func ParseChannel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if core.LocalModeEnabled() {
		return strings.TrimSuffix(strings.TrimPrefix(s, "http://"), "/")
	}
	s, isLink := strings.CutPrefix(s, "https://")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	s, hasDomain := strings.CutSuffix(s, tunnelDomain)
	if (isLink && !hasDomain) || !channelRe.MatchString(s) {
		return ""
	}
	return s
}

// SetLocalMode turns LEFI_LOCAL on, for tests.
func SetLocalMode() {
	os.Setenv(core.EnvLocalMode, "1")
}

// SetTempDir tells Go where temporary files go, as Android has no /tmp.
func SetTempDir(dir string) {
	os.Setenv("TMPDIR", dir)
}
