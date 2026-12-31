package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"le-fi/internal/p2p"
)

const (
	EnvServer = "LEFI_SERVER"
	// DefaultServer is the server used when no other is set.
	DefaultServer = "le-fi.petedoes.it"

	// EnvLocalMode skips the server and uses plain HTTP on localhost, for
	// tests. Any value but an empty one turns it on.
	EnvLocalMode = "LEFI_LOCAL"
	envPort      = "LEFI_PORT" // the local port to use instead of a random one
)

func LocalModeEnabled() bool {
	return os.Getenv(EnvLocalMode) != ""
}

// serverURL is the server's base URL, without a slash at the end.
var serverURL = "https://" + DefaultServer

// SetServer changes the server. It takes a domain or a URL, and the default
// one for "".
func SetServer(server string) error {
	server = strings.TrimSpace(server)
	if server == "" {
		server = DefaultServer
	}
	base := server
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil ||
		strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%q isn't a server address, it should be like %s", server, DefaultServer)
	}
	serverURL = u.Scheme + "://" + strings.ToLower(u.Host)
	return nil
}

// ServerFlag is what the le-fi command on the other side needs to use the
// same server, with a space at the end, and "" for the default one.
func ServerFlag() string {
	server := strings.TrimPrefix(serverURL, "https://")
	if server == DefaultServer || LocalModeEnabled() {
		return ""
	}
	return "--server " + server + " "
}

// EnvPrivate turns high privacy on. "0" and "false" are the same as empty.
const EnvPrivate = "LEFI_PRIVATE"

var highPrivacy atomic.Bool

// SetHighPrivacy keeps our addresses and names from the other side. That
// means no direct connections, so all data goes through the server.
func SetHighPrivacy(on bool) { highPrivacy.Store(on) }

func HighPrivacy() bool { return highPrivacy.Load() }

var channelRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ParseChannel returns the channel name from the name itself or a link. It
// returns "" for anything else, links to other servers included, so that a
// scanned code can't make us connect to another site.
func ParseChannel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if LocalModeEnabled() {
		return strings.TrimSuffix(strings.TrimPrefix(s, "http://"), "/")
	}
	if rest, ok := strings.CutPrefix(s, serverURL+"/"); ok {
		s = rest
		if i := strings.IndexAny(s, "?#"); i >= 0 {
			s = s[:i]
		}
		s = strings.TrimSuffix(s, "/")
	}
	if !channelRe.MatchString(s) {
		return ""
	}
	return s
}

// TargetURL is the link to a channel. In local mode the channel is the host
// and port.
func TargetURL(channel string) string {
	if LocalModeEnabled() {
		return "http://" + channel + "/"
	}
	return serverURL + "/" + channel
}

// Session is an open channel with a local HTTP server on it.
type Session struct {
	Channel string
	URL     string
	// Lost gets the error when the channel closes on its own. It's nil, so
	// never ready, in local mode.
	Lost <-chan error

	srv  *http.Server
	host *p2p.Host
}

// connKey is the context key for a request's connection.
type connKey struct{}

// trackedListener gives out connections that can be waited for.
type trackedListener struct{ net.Listener }

type trackedConn struct {
	net.Conn
	closed context.Context
	cancel context.CancelFunc
}

func (l trackedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	closed, cancel := context.WithCancel(context.Background())
	return &trackedConn{conn, closed, cancel}, nil
}

func (c *trackedConn) Close() error {
	defer c.cancel()
	return c.Conn.Close()
}

// connClosed returns what's done when the request's connection closes.
func connClosed(r *http.Request) <-chan struct{} {
	if conn, ok := r.Context().Value(connKey{}).(*trackedConn); ok {
		return conn.closed.Done()
	}
	return nil
}

// Open opens a channel and serves handler on it. ctx covers only the setup,
// an open channel is ended with Shutdown. password is the one that handler
// asks for.
func Open(ctx context.Context, ui io.Writer, handler http.Handler, password string) (*Session, error) {
	sess := &Session{srv: &http.Server{
		ReadHeaderTimeout: 30 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, c)
		},
	}}

	if LocalModeEnabled() {
		port := 0
		if p := os.Getenv(envPort); p != "" {
			v, err := strconv.Atoi(p)
			if err != nil || v < 0 || v > 65535 {
				fmt.Fprintf(ui, "warning: invalid %s=%q, ignoring (using a random port)\n", envPort, p)
			} else {
				port = v
			}
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			return nil, fmt.Errorf("opening local listener: %w", err)
		}
		sess.srv.Handler = handler
		go sess.srv.Serve(ln)
		sess.Channel = ln.Addr().String()
		sess.URL = TargetURL(sess.Channel)
		fmt.Fprintf(ui, "Local mode active (%s set) - no server, listening on %s.\n", EnvLocalMode, sess.Channel)
		fmt.Fprintln(ui)
		return sess, nil
	}

	host, err := p2p.Listen(ctx, serverURL, !HighPrivacy())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", serverURL, err)
	}
	sess.host = host
	sess.srv.Handler = host.Handler(handler, (&passwordGuard{password: password}).check)
	go sess.srv.Serve(trackedListener{host})
	sess.Channel = host.Channel()
	sess.URL = TargetURL(sess.Channel)
	sess.Lost = host.Lost()
	return sess, nil
}

// drainTimeout is for the other side to get what's still on the way. That
// can be many MB, on a slow mobile connection.
const drainTimeout = 5 * time.Minute

var errNotReceived = errors.New("the other end disconnected before it got the whole file")

// Drain waits until the other side has got everything, as Shutdown would cut
// it off. It returns an error if they never did, and sending can be retried
// then.
func (s *Session) Drain(ctx context.Context, result XferResult) error {
	if s.host == nil {
		return nil
	}
	timeout := time.After(drainTimeout)
	select {
	case <-result.received:
		return nil
	case <-result.closed:
	case <-timeout:
	case <-ctx.Done():
		return ctx.Err()
	}
	if result.received == nil {
		return nil // it was only our "ok" to a finished upload
	}
	// The confirmation can come over another connection.
	select {
	case <-result.received:
		return nil
	case <-time.After(3 * time.Second):
		return errNotReceived
	}
}

// Shutdown closes the channel.
func (s *Session) Shutdown() {
	time.Sleep(300 * time.Millisecond) // for the response to go out in local mode
	_ = s.srv.Close()
	if s.host != nil {
		s.host.Close()
	}
}

// ErrNotFound is returned when no one is on a channel.
var ErrNotFound = p2p.ErrNotFound

// Peer is a connection to the device that opened a channel.
type Peer struct {
	url    string
	client *http.Client
	conn   *p2p.Peer
	// private is whether the other side wants no direct connection.
	private bool
}

// Connect connects to a channel, through the server until GoDirect.
func Connect(ctx context.Context, channel string) (*Peer, error) {
	if LocalModeEnabled() {
		return &Peer{url: TargetURL(channel), client: http.DefaultClient}, nil
	}
	name := ParseChannel(channel)
	if name == "" {
		return nil, ErrNotFound
	}
	conn, err := p2p.Dial(ctx, serverURL, name, !HighPrivacy())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("%s: %w", serverURL, err)
	}
	return &Peer{
		url:    "http://le-fi/",
		client: &http.Client{Transport: &http.Transport{DialContext: conn.DialContext, DisableCompression: true}},
		conn:   conn,
	}, nil
}

// GoDirect moves to a direct connection if possible. It's for after Probe has
// accepted the password, as it gives the other side our addresses.
func (p *Peer) GoDirect(ctx context.Context, password string) {
	if p.conn == nil || p.private {
		return
	}
	p.client.CloseIdleConnections()
	p.conn.GoDirect(ctx, func(r *http.Request) { authorize(r, password) })
}

// Direct tells whether the data doesn't go through the server.
func (p *Peer) Direct() bool { return p.conn == nil || p.conn.Direct() }

func (p *Peer) Close() {
	if p.conn == nil {
		return
	}
	p.client.CloseIdleConnections()
	p.conn.Close()
}
