// Package wire is what the server, the devices and the web page agree
// on. le-fi-server has its own copy of what it needs. A change that older ones
// can't work with needs a new Version.
//
// A device that opens a channel keeps a WebSocket to the server, with yamux
// streams in it. Each stream starts with a byte that says what's inside: a
// plain HTTP connection, from curl and such, or another yamux session, from
// a le-fi or a web page. HTTP requests go through that session. The first
// one is a WebRTC offer, and when that gives a direct connection, a yamux
// session in its data channel replaces the one through the server.
package wire

import (
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/yamux"
)

const Version = 1

// Paths on the server. A channel name can't start with an underscore.
const (
	HostPath    = "/_/host"
	ConnectPath = "/_/connect/"
)

// OfferPath is where the device that opened the channel takes a Description
// with a WebRTC offer and replies with one with the answer.
const OfferPath = "/_/offer"

// PrivacyHeader is "high" in the responses of a device that takes no offers.
// The other side then doesn't make one, as that would give away its addresses
// for nothing.
const PrivacyHeader = "X-Le-Fi-Privacy"

// The sender's last bytes can be on the way for a long time, so whoever takes
// the file says when they've got all of it: with a POST to ReceivedPath and
// the value of the response's TransferHeader as its body.
const (
	ReceivedPath   = "/_/received"
	TransferHeader = "X-Le-Fi-Transfer"
)

const DataChannel = "le-fi"

// What's in a stream from the server, as its first byte.
const (
	StreamHTTP    = 'h'
	StreamSession = 's'
)

// Hello is the first message on HostPath. Channel and Token are empty for a
// new channel, and given to get the same one back after a dropped connection.
type Hello struct {
	Version int    `json:"version"`
	Channel string `json:"channel,omitempty"`
	Token   string `json:"token,omitempty"`
}

// Welcome is the reply to Hello.
type Welcome struct {
	Channel string   `json:"channel,omitempty"`
	Token   string   `json:"token,omitempty"`
	STUN    []string `json:"stun,omitempty"`
	Error   string   `json:"error,omitempty"`
}

type Description struct {
	Type string `json:"type"`
	SDP  string `json:"sdp"`
}

// Session runs yamux over conn. window is how much a stream can have on the
// way, so it limits the speed on connections with a high latency.
func Session(conn io.ReadWriteCloser, server bool, window uint32) (*yamux.Session, error) {
	config := yamux.DefaultConfig()
	config.LogOutput = io.Discard
	config.MaxStreamWindowSize = window
	// Proxies drop WebSockets that are quiet for a minute or so.
	config.KeepAliveInterval = 20 * time.Second
	// Also how long a write can wait on a slow connection.
	config.ConnectionWriteTimeout = time.Minute
	if server {
		return yamux.Server(conn, config)
	}
	return yamux.Client(conn, config)
}

// Printable removes from a text that came from the other side what could
// control a terminal or make the text look like a different one.
func Printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == utf8.RuneError || !unicode.IsControl(r) && !unicode.Is(unicode.Bidi_Control, r) {
			return r
		}
		return -1
	}, s)
}

const (
	RelayWindow  = 4 << 20
	DirectWindow = 16 << 20
)
