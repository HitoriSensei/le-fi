package mobile

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"le-fi/internal/core"
)

func TestMain(m *testing.M) {
	SetLocalMode()
	os.Exit(m.Run())
}

type events struct {
	ready, failed   chan string
	done            chan int64
	waiting, closed chan struct{}
}

func newEvents() *events {
	return &events{make(chan string, 1), make(chan string, 1), make(chan int64, 1), make(chan struct{}, 9), make(chan struct{}, 1)}
}
func (e *events) OnPublishing()           {}
func (e *events) OnReady(_, url string)   { e.ready <- url }
func (e *events) OnProgress(int64, int64) {}
func (e *events) OnWaiting()              { e.waiting <- struct{}{} }
func (e *events) OnDone(n int64)          { e.done <- n }
func (e *events) OnFailed(kind, _ string) { e.failed <- kind }
func (e *events) OnClosed()               { e.closed <- struct{}{} }

func get[T any](t *testing.T, what string, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// diskFiles is a Files over a list of paths relative to dir.
type diskFiles struct {
	dir   string
	paths []string
}

func (d diskFiles) info(i int) os.FileInfo {
	info, err := os.Stat(filepath.Join(d.dir, d.paths[i]))
	if err != nil {
		panic(err)
	}
	return info
}
func (d diskFiles) Len() int            { return len(d.paths) }
func (d diskFiles) Path(i int) string   { return d.paths[i] }
func (d diskFiles) IsDir(i int) bool    { return d.info(i).IsDir() }
func (d diskFiles) Size(i int) int64    { return d.info(i).Size() }
func (d diskFiles) ModTime(i int) int64 { return d.info(i).ModTime().UnixMilli() }
func (d diskFiles) Open(i int) (int, error) {
	return syscall.Open(filepath.Join(d.dir, d.paths[i]), syscall.O_RDONLY, 0)
}

type diskSink struct {
	path string
	name string
}

func (d *diskSink) Create(name string) (int, error) {
	d.name = name
	return syscall.Open(d.path, syscall.O_CREAT|syscall.O_WRONLY|syscall.O_TRUNC, 0o600)
}

func testFile(t *testing.T, size int) (diskFiles, []byte) {
	t.Helper()
	data := make([]byte, size)
	_, _ = rand.Read(data)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return diskFiles{dir, []string{"a.bin"}}, data
}

func channelOf(url string) string { return ParseChannel(url) }

func TestSendRetriesAfterDrop(t *testing.T) {
	files, data := testFile(t, 30<<20)
	ev := newEvents()
	Send("zażółć \"1\".bin", false, files, "pw", ev)
	url := get(t, "link", ev.ready)

	if _, unauthorized, err := core.Probe(context.Background(), url, "bad"); err != nil || !unauthorized {
		t.Fatalf("wrong password: unauthorized=%v err=%v", unauthorized, err)
	}

	resp, err := core.Pull(context.Background(), url, "pw")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 1000)
	resp.Body.Close()
	get(t, "retry", ev.waiting)

	resp, err = core.Pull(context.Background(), url, "pw")
	if err != nil {
		t.Fatal(err)
	}
	if name := core.ResponseFilename(resp); name != "zażółć \"1\".bin" {
		t.Errorf("filename = %q", name)
	}
	got, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("got %d bytes, err %v", len(got), err)
	}
	if n := get(t, "done", ev.done); n != int64(len(data)) {
		t.Errorf("done with %d bytes", n)
	}
	get(t, "closed", ev.closed)
}

func TestSendArchive(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "photos/empty"), 0o700)
	_ = os.WriteFile(filepath.Join(dir, "photos/x.txt"), []byte("hello"), 0o600)
	files := diskFiles{dir, []string{"photos", "photos/empty", "photos/x.txt"}}
	ev := newEvents()
	Send("photos.tar.gz", true, files, "", ev)
	resp, err := http.Get(get(t, "link", ev.ready))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for tr := tar.NewReader(gz); ; {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		got = append(got, hdr.Name+":"+string(body))
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	if want := "photos/: photos/empty/: photos/x.txt:hello"; strings.Join(got, " ") != want {
		t.Errorf("got %q, want %q", got, want)
	}
	get(t, "closed", ev.closed)
}

func TestReceive(t *testing.T) {
	_, data := testFile(t, 5<<20)
	sink := &diskSink{path: filepath.Join(t.TempDir(), "out")}
	ev := newEvents()
	Receive("Pixel", "pw", sink, ev)
	url := get(t, "link", ev.ready)
	if err := core.Push(context.Background(), url, "bad", "", strings.NewReader("x")); err == nil {
		t.Fatal("wrong password was accepted")
	}
	if err := core.Push(context.Background(), url, "pw", "../dir/zdjęcie 1.jpg", bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	get(t, "done", ev.done)
	if got, _ := os.ReadFile(sink.path); !bytes.Equal(got, data) {
		t.Error("received file differs")
	}
	if sink.name != "zdjęcie 1.jpg" {
		t.Errorf("name = %q", sink.name)
	}
	get(t, "closed", ev.closed)
}

func TestReceiveChecksumMismatch(t *testing.T) {
	ev := newEvents()
	Receive("Pixel", "", &diskSink{path: filepath.Join(t.TempDir(), "out")}, ev)
	req, _ := http.NewRequest(http.MethodPut, get(t, "link", ev.ready), io.NopCloser(strings.NewReader("data")))
	req.Trailer = http.Header{"X-Crc32": {"00000000"}}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if kind := get(t, "failure", ev.failed); kind != FailedChecksum {
		t.Errorf("kind = %q", kind)
	}
	get(t, "closed", ev.closed)
}

func TestConnect(t *testing.T) {
	files, data := testFile(t, 5<<20)

	var received bytes.Buffer
	var name string
	recv, _ := core.NewReceiveHandler(nil, func(n string) (io.Writer, error) { name = n; return &received, nil }, "pw", core.NewProgress(""))
	receiver := httptest.NewServer(recv)
	defer receiver.Close()
	send, _ := core.NewSendHandler("a.bin", int64(len(data)), func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}, true, "", core.NewProgress(""))
	sender := httptest.NewServer(send)
	defer sender.Close()

	for _, c := range []struct{ password, want string }{{"", FailedPassword}, {"bad", FailedWrongPassword}} {
		ev := newEvents()
		SendTo(channelOf(receiver.URL), c.password, "ą.bin", false, files, ev)
		if kind := get(t, "failure", ev.failed); kind != c.want {
			t.Errorf("password %q: %q, want %q", c.password, kind, c.want)
		}
	}
	ev := newEvents()
	SendTo(channelOf(sender.URL), "", "a", false, files, ev)
	if kind := get(t, "failure", ev.failed); kind != FailedWrongDirection {
		t.Errorf("sending to a sender: %q", kind)
	}

	ev = newEvents()
	SendTo(channelOf(receiver.URL), "pw", "ą.bin", false, files, ev)
	get(t, "sent", ev.done)
	if !bytes.Equal(received.Bytes(), data) || name != "ą.bin" {
		t.Errorf("sent %d bytes as %q", received.Len(), name)
	}

	sink := &diskSink{path: filepath.Join(t.TempDir(), "out")}
	ev = newEvents()
	ReceiveFrom(channelOf(sender.URL), "", sink, ev)
	get(t, "received", ev.done)
	if got, _ := os.ReadFile(sink.path); !bytes.Equal(got, data) || sink.name != "a.bin" {
		t.Errorf("received %d bytes as %q", len(got), sink.name)
	}
}

func TestReceiveFromDroppedConnection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Le-Fi-Role", "sender")
		w.Header().Set("Content-Length", "1000")
		fmt.Fprint(w, "short")
	}))
	defer srv.Close()
	ev := newEvents()
	ReceiveFrom(channelOf(srv.URL), "", &diskSink{path: filepath.Join(t.TempDir(), "out")}, ev)
	if kind := get(t, "failure", ev.failed); kind != FailedOther {
		t.Errorf("kind = %q", kind)
	}
}

func TestCancel(t *testing.T) {
	ev := newEvents()
	tr := Receive("Pixel", "", &diskSink{}, ev)
	get(t, "link", ev.ready)
	tr.Cancel()
	if kind := get(t, "failure", ev.failed); kind != FailedCancelled {
		t.Errorf("kind = %q", kind)
	}
	get(t, "closed", ev.closed)
}

func TestParseChannel(t *testing.T) {
	t.Setenv(core.EnvLocalMode, "")
	for in, want := range map[string]string{
		"brave-red-fox-one": "brave-red-fox-one",
		" https://Brave-red-fox-one.trycloudflare.com/ ": "brave-red-fox-one",
		"brave-red.trycloudflare.com":                    "brave-red",
		"https://brave-red.trycloudflare.com/x?y":        "brave-red",
		"https://example.com/":                           "",
		"https://example.com/.trycloudflare.com":         "",
		"https://a@evil.com#.trycloudflare.com":          "",
		"https://brave-red":                              "",
		"http://brave-red.trycloudflare.com":             "",
		"evil.com/":                                      "",
		"":                                               "",
	} {
		if got := ParseChannel(in); got != want {
			t.Errorf("ParseChannel(%q) = %q, want %q", in, got, want)
		}
	}
}
