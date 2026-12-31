package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"le-fi/internal/p2p"
	"le-fi/internal/wire"
)

func bothWays(t *testing.T, test func(t *testing.T, direct bool)) {
	for name, direct := range map[string]bool{"direct": true, "relayed": false} {
		t.Run(name, func(t *testing.T) {
			startServer(t)
			p2p.DirectDisabled.Store(!direct)
			defer p2p.DirectDisabled.Store(false)
			test(t, direct)
		})
	}
}

func connectTo(t *testing.T, sess *Session, password string, direct bool) *Peer {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	peer, err := Connect(ctx, sess.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(peer.Close)
	if _, unauthorized, err := peer.Probe(ctx, password); err != nil || unauthorized {
		t.Fatalf("unauthorized = %v, err %v", unauthorized, err)
	}
	peer.GoDirect(ctx, password)
	if peer.Direct() != direct {
		t.Fatalf("direct = %v, want %v", peer.Direct(), direct)
	}
	return peer
}

func openChannel(t *testing.T, handler http.Handler, password string) *Session {
	t.Helper()
	sess, err := Open(context.Background(), io.Discard, handler, password)
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func randomData(n int) []byte {
	data := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(data)
	return data
}

func sendData(data []byte, password string) (http.Handler, <-chan XferResult) {
	return NewSendHandler("zażółć.bin", int64(len(data)), func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}, true, password, NewProgress(""))
}

func result(t *testing.T, done <-chan XferResult) XferResult {
	t.Helper()
	select {
	case res := <-done:
		return res
	case <-time.After(20 * time.Second):
		t.Fatal("no result")
		panic("unreachable")
	}
}

func TestSend(t *testing.T) {
	bothWays(t, func(t *testing.T, direct bool) {
		data := randomData(40 << 20)
		handler, done := sendData(data, "pw")
		sess := openChannel(t, handler, "pw")
		defer sess.Shutdown()
		peer := connectTo(t, sess, "pw", direct)
		ctx := context.Background()

		if role, unauthorized, err := peer.Probe(ctx, "bad"); err != nil || !unauthorized || role != RoleSender {
			t.Fatalf("role=%q unauthorized=%v err=%v", role, unauthorized, err)
		}
		start := time.Now()
		resp, err := peer.Pull(ctx, "pw")
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("got %d bytes, err %v", len(got), err)
		}
		t.Logf("%.0f MB/s", float64(len(data))/1e6/time.Since(start).Seconds())
		if name := ResponseFilename(resp); name != "zażółć.bin" {
			t.Errorf("name = %q", name)
		}
		peer.Confirm(ctx, resp)
		res := result(t, done)
		if res.Err != nil {
			t.Error(res.Err)
		}
		if err := sess.Drain(ctx, res); err != nil {
			t.Error(err)
		}
	})
}

// The file fits in the buffers, so the sender's side is done before anyone
// has read it.
func TestSendNotReceived(t *testing.T) {
	bothWays(t, func(t *testing.T, direct bool) {
		data := randomData(100 << 10)
		handler, done := sendData(data, "")
		sess := openChannel(t, handler, "")
		defer sess.Shutdown()
		peer := connectTo(t, sess, "", direct)
		if _, err := peer.Pull(context.Background(), ""); err != nil {
			t.Fatal(err)
		}
		res := result(t, done)
		if res.Err != nil {
			t.Fatal(res.Err)
		}
		peer.conn.Close()
		if err := sess.Drain(context.Background(), res); !errors.Is(err, errNotReceived) {
			t.Errorf("err = %v", err)
		}
	})
}

func TestReceive(t *testing.T) {
	bothWays(t, func(t *testing.T, direct bool) {
		data := randomData(20 << 20)
		var got bytes.Buffer
		var name string
		handler, done := NewReceiveHandler("me@here", func(n string) (io.Writer, error) { name = n; return &got, nil }, "", NewProgress(""))
		sess := openChannel(t, handler, "")
		defer sess.Shutdown()
		peer := connectTo(t, sess, "", direct)
		if err := peer.Push(context.Background(), "", "ą.bin", bytes.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		peer.Close()
		res := result(t, done)
		if res.Err != nil || !res.CRCChecked || !res.CRCOK || !bytes.Equal(got.Bytes(), data) || name != "ą.bin" {
			t.Errorf("result %+v, %d bytes as %q", res, got.Len(), name)
		}
		start := time.Now()
		if err := sess.Drain(context.Background(), res); err != nil || time.Since(start) > time.Second {
			t.Errorf("drain took %s, err %v", time.Since(start), err)
		}
	})
}

// curl and wget get the file under the link itself.
func TestPlainHTTP(t *testing.T) {
	startServer(t)
	data := randomData(5 << 20)
	handler, done := sendData(data, "pw")
	sess := openChannel(t, handler, "pw")
	defer sess.Shutdown()

	do := func(method, password string) *http.Response {
		req, _ := http.NewRequest(method, sess.URL, nil)
		if password != "" {
			req.SetBasicAuth("x", password)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	if resp := do("GET", "bad"); resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") == "" {
		t.Errorf("wrong password: HTTP %d", resp.StatusCode)
	}
	resp := do("GET", "pw")
	got, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(got, data) {
		t.Errorf("got %d bytes, err %v", len(got), err)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment; filename=") {
		t.Errorf("Content-Disposition = %q", resp.Header.Get("Content-Disposition"))
	}
	if err := sess.Drain(context.Background(), result(t, done)); err != nil {
		t.Error(err)
	}
}

func TestNotFound(t *testing.T) {
	srv := startServer(t)
	if _, err := Connect(context.Background(), "no-such-channel-here"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
	resp, err := http.Get(srv.URL + "/no-such-channel-here")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("HTTP %d", resp.StatusCode)
	}
}

// The channel has to survive a dropped connection to the server.
func TestReconnect(t *testing.T) {
	srv := startServer(t)
	data := randomData(1000)
	handler, _ := sendData(data, "")
	sess := openChannel(t, handler, "")
	defer sess.Shutdown()
	srv.drop()
	for deadline := time.Now().Add(10 * time.Second); ; {
		resp, err := http.Get(sess.URL)
		if err == nil {
			got, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if bytes.Equal(got, data) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the channel didn't come back")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestParseChannel(t *testing.T) {
	if err := SetServer(""); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"brave-red-fox-one":                             "brave-red-fox-one",
		" https://le-fi.petedoes.it/Brave-red-fox-one ": "brave-red-fox-one",
		"https://le-fi.petedoes.it/brave-red/?x":        "brave-red",
		"https://le-fi.petedoes.it/a/b":                 "",
		"https://le-fi.petedoes.it.evil.com/brave-red":  "",
		"https://le-fi.petedoes.it@evil.com/brave-red":  "",
		"https://example.com/brave-red":                 "",
		"http://le-fi.petedoes.it/brave-red":            "",
		"evil.com/":                                     "",
		"":                                              "",
	} {
		if got := ParseChannel(in); got != want {
			t.Errorf("ParseChannel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSetServer(t *testing.T) {
	defer SetServer("")
	for in, want := range map[string]string{
		"":                            "https://le-fi.petedoes.it",
		"Example.com":                 "https://example.com",
		"https://example.com:8443/":   "https://example.com:8443",
		"http://192.168.1.2:8080":     "http://192.168.1.2:8080",
		"ftp://example.com":           "",
		"https://example.com/path":    "",
		"https://user:pw@example.com": "",
		"https://":                    "",
	} {
		err := SetServer(in)
		if (err != nil) != (want == "") || (err == nil && serverURL != want) {
			t.Errorf("SetServer(%q): %q, err %v", in, serverURL, err)
		}
	}
}

// Our addresses are only for those who know the password.
func TestOfferNeedsPassword(t *testing.T) {
	startServer(t)
	handler, _ := sendData(randomData(1000), "pw")
	sess := openChannel(t, handler, "pw")
	defer sess.Shutdown()
	ctx := context.Background()
	for _, password := range []string{"", "bad"} {
		peer, err := Connect(ctx, sess.Channel)
		if err != nil {
			t.Fatal(err)
		}
		peer.GoDirect(ctx, password)
		if peer.Direct() {
			t.Errorf("password %q got a direct connection", password)
		}
		req, _ := newRequest(ctx, http.MethodPost, "http://le-fi"+wire.OfferPath, password, strings.NewReader("{}"))
		resp, err := peer.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if body, _ := io.ReadAll(resp.Body); resp.StatusCode != 401 || strings.Contains(string(body), "candidate") {
			t.Errorf("password %q: HTTP %d %s", password, resp.StatusCode, body)
		}
		resp.Body.Close()
		peer.Close()
	}
}

func TestHighPrivacy(t *testing.T) {
	defer SetHighPrivacy(false)
	for _, side := range []string{"host", "peer"} {
		t.Run(side, func(t *testing.T) {
			startServer(t)
			SetHighPrivacy(side == "host")
			var got bytes.Buffer
			offers := 0
			handler, done := NewReceiveHandler("me@here", func(string) (io.Writer, error) { return &got, nil }, "", NewProgress(""))
			sess := openChannel(t, handler, "")
			defer sess.Shutdown()
			// Sees the requests before anything else does.
			next := sess.srv.Handler
			sess.srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == wire.OfferPath {
					offers++
				}
				next.ServeHTTP(w, r)
			})
			SetHighPrivacy(side == "peer")
			start := time.Now()
			peer := connectTo(t, sess, "", false)
			if time.Since(start) > time.Second || offers != 0 {
				t.Errorf("%d offers, took %s", offers, time.Since(start))
			}
			data := randomData(1 << 20)
			if err := peer.Push(context.Background(), "", "", bytes.NewReader(data)); err != nil {
				t.Fatal(err)
			}
			if res := result(t, done); res.Err != nil || !bytes.Equal(got.Bytes(), data) {
				t.Errorf("%+v", res)
			}
			if side == "host" {
				req, _ := http.NewRequest(http.MethodPost, "http://le-fi"+wire.OfferPath, strings.NewReader(`{"type":"offer","sdp":""}`))
				if resp, err := peer.client.Do(req); err != nil || resp.StatusCode != http.StatusForbidden {
					t.Errorf("an offer got %v, err %v", resp, err)
				}
				resp, err := peer.client.Head(peer.url)
				if err != nil || resp.Header.Get(identityHeader) != "" {
					t.Errorf("identity %q, err %v", resp.Header.Get(identityHeader), err)
				}
			}
		})
	}
}

func TestWrongPasswordsAreSlow(t *testing.T) {
	handler, _ := sendData(nil, "pw")
	start := time.Now()
	done := make(chan struct{})
	for range 4 {
		go func() {
			r := httptest.NewRequest("HEAD", "/", nil)
			r.SetBasicAuth("x", "bad")
			handler.ServeHTTP(httptest.NewRecorder(), r)
			done <- struct{}{}
		}()
	}
	for range 4 {
		<-done
	}
	if took := time.Since(start); took < 4*wrongPasswordDelay {
		t.Errorf("4 guesses took %s", took)
	}
}

func TestArchiveHasNoOwner(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := StreamTarGz(&buf, dir); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&buf)
	if err != nil {
		t.Fatal(err)
	}
	h, err := tar.NewReader(gz).Next()
	if err != nil || h.Uname != "" || h.Gname != "" || h.Uid != 0 || h.Gid != 0 {
		t.Errorf("header %+v, err %v", h, err)
	}
}
