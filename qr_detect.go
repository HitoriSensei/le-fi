package main

import (
	"bytes"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// detectQRMode returns the best mode the terminal supports and the code
// fits in, or qrNone.
func detectQRMode(ui *os.File, m *qrMatrix) qrMode {
	fd := int(ui.Fd())
	if !term.IsTerminal(fd) {
		return qrNone
	}
	cols, rows, err := term.GetSize(fd)
	if err != nil || cols == 0 || rows == 0 {
		cols, rows = 80, 24
	}
	// It can't be scanned when a part has scrolled away. The heading, the
	// status line and the empty lines around the code take space too.
	const otherRows = 4
	fitsHalf := cols >= m.size && rows >= m.rows()+otherRows
	fitsFull := cols >= 2*m.size && rows >= m.size+otherRows

	if fitsHalf {
		if mode := graphicsMode(os.Getenv, queryTerminal); mode != qrNone {
			return mode
		}
		if utf8Locale(os.Getenv) {
			return qrUTF8
		}
	}
	if fitsFull {
		return qrASCII
	}
	return qrNone
}

// graphicsMode returns the graphics mode the terminal supports, or qrNone.
func graphicsMode(getenv func(string) string, query func() []byte) qrMode {
	switch getenv("TERM") {
	case "", "dumb", "linux":
		return qrNone
	}
	// Inside tmux and screen it's them who has to pass images on, and these
	// variables are about the terminal around them.
	inMultiplexer := getenv("TMUX") != "" || getenv("STY") != ""
	program := getenv("TERM_PROGRAM")
	if program == "Apple_Terminal" && !inMultiplexer {
		// It has no graphics, and shows the kitty query as text.
		return qrNone
	}
	if !inMultiplexer && (program == "iTerm.app" || program == "WezTerm" || getenv("LC_TERMINAL") == "iTerm2") {
		return qrITerm
	}
	return parseQueryReply(query())
}

// utf8Locale follows the order in which the C library reads the locale.
func utf8Locale(getenv func(string) string) bool {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := strings.ToLower(getenv(name)); v != "" {
			return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
		}
	}
	return false
}

const (
	// Asks whether kitty graphics work, without showing anything.
	kittyQuery = "\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\"
	// Asks for the terminal's attributes. Everything answers this one, so
	// its reply also tells that there's no kitty reply coming.
	attributesQuery = "\x1b[c"

	queryTimeout = time.Second
)

var attributesReply = regexp.MustCompile(`\x1b\[\?([0-9;]*)c`)

func parseQueryReply(reply []byte) qrMode {
	if bytes.Contains(reply, []byte("\x1b_Gi=31;OK")) {
		return qrKitty
	}
	if m := attributesReply.FindSubmatch(reply); m != nil {
		for i, attribute := range strings.Split(string(m[1]), ";") {
			// The first one is the terminal's class, 4 further on is sixel.
			if i > 0 && attribute == "4" {
				return qrSixel
			}
		}
	}
	return qrNone
}

// queryTerminal sends both queries and returns what came back, nil when
// there's nobody to ask. It uses /dev/tty as stdin can be the file.
func queryTerminal() []byte {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil
	}
	defer tty.Close()
	fd := int(tty.Fd())

	// Changing the terminal mode from the background would stop us.
	if foreground, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP); err != nil || foreground != unix.Getpgrp() {
		return nil
	}
	// Replies come as if they were typed, so without raw mode they'd be
	// echoed and wait for Enter.
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil
	}
	defer term.Restore(fd, state)
	if _, err := tty.WriteString(kittyQuery + attributesQuery); err != nil {
		return nil
	}

	var reply []byte
	buf := make([]byte, 256)
	for deadline := time.Now().Add(queryTimeout); !attributesReply.Match(reply); {
		left := time.Until(deadline)
		if left <= 0 || !waitReadable(fd, left) {
			break
		}
		n, err := unix.Read(fd, buf)
		if err != nil || n == 0 {
			break
		}
		reply = append(reply, buf[:n]...)
	}
	return reply
}

// waitReadable uses select, as poll doesn't work with terminals on macOS.
func waitReadable(fd int, timeout time.Duration) bool {
	for deadline := time.Now().Add(timeout); ; {
		var set unix.FdSet
		set.Set(fd)
		tv := unix.NsecToTimeval(max(0, time.Until(deadline).Nanoseconds()))
		n, err := unix.Select(fd+1, &set, nil, nil, &tv)
		if err != unix.EINTR {
			return err == nil && n > 0
		}
	}
}
