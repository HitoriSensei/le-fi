// Package p2p connects two devices, directly whenever the networks between
// them allow it and through a le-fi server when they don't.
package p2p

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/webrtc/v4"

	"le-fi/internal/wire"
)

const (
	// gatherTimeout is how long to wait for the STUN servers. On networks
	// that block UDP they never reply.
	gatherTimeout = 2 * time.Second
	// directTimeout is how long to try for a direct connection.
	directTimeout = 7 * time.Second
)

// DirectDisabled leaves only the way through the server, for tests.
var DirectDisabled atomic.Bool

func newPeerConnection(stun []string) (*webrtc.PeerConnection, error) {
	if DirectDisabled.Load() {
		return nil, errors.New("direct connections are off")
	}
	settings := webrtc.SettingEngine{}
	// It logs to stdout by default, which can be the file we're receiving.
	settings.LoggerFactory = &logging.DefaultLoggerFactory{Writer: io.Discard}
	settings.DetachDataChannels()
	settings.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	// With the defaults it takes 30s to notice that the other side is gone.
	settings.SetICETimeouts(5*time.Second, 10*time.Second, time.Second)
	settings.EnableDataChannelBlockWrite(true)
	settings.SetSCTPMaxReceiveBufferSize(8 << 20)
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeQueryOnly) // browsers hide their local address behind mDNS names
	settings.SetIncludeLoopbackCandidate(true)                     // two le-fi on one computer without a network
	var servers []webrtc.ICEServer
	if stun = onlySTUN(stun); len(stun) > 0 {
		servers = []webrtc.ICEServer{{URLs: stun}}
	}
	return webrtc.NewAPI(webrtc.WithSettingEngine(settings)).NewPeerConnection(webrtc.Configuration{ICEServers: servers})
}

// describe sets the offer or answer and returns it with all the addresses
// the device can be reached at. That's one message each way, so the server
// doesn't need to know anything about it.
func describe(ctx context.Context, pc *webrtc.PeerConnection, desc webrtc.SessionDescription, ports *portMapper) (wire.Description, error) {
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(desc); err != nil {
		return wire.Description{}, err
	}
	select {
	case <-gathered:
	case <-time.After(gatherTimeout):
	case <-ctx.Done():
		return wire.Description{}, ctx.Err()
	}
	local := pc.LocalDescription()
	return wire.Description{Type: local.Type.String(), SDP: ports.addTo(ctx, local.SDP)}, nil
}

// maxCandidates limits how many addresses the other side can make us send
// packets to, as nothing says that they're really its own.
const maxCandidates = 40

func remote(d wire.Description) webrtc.SessionDescription {
	var lines []string
	candidates := 0
	for line := range strings.Lines(d.SDP) {
		if strings.HasPrefix(line, "a=candidate:") {
			if candidates++; candidates > maxCandidates {
				continue
			}
		}
		lines = append(lines, line)
	}
	return webrtc.SessionDescription{Type: webrtc.NewSDPType(d.Type), SDP: strings.Join(lines, "")}
}

// onlySTUN drops anything else a server could tell us to connect to.
func onlySTUN(servers []string) []string {
	var stun []string
	for _, s := range servers {
		if strings.HasPrefix(s, "stun:") && len(stun) < 4 {
			stun = append(stun, s)
		}
	}
	return stun
}

// openSession waits for the data channel to open and starts a session in it.
func openSession(ctx context.Context, pc *webrtc.PeerConnection, dc *webrtc.DataChannel, server bool) (*yamux.Session, error) {
	opened, failed := make(chan struct{}), make(chan struct{}, 1)
	dc.OnOpen(func() { close(opened) })
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateClosed {
			select {
			case failed <- struct{}{}:
			default:
			}
		}
	})
	select {
	case <-opened:
	case <-failed:
		return nil, errors.New("no direct path")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	raw, err := dc.Detach()
	if err != nil {
		return nil, err
	}
	session, err := wire.Session(&channelStream{raw, bufio.NewReaderSize(raw, 256<<10)}, server, wire.DirectWindow)
	if err != nil {
		return nil, err
	}
	go func() {
		select {
		case <-failed:
			session.Close()
		case <-session.CloseChan():
		}
	}()
	return session, nil
}

// channelStream turns the messages of a data channel into a stream.
type channelStream struct {
	io.ReadWriteCloser
	r *bufio.Reader // a message has to be read all at once
}

// maxMessage is what every WebRTC implementation can take.
const maxMessage = 16 << 10

func (c *channelStream) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *channelStream) Write(p []byte) (int, error) {
	written := 0
	for len(p) > 0 {
		n, err := c.ReadWriteCloser.Write(p[:min(len(p), maxMessage)])
		written += n
		if err != nil {
			return written, err
		}
		p = p[n:]
	}
	return written, nil
}
