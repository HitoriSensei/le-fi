package p2p

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/pion/webrtc/v4"

	"le-fi/internal/wire"
)

// ErrNotFound is returned when no one is on the channel.
var ErrNotFound = errors.New("no one is on this channel")

// Peer is a connection to the device that opened a channel. It goes through
// the server until GoDirect.
type Peer struct {
	server  string
	session *yamux.Session
	pc      *webrtc.PeerConnection // nil when going through the server
	ports   *portMapper
}

// Dial connects to a channel through the server. Without direct, GoDirect
// does nothing.
func Dial(ctx context.Context, server, channel string, direct bool) (*Peer, error) {
	p := &Peer{server: server}
	if direct {
		p.ports = newPortMapper()
	}
	ws, err := dialWebSocket(ctx, server+wire.ConnectPath+channel)
	if err != nil {
		return nil, err
	}
	if p.session, err = webSocketSession(ws, false); err != nil {
		ws.CloseNow()
		return nil, err
	}
	return p, nil
}

// GoDirect exchanges addresses with the other side and moves to a direct
// connection. If there's no way to connect directly, it stays as it was.
// authorize adds the channel's password to a request. Nothing else can use the
// connection in the meantime.
func (p *Peer) GoDirect(ctx context.Context, authorize func(*http.Request)) {
	if p.ports == nil || p.pc != nil {
		return
	}
	pc, session, err := p.dialDirect(ctx, authorize)
	if err != nil {
		return
	}
	p.session.Close()
	p.pc, p.session = pc, session
}

// Direct tells whether the data doesn't go through the server.
func (p *Peer) Direct() bool { return p.pc != nil }

func (p *Peer) DialContext(context.Context, string, string) (net.Conn, error) {
	return p.session.Open()
}

func (p *Peer) Close() error {
	// Closing the session drops what the streams still have to send, like
	// the message that they're closed.
	for deadline := time.Now().Add(time.Second); p.session.NumStreams() > 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	err := p.session.Close()
	if p.pc != nil {
		p.pc.Close()
	}
	if p.ports != nil {
		p.ports.close()
	}
	return err
}

func (p *Peer) dialDirect(ctx context.Context, authorize func(*http.Request)) (*webrtc.PeerConnection, *yamux.Session, error) {
	ctx, cancel := context.WithTimeout(ctx, gatherTimeout*2+directTimeout)
	defer cancel()
	client := &http.Client{Transport: &http.Transport{DialContext: p.DialContext, DisableKeepAlives: true}}

	pc, err := newPeerConnection(stunServers(ctx, p.server))
	if err != nil {
		return nil, nil, err
	}
	session, err := func() (*yamux.Session, error) {
		dc, err := pc.CreateDataChannel(wire.DataChannel, nil)
		if err != nil {
			return nil, err
		}
		desc, err := pc.CreateOffer(nil)
		if err != nil {
			return nil, err
		}
		offer, err := describe(ctx, pc, desc, p.ports)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(offer)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://le-fi"+wire.OfferPath, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		authorize(req)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		var answer wire.Description
		if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&answer); err != nil {
			return nil, err
		}
		if err := pc.SetRemoteDescription(remote(answer)); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, directTimeout)
		defer cancel()
		return openSession(ctx, pc, dc, false)
	}()
	if err != nil {
		pc.Close()
	}
	return pc, session, err
}

// stunServers returns the ones the server recommends. Without them devices
// can still find each other on a local network.
func stunServers(ctx context.Context, server string) []string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/_/config", nil)
	if err != nil {
		return nil
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var config struct{ STUN []string }
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&config)
	return config.STUN
}
