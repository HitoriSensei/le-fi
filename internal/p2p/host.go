package p2p

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/hashicorp/yamux"
	"github.com/pion/webrtc/v4"

	"le-fi/internal/wire"
)

// maxPeers is how many direct connections can be open or being set up.
// Anyone with the channel name can ask for one.
const maxPeers = 16

// reconnectFor is how long to try to get back to the server.
const reconnectFor = 5 * time.Minute

// Host is an open channel. As a net.Listener it gives the connections of
// everyone who uses it, whichever way they came.
type Host struct {
	server  string
	welcome wire.Welcome
	ports   *portMapper // nil when there are no direct connections
	conns   chan net.Conn
	peers   chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	lost    chan error
	wg      sync.WaitGroup
}

// Listen opens a channel on the server, given as its base URL. ctx covers
// only the setup. Without direct, no one gets our addresses.
func Listen(ctx context.Context, server string, direct bool) (*Host, error) {
	session, welcome, err := register(ctx, server, wire.Hello{Version: wire.Version})
	if err != nil {
		return nil, err
	}
	h := &Host{
		server:  server,
		welcome: welcome,
		conns:   make(chan net.Conn),
		peers:   make(chan struct{}, maxPeers),
		lost:    make(chan error, 1),
	}
	if direct {
		h.ports = newPortMapper()
	}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	h.wg.Add(1)
	go h.run(session)
	return h, nil
}

// Channel is the channel's name.
func (h *Host) Channel() string { return h.welcome.Channel }

// Lost gets the error when the channel can't be kept open anymore.
func (h *Host) Lost() <-chan error { return h.lost }

func (h *Host) Accept() (net.Conn, error) {
	select {
	case conn := <-h.conns:
		return conn, nil
	case <-h.ctx.Done():
		return nil, net.ErrClosed
	}
}

func (h *Host) Close() error {
	h.cancel()
	h.wg.Wait()
	if h.ports != nil {
		h.ports.close()
	}
	return nil
}

func (h *Host) Addr() net.Addr { return addr(h.welcome.Channel) }

type addr string

func (addr) Network() string  { return "le-fi" }
func (a addr) String() string { return string(a) }

// refusedError is a server's refusal, which trying again doesn't change.
type refusedError struct{ reason string }

func (e *refusedError) Error() string { return e.reason }

// The name ends up in commands that people copy to a terminal.
var channelRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

func register(ctx context.Context, server string, hello wire.Hello) (*yamux.Session, wire.Welcome, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var welcome wire.Welcome
	ws, err := dialWebSocket(ctx, server+wire.HostPath)
	if err != nil {
		return nil, welcome, err
	}
	if err := wsjson.Write(ctx, ws, hello); err != nil {
		ws.CloseNow()
		return nil, welcome, err
	}
	if err := wsjson.Read(ctx, ws, &welcome); err != nil {
		ws.CloseNow()
		return nil, welcome, err
	}
	if welcome.Error != "" {
		ws.CloseNow()
		return nil, welcome, &refusedError{wire.Printable(welcome.Error)}
	}
	if !channelRe.MatchString(welcome.Channel) {
		ws.CloseNow()
		return nil, welcome, &refusedError{"the server gave an invalid channel name"}
	}
	session, err := webSocketSession(ws, true)
	return session, welcome, err
}

// run accepts streams from the server, and connects again when the
// connection drops, for example when a phone moves from Wi-Fi to mobile data.
func (h *Host) run(session *yamux.Session) {
	defer h.wg.Done()
	for {
		stop := context.AfterFunc(h.ctx, func() { session.Close() })
		for {
			stream, err := session.AcceptStream()
			if err != nil {
				break
			}
			go h.serveStream(stream)
		}
		stop()
		session.Close()

		var err error
		if session, err = h.reconnect(); err != nil {
			if h.ctx.Err() == nil {
				h.lost <- err
			}
			return
		}
	}
}

func (h *Host) reconnect() (*yamux.Session, error) {
	deadline := time.Now().Add(reconnectFor)
	delay := 500 * time.Millisecond
	for {
		if h.ctx.Err() != nil {
			return nil, h.ctx.Err()
		}
		session, _, err := register(h.ctx, h.server, wire.Hello{
			Version: wire.Version, Channel: h.welcome.Channel, Token: h.welcome.Token,
		})
		if err == nil {
			return session, nil
		}
		var refused *refusedError
		if errors.As(err, &refused) || time.Now().After(deadline) {
			return nil, err
		}
		select {
		case <-h.ctx.Done():
			return nil, h.ctx.Err()
		case <-time.After(delay):
		}
		delay = min(2*delay, 10*time.Second)
	}
}

func (h *Host) serveStream(stream net.Conn) {
	var kind [1]byte
	_ = stream.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(stream, kind[:]); err != nil {
		stream.Close()
		return
	}
	_ = stream.SetReadDeadline(time.Time{})
	switch kind[0] {
	case wire.StreamHTTP:
		h.deliver(stream)
	case wire.StreamSession:
		session, err := wire.Session(stream, true, wire.RelayWindow)
		if err != nil {
			stream.Close()
			return
		}
		h.serveSession(session)
	default:
		stream.Close()
	}
}

func (h *Host) serveSession(session *yamux.Session) {
	defer session.Close()
	stop := context.AfterFunc(h.ctx, func() { session.Close() })
	defer stop()
	for {
		conn, err := session.AcceptStream()
		if err != nil {
			return
		}
		go h.deliver(conn)
	}
}

func (h *Host) deliver(conn net.Conn) {
	select {
	case h.conns <- conn:
	case <-h.ctx.Done():
		conn.Close()
	}
}

// Handler takes the offers for direct connections and leaves everything else
// to next. authorized checks the password and replies when it's wrong, as our
// answer has our addresses.
func (h *Host) Handler(next http.Handler, authorized func(http.ResponseWriter, *http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.ports == nil {
			w.Header().Set(wire.PrivacyHeader, "high")
		}
		if r.URL.Path != wire.OfferPath {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "use POST", http.StatusMethodNotAllowed)
			return
		}
		if !authorized(w, r) {
			return
		}
		if h.ports == nil {
			http.Error(w, "no direct connections here", http.StatusForbidden)
			return
		}
		var offer wire.Description
		if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(&offer); err != nil {
			http.Error(w, "not an offer", http.StatusBadRequest)
			return
		}
		answer, err := h.answer(r.Context(), offer)
		if err != nil {
			http.Error(w, "can't connect directly", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	})
}

func (h *Host) answer(ctx context.Context, offer wire.Description) (answer wire.Description, err error) {
	select {
	case h.peers <- struct{}{}:
	default:
		return answer, errors.New("too many connections")
	}
	release := func() { <-h.peers }
	pc, err := newPeerConnection(h.welcome.STUN)
	if err != nil {
		release()
		return answer, err
	}
	defer func() {
		if err != nil {
			pc.Close()
			release()
		}
	}()
	channels := make(chan *webrtc.DataChannel, 1)
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		select {
		case channels <- dc:
		default:
		}
	})
	if err = pc.SetRemoteDescription(remote(offer)); err != nil {
		return answer, err
	}
	desc, err := pc.CreateAnswer(nil)
	if err != nil {
		return answer, err
	}
	if answer, err = describe(ctx, pc, desc, h.ports); err != nil {
		return answer, err
	}
	go func() {
		defer release()
		defer pc.Close()
		// The other side starts its timeout only once it has our answer.
		ctx, cancel := context.WithTimeout(h.ctx, directTimeout+5*time.Second)
		defer cancel()
		select {
		case dc := <-channels:
			if session, err := openSession(ctx, pc, dc, true); err == nil {
				h.serveSession(session)
			}
		case <-ctx.Done():
		}
	}()
	return answer, nil
}

func dialWebSocket(ctx context.Context, url string) (*websocket.Conn, error) {
	ws, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http"), nil)
	switch {
	case err == nil:
		ws.SetReadLimit(-1)
		return ws, nil
	case resp != nil && resp.StatusCode == http.StatusNotFound && strings.Contains(url, wire.ConnectPath):
		return nil, ErrNotFound
	case resp != nil:
		return nil, fmt.Errorf("the server replied with HTTP %d, is it a le-fi server?", resp.StatusCode)
	}
	return nil, fmt.Errorf("can't connect to the server: %w", err)
}

func webSocketSession(ws *websocket.Conn, server bool) (*yamux.Session, error) {
	return wire.Session(websocket.NetConn(context.Background(), ws, websocket.MessageBinary), server, wire.RelayWindow)
}
