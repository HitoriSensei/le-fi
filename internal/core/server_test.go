package core

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/hashicorp/yamux"

	"le-fi/internal/wire"
)

// envTestServer is a le-fi-server binary to test with. The tests have a
// small server of their own without it.
const envTestServer = "LEFI_TEST_SERVER"

type testServer struct {
	URL string
	// drop breaks all connections, open channels can come back.
	drop func()
}

func startServer(t *testing.T) *testServer {
	t.Helper()
	var srv *testServer
	if binary := os.Getenv(envTestServer); binary != "" {
		srv = realServer(t, binary)
	} else {
		s := httptest.NewServer(newFakeServer())
		t.Cleanup(func() {
			s.CloseClientConnections()
			s.Close()
		})
		srv = &testServer{s.URL, s.CloseClientConnections}
	}
	old := serverURL
	if err := SetServer(srv.URL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { serverURL = old })
	return srv
}

func realServer(t *testing.T, binary string) *testServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ln.Addr().String()
	ln.Close()
	var cmd *exec.Cmd
	stop := func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	run := func() {
		cmd = exec.Command(binary)
		cmd.Env = append(os.Environ(), "LEFI_LISTEN="+address, "LEFI_SECRET=0123456789abcdef", "LEFI_STUN=stun:127.0.0.1:9")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for range 100 {
			if resp, err := http.Get("http://" + address + "/_/health"); err == nil {
				resp.Body.Close()
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		stop()
		t.Fatal("the server didn't start")
	}
	run()
	t.Cleanup(func() { stop() })
	return &testServer{"http://" + address, func() { stop(); run() }}
}

// fakeServer does what le-fi-server does, without its limits and checks.
type fakeServer struct {
	http.ServeMux
	mu       sync.Mutex
	channels map[string]*yamux.Session
}

func newFakeServer() *fakeServer {
	s := &fakeServer{channels: map[string]*yamux.Session{}}
	s.HandleFunc(wire.HostPath, s.host)
	s.HandleFunc(wire.ConnectPath+"{channel}", s.connect)
	s.HandleFunc("/_/config", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "{}") })
	s.HandleFunc("/{channel}", s.proxy)
	return s
}

func (s *fakeServer) host(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	var hello wire.Hello
	if wsjson.Read(r.Context(), ws, &hello) != nil {
		return
	}
	name := hello.Channel
	if name == "" {
		name = "brave-red-fox-one"
	} else if hello.Token != "token" {
		_ = wsjson.Write(r.Context(), ws, wire.Welcome{Error: "wrong token"})
		return
	}
	if wsjson.Write(r.Context(), ws, wire.Welcome{Channel: name, Token: "token"}) != nil {
		return
	}
	session, err := wire.Session(websocket.NetConn(r.Context(), ws, websocket.MessageBinary), false, wire.RelayWindow)
	if err != nil {
		return
	}
	defer session.Close()
	s.mu.Lock()
	s.channels[name] = session
	s.mu.Unlock()
	<-session.CloseChan()
	s.mu.Lock()
	if s.channels[name] == session {
		delete(s.channels, name)
	}
	s.mu.Unlock()
}

// stream returns nil when there's no such channel.
func (s *fakeServer) stream(r *http.Request, kind byte) net.Conn {
	var session *yamux.Session
	// The device can show the link a moment before we have the session.
	for range 20 {
		s.mu.Lock()
		session = s.channels[r.PathValue("channel")]
		s.mu.Unlock()
		if session != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if session == nil {
		return nil
	}
	stream, err := session.Open()
	if err != nil {
		return nil
	}
	_, _ = stream.Write([]byte{kind})
	return stream
}

func (s *fakeServer) connect(w http.ResponseWriter, r *http.Request) {
	stream := s.stream(r, wire.StreamSession)
	if stream == nil {
		http.NotFound(w, r)
		return
	}
	defer stream.Close()
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	conn := websocket.NetConn(r.Context(), ws, websocket.MessageBinary)
	go func() {
		_, _ = io.Copy(stream, conn)
		stream.Close()
	}()
	_, _ = io.Copy(conn, stream)
}

func (s *fakeServer) proxy(w http.ResponseWriter, r *http.Request) {
	stream := s.stream(r, wire.StreamHTTP)
	if stream == nil {
		http.NotFound(w, r)
		return
	}
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return stream, nil }}
	defer transport.CloseIdleConnections()
	transfer := ""
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host, p.Out.URL.Path = "http", "le-fi", "/"
		},
		ModifyResponse: func(resp *http.Response) error {
			transfer = resp.Header.Get(wire.TransferHeader)
			return nil
		},
	}
	proxy.ServeHTTP(w, r)
	if transfer != "" {
		client := &http.Client{Transport: transport}
		if resp, err := client.Post("http://le-fi"+wire.ReceivedPath, "", strings.NewReader(transfer)); err == nil {
			resp.Body.Close()
		}
	}
}
