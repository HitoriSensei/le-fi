// cloudflared has a data race of its own, in the lookup it does to find out
// which DNS server is used (origins.resolver.peekDial).

//go:build !race

package core

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudflare/cloudflared/tunnelrpc"
	"github.com/cloudflare/cloudflared/tunnelrpc/pogs"
	rpcquic "github.com/cloudflare/cloudflared/tunnelrpc/quic"
	"github.com/google/uuid"
	"github.com/quic-go/quic-go"
	"golang.org/x/net/http2"
)

// fakeEdge is enough of Cloudflare's side to run a quick tunnel without
// internet access: the API that gives out hostnames, and a server that
// tunnels connect to with QUIC over UDP or HTTP/2 over TCP.
type fakeEdge struct {
	conns chan edgeConn // tunnels that have registered
	// registerDelay is how long a tunnel waits for its registration.
	registerDelay time.Duration
}

// edgeConn requests the tunneled page the way Cloudflare does for a visitor.
type edgeConn interface {
	get(t *testing.T) []byte
}

func startFakeEdge(t *testing.T, udpBlocked bool) *fakeEdge {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		DNSNames:              []string{"quic.cftunnel.com", "h2.cftunnel.com"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}

	edge := &fakeEdge{conns: make(chan edgeConn, 9)}
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udp.Close() })
	addr := udp.LocalAddr().String()
	if !udpBlocked { // otherwise nothing answers
		edge.serveQUIC(t, udp, cert)
	}
	tcp, err := tls.Listen("tcp", addr, &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tcp.Close() })
	go edge.serveHTTP2(tcp)

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"success":true,"result":{"id":%q,"hostname":"fake-edge-test.trycloudflare.com","account_tag":"a","secret":"AAAA"}}`, uuid.New())
	}))
	t.Cleanup(api.Close)

	testTunnelArgs = []string{
		"--edge", addr, "--cacert", ca, "--quick-service", api.URL, "--no-prechecks",
	}
	realLookup := lookupHostname
	lookupHostname = func(context.Context, string) hostnameState { return hostnameExists }
	t.Cleanup(func() {
		testTunnelArgs = nil
		lookupHostname = realLookup
	})
	return edge
}

func (e *fakeEdge) serveQUIC(t *testing.T, udp net.PacketConn, cert tls.Certificate) {
	listener, err := quic.Listen(udp, &tls.Config{
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"argotunnel"},
	}, &quic.Config{EnableDatagrams: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept(context.Background())
			if err != nil {
				return
			}
			go func() {
				control, err := conn.AcceptStream(context.Background())
				if err != nil {
					return
				}
				e.register(conn.Context(), control, quicConn{conn})
			}()
		}
	}()
}

func (e *fakeEdge) serveHTTP2(tcp net.Listener) {
	transport, err := http2.ConfigureTransports(&http.Transport{})
	if err != nil {
		panic(err)
	}
	for {
		conn, err := tcp.Accept()
		if err != nil {
			return
		}
		go func() {
			// The tunnel dials, but the requests go to it.
			client, err := transport.NewClientConn(conn)
			if err != nil {
				return
			}
			fromEdge, toTunnel := io.Pipe()
			req, _ := http.NewRequest("GET", "https://edge/", fromEdge)
			req.Header.Set("Cf-Cloudflared-Proxy-Connection-Upgrade", "control-stream")
			resp, err := client.RoundTrip(req)
			if err != nil {
				return
			}
			e.register(context.Background(), struct {
				io.Reader
				io.WriteCloser
			}{resp.Body, toTunnel}, http2Conn{client})
		}()
	}
}

func (e *fakeEdge) register(ctx context.Context, control io.ReadWriteCloser, conn edgeConn) {
	_ = tunnelrpc.NewRegistrationServer(registration{edge: e, conn: conn}).Serve(ctx, control)
}

type registration struct {
	edge *fakeEdge
	conn edgeConn
}

func (r registration) RegisterConnection(context.Context, pogs.TunnelAuth, uuid.UUID, byte, *pogs.ConnectionOptions) (*pogs.ConnectionDetails, error) {
	time.Sleep(r.edge.registerDelay)
	r.edge.conns <- r.conn
	return &pogs.ConnectionDetails{UUID: uuid.New(), Location: "TEST"}, nil
}
func (registration) UnregisterConnection(context.Context)                   {}
func (registration) UpdateLocalConfiguration(context.Context, []byte) error { return nil }

type http2Conn struct{ *http2.ClientConn }

func (c http2Conn) get(t *testing.T) []byte {
	t.Helper()
	req, _ := http.NewRequest("GET", "https://fake-edge-test.trycloudflare.com/", nil)
	resp, err := c.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

type quicConn struct{ quic.Connection }

func (c quicConn) get(t *testing.T) []byte {
	t.Helper()
	stream, err := c.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	_ = stream.SetDeadline(time.Now().Add(time.Minute))
	request := rpcquic.RequestClientStream{ReadWriteCloser: stream}
	if err := request.WriteConnectRequestData("http://fake-edge-test.trycloudflare.com/", pogs.ConnectionTypeHTTP,
		pogs.Metadata{Key: "HttpMethod", Val: "GET"},
		pogs.Metadata{Key: "HttpHost", Val: "fake-edge-test.trycloudflare.com"},
	); err != nil {
		t.Fatal(err)
	}
	if resp, err := request.ReadConnectResponseData(); err != nil || resp.Error != "" {
		t.Fatalf("response %+v, err %v", resp, err)
	}
	body, err := io.ReadAll(stream)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestTunnel(t *testing.T) {
	edge := startFakeEdge(t, false)
	data := bytes.Repeat([]byte("le-fi"), 1_000_000)
	for range 2 { // the app starts many in one process
		sess, err := StartTunnel(context.Background(), io.Discard, nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(data)
		}))
		if err != nil {
			t.Fatal(err)
		}
		if want := "fake-edge-test"; sess.Channel != want {
			t.Errorf("channel = %q, want %q", sess.Channel, want)
		}
		select {
		case conn := <-edge.conns:
			if got := conn.get(t); !bytes.Equal(got, data) {
				t.Errorf("got %d bytes, want %d", len(got), len(data))
			}
		case <-time.After(20 * time.Second):
			t.Fatal("the tunnel never registered")
		}
		sess.Shutdown()
	}
}

func TestTunnelWithoutUDP(t *testing.T) {
	edge := startFakeEdge(t, true)
	old := udpTimeout
	udpTimeout = 2 * time.Second
	defer func() { udpTimeout = old }()
	sess, err := StartTunnel(context.Background(), io.Discard, nil, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "le-fi")
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Shutdown()
	if got := string((<-edge.conns).get(t)); got != "le-fi" {
		t.Errorf("got %q", got)
	}
}

func TestTunnelWaitsForRegistration(t *testing.T) {
	edge := startFakeEdge(t, false)
	edge.registerDelay = 2 * time.Second
	sess, err := StartTunnel(context.Background(), io.Discard, nil, http.NotFoundHandler())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Shutdown()
	select {
	case <-edge.conns:
	default:
		t.Error("the link was given out before the tunnel connected")
	}
}

func TestCancelledTunnel(t *testing.T) {
	edge := startFakeEdge(t, false)
	edge.registerDelay = time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := StartTunnel(ctx, io.Discard, nil, http.NotFoundHandler()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	sess, err := StartTunnel(context.Background(), io.Discard, nil, http.NotFoundHandler())
	if err != nil {
		t.Fatal(err)
	}
	sess.Shutdown()
}
