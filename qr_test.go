package main

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

const testLink = "https://le-fi.petedoes.it/spring-desirable-batch-ultra"

func testMatrix(t *testing.T) *qrMatrix {
	t.Helper()
	m, err := newQRMatrix(testLink)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// expectMatrix compares what a mode drew with the code it was given.
func expectMatrix(t *testing.T, m *qrMatrix, black func(x, y int) bool) {
	t.Helper()
	for y := range m.size {
		for x := range m.size {
			if black(x, y) != m.black(x, y) {
				t.Fatalf("module %d,%d: black = %v, want %v", x, y, !m.black(x, y), m.black(x, y))
			}
		}
	}
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func TestQR_Size(t *testing.T) {
	if m := testMatrix(t); m.size != 29+2*qrQuiet {
		t.Errorf("a usual link takes %d modules, want 29", m.size-2*qrQuiet)
	}
}

func TestQR_UTF8(t *testing.T) {
	m := testMatrix(t)
	for _, colored := range []bool{true, false} {
		var out bytes.Buffer
		writeUTF8(&out, m, colored)
		lines := strings.Split(ansiRe.ReplaceAllString(out.String(), ""), "\n")
		expectMatrix(t, m, func(x, y int) bool {
			c := []rune(lines[y/2])[x]
			drawn := c == '█' || (c == '▀' && y%2 == 0) || (c == '▄' && y%2 == 1)
			return drawn == colored // without color the white modules are drawn
		})
	}
}

func TestQR_ASCII(t *testing.T) {
	m := testMatrix(t)
	var out bytes.Buffer
	writeASCII(&out, m, false)
	lines := strings.Split(out.String(), "\n")
	expectMatrix(t, m, func(x, y int) bool { return lines[y][2*x:2*x+2] == "  " })

	out.Reset()
	writeASCII(&out, m, true)
	text := strings.ReplaceAll(strings.TrimSuffix(out.String(), "\n"), ansiReset, "")
	for i, line := range strings.Split(text, "\n") {
		if width := len(ansiRe.ReplaceAllString(line, "")); width != 2*m.size {
			t.Errorf("line %d is %d wide, want %d", i, width, 2*m.size)
		}
	}
	for i := 0; i < len(text); i++ {
		if text[i] > 0x7e {
			t.Fatalf("byte %#x isn't ASCII", text[i])
		}
	}
}

func TestQR_Images(t *testing.T) {
	m := testMatrix(t)
	var kitty, iterm bytes.Buffer
	if err := writeKitty(&kitty, m); err != nil {
		t.Fatal(err)
	}
	if err := writeITerm(&iterm, m); err != nil {
		t.Fatal(err)
	}

	var data string
	for _, chunk := range regexp.MustCompile(`\x1b_G[^;]*;([^\x1b]*)\x1b\\`).FindAllStringSubmatch(kitty.String(), -1) {
		data += chunk[1]
	}
	_, itermData, _ := strings.Cut(strings.TrimSuffix(iterm.String(), "\a"), ":")
	for name, encoded := range map[string]string{"kitty": data, "iterm": itermData} {
		raw, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		expectMatrix(t, m, func(x, y int) bool {
			r, _, _, _ := img.At(x*imageScale+imageScale/2, y*imageScale+imageScale/2).RGBA()
			return r == 0
		})
	}
}

func TestParseQueryReply(t *testing.T) {
	for reply, want := range map[string]qrMode{
		"\x1b_Gi=31;OK\x1b\\\x1b[?62;c":         qrKitty,
		"\x1b_Gi=31;EINVAL:bad\x1b\\\x1b[?62;c": qrNone,
		"\x1b[?62;4;22c":                        qrSixel,
		"\x1b[?64;1;2;4c":                       qrSixel,
		"\x1b[?4c":                              qrNone,
		"\x1b[?1;2c":                            qrNone,
		"":                                      qrNone,
	} {
		if got := parseQueryReply([]byte(reply)); got != want {
			t.Errorf("%q: %s, want %s", reply, got, want)
		}
	}
}

func TestExtractQRMode(t *testing.T) {
	for _, c := range []struct {
		args, env string
		mode      qrMode
		rest      string
		wantErr   bool
	}{
		{args: "a.txt", mode: qrAuto, rest: "a.txt"},
		{args: "a.txt --qr utf8", mode: qrUTF8, rest: "a.txt"},
		{args: "--qr=NONE a.txt", mode: qrNone, rest: "a.txt"},
		{args: "a.txt", env: "ascii", mode: qrASCII, rest: "a.txt"},
		{args: "--qr sixel", env: "ascii", mode: qrSixel},
		{args: "a.txt", env: "nonsense", mode: qrAuto, rest: "a.txt"},
		{args: "--qr nonsense", wantErr: true},
		{args: "--qr", wantErr: true},
	} {
		t.Setenv(envQR, c.env)
		rest, mode, err := extractQRMode(strings.Fields(c.args))
		if (err != nil) != c.wantErr {
			t.Errorf("%q: err = %v", c.args, err)
			continue
		}
		if err == nil && (mode != c.mode || strings.Join(rest, " ") != c.rest) {
			t.Errorf("%q with %s=%q: %s %q", c.args, envQR, c.env, mode, rest)
		}
	}
}

// Runs the binary in a terminal that answers queries with reply, and
// returns what it printed until the end of its messages.
func outputInTerminal(t *testing.T, reply string, cols int, args []string, env ...string) string {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	cmd := exec.Command(binPath, args...)
	cmd.Stdout = out
	cmd.Env = append(os.Environ(), "LEFI_LOCAL=1", "LEFI_QR=", "TERM=xterm-256color", "TERM_PROGRAM=", "LC_TERMINAL=", "TMUX=", "STY=", "LC_ALL=C.UTF-8")
	cmd.Env = append(cmd.Env, env...)
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 50, Cols: uint16(cols)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		tty.Close()
	}()

	text := make(chan string, 1)
	go func() {
		var seen []byte
		buf := make([]byte, 4096)
		for answered := false; !bytes.Contains(seen, []byte("waiting for transfer")); {
			n, err := tty.Read(buf)
			if err != nil {
				break
			}
			seen = append(seen, buf[:n]...)
			if !answered && bytes.Contains(seen, []byte(attributesQuery)) {
				answered = true
				_, _ = tty.WriteString(reply)
			}
		}
		text <- string(seen)
	}()
	select {
	case s := <-text:
		return s
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for the output")
		return ""
	}
}

func TestQR_Detection(t *testing.T) {
	const kitty, iterm, sixel, utf8, ascii = "\x1b_Ga=T", "\x1b]1337;File=", "\x1bP0;1q", "▀", ansiBlackBg
	all := []string{kitty, iterm, sixel, utf8, ascii}
	const plainReply = "\x1b[?1;2c"
	for _, c := range []struct {
		name, reply string
		cols        int
		args        []string
		env         []string
		want        string // "" for no code
	}{
		{name: "kitty", reply: "\x1b_Gi=31;OK\x1b\\\x1b[?62;c", cols: 100, want: kitty},
		{name: "sixel", reply: "\x1b[?62;4c", cols: 100, want: sixel},
		{name: "iterm", cols: 100, env: []string{"TERM_PROGRAM=iTerm.app"}, want: iterm},
		{name: "utf8", reply: plainReply, cols: 100, want: utf8},
		{name: "no reply", cols: 100, want: utf8},
		{name: "ascii", reply: plainReply, cols: 100, env: []string{"LC_ALL=C"}, want: ascii},
		{name: "too narrow", reply: plainReply, cols: 25},
		{name: "none", reply: plainReply, cols: 100, args: []string{"--qr", "none"}},
		{name: "forced by env", reply: plainReply, cols: 100, env: []string{"LEFI_QR=sixel"}, want: sixel},
		{name: "flag wins over env", reply: plainReply, cols: 100, args: []string{"--qr=ascii"}, env: []string{"LEFI_QR=sixel"}, want: ascii},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			out := outputInTerminal(t, c.reply, c.cols, c.args, c.env...)
			for _, marker := range all {
				if got := strings.Contains(out, marker); got != (marker == c.want) {
					t.Errorf("has %q: %v", marker, got)
				}
			}
			if strings.Contains(out, "^[") {
				t.Errorf("the terminal's reply was echoed: %q", out)
			}
		})
	}
}
