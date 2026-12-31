package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/BourgeoisBear/rasterm"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
	"rsc.io/qr/coding"
)

// ---------------------------------------------------------------------
// The link as a QR code, for a phone on the other side. It's drawn with the
// best method the terminal supports, see detectQRMode.
// ---------------------------------------------------------------------

type qrMode string

const (
	qrAuto  qrMode = "auto"
	qrKitty qrMode = "kitty" // kitty graphics protocol
	qrITerm qrMode = "iterm" // iTerm2 inline images
	qrSixel qrMode = "sixel"
	qrUTF8  qrMode = "utf8"  // half blocks, two modules per character
	qrASCII qrMode = "ascii" // two characters per module
	qrNone  qrMode = "none"
)

var qrModes = []qrMode{qrAuto, qrKitty, qrITerm, qrSixel, qrUTF8, qrASCII, qrNone}

// envQR picks the mode when there's no --qr.
const envQR = "LEFI_QR"

func parseQRMode(s string) (qrMode, error) {
	names := make([]string, len(qrModes))
	for i, m := range qrModes {
		if strings.EqualFold(s, string(m)) {
			return m, nil
		}
		names[i] = string(m)
	}
	return "", fmt.Errorf("unknown QR code mode %q, use one of: %s", s, strings.Join(names, ", "))
}

// extractQRMode pulls `--qr <mode>` and `--qr=<mode>` out of args and
// returns the rest. Without the flag the mode comes from LEFI_QR. The
// password has to be out of args already, as it could look like the flag.
func extractQRMode(args []string) (rest []string, mode qrMode, err error) {
	for i := 0; i < len(args); i++ {
		value, ok := strings.CutPrefix(args[i], "--qr=")
		switch {
		case ok:
		case args[i] == "--qr":
			if i+1 >= len(args) {
				return nil, "", fmt.Errorf("--qr needs a mode after it, e.g. 'le-fi file.txt --qr utf8'")
			}
			i++
			value = args[i]
		default:
			rest = append(rest, args[i])
			continue
		}
		if mode, err = parseQRMode(value); err != nil {
			return nil, "", err
		}
	}
	if mode != "" {
		return rest, mode, nil
	}
	if env := os.Getenv(envQR); env != "" {
		mode, err := parseQRMode(env)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s: %v, ignoring\n", envQR, err)
			return rest, qrAuto, nil
		}
		return rest, mode, nil
	}
	return rest, qrAuto, nil
}

// printQR draws url on ui. In auto mode it prints nothing when ui isn't a
// terminal or the code doesn't fit, as the link itself is there anyway.
func printQR(ui *os.File, url string, mode qrMode) {
	if mode == qrNone {
		return
	}
	code, err := newQRMatrix(url)
	if err != nil {
		return
	}
	if mode == qrAuto {
		if mode = detectQRMode(ui, code); mode == qrNone {
			return
		}
	}
	var out bytes.Buffer
	switch mode {
	case qrKitty:
		err = writeKitty(&out, code)
	case qrITerm:
		err = writeITerm(&out, code)
	case qrSixel:
		err = writeSixel(&out, code, sixelScale(ui, code))
	case qrUTF8:
		writeUTF8(&out, code, useColor(ui))
	case qrASCII:
		writeASCII(&out, code, useColor(ui))
	}
	if err != nil {
		return
	}
	if mode == qrKitty || mode == qrITerm || mode == qrSixel {
		out.WriteByte('\n') // the cursor stays next to the image
	}
	fmt.Fprintln(ui, "The link as a QR code:")
	fmt.Fprintln(ui)
	_, _ = ui.Write(out.Bytes())
	fmt.Fprintln(ui)
}

// qrQuiet is the white margin in modules. The standard says 4, but scanners
// are fine with 2, and it makes the code fit in smaller terminals.
const qrQuiet = 2

// qrMatrix is a QR code with its margin.
type qrMatrix struct {
	code *coding.Code
	size int
}

// newQRMatrix encodes a link at the lowest error correction level. QR codes
// have a denser encoding for uppercase text, and hostnames aren't
// case-sensitive, so uppercasing ours makes the code a size smaller. The
// scheme stays lowercase, as some scanners don't open HTTPS:// links.
func newQRMatrix(url string) (*qrMatrix, error) {
	scheme, host, ok := strings.Cut(strings.TrimSuffix(url, "/"), "://")
	if !ok {
		return nil, fmt.Errorf("%q isn't a link", url)
	}
	parts := []coding.Encoding{coding.String(scheme + "://"), coding.Alpha(strings.ToUpper(host))}
	for version := coding.Version(coding.MinVersion); version <= coding.MaxVersion; version++ {
		bits := 0
		for _, part := range parts {
			if err := part.Check(); err != nil {
				return nil, err
			}
			bits += part.Bits(version)
		}
		if bits > version.DataBytes(coding.L)*8 {
			continue
		}
		plan, err := coding.NewPlan(version, coding.L, 0)
		if err != nil {
			return nil, err
		}
		code, err := plan.Encode(parts...)
		if err != nil {
			return nil, err
		}
		return &qrMatrix{code: code, size: code.Size + 2*qrQuiet}, nil
	}
	return nil, fmt.Errorf("%q is too long for a QR code", url)
}

// black is false everywhere outside the code.
func (m *qrMatrix) black(x, y int) bool {
	return m.code.Black(x-qrQuiet, y-qrQuiet)
}

// rows is how many terminal rows the code takes in the graphics and UTF-8
// modes, where a character cell is about two modules high.
func (m *qrMatrix) rows() int { return (m.size + 1) / 2 }

const (
	// The 256-color black and white, as themes change the first 16 colors
	// and scanners need the contrast.
	ansiBlackOnWhite = "\x1b[38;5;16;48;5;231m"
	ansiWhiteBg      = "\x1b[48;5;231m"
	ansiBlackBg      = "\x1b[48;5;16m"
	ansiReset        = "\x1b[0m"
)

// writeUTF8 draws two modules per character. Without color the characters
// draw the white ones, assuming light text on a dark background.
func writeUTF8(w io.Writer, m *qrMatrix, colored bool) {
	for y := 0; y < m.size; y += 2 {
		var line strings.Builder
		for x := 0; x < m.size; x++ {
			// Below the last row there's only the terminal background.
			top, bottom := m.black(x, y), m.black(x, y+1)
			if !colored {
				top, bottom = !top, y+1 < m.size && !bottom
			}
			switch {
			case top && bottom:
				line.WriteRune('█')
			case top:
				line.WriteRune('▀')
			case bottom:
				line.WriteRune('▄')
			default:
				line.WriteRune(' ')
			}
		}
		if colored {
			fmt.Fprintf(w, "%s%s%s\n", ansiBlackOnWhite, line.String(), ansiReset)
		} else {
			fmt.Fprintln(w, line.String())
		}
	}
}

// writeASCII draws a module as two spaces with a background color, or as
// "##" for the white ones without color.
func writeASCII(w io.Writer, m *qrMatrix, colored bool) {
	for y := 0; y < m.size; y++ {
		last := ""
		for x := 0; x < m.size; x++ {
			switch black := m.black(x, y); {
			case colored:
				bg := ansiWhiteBg
				if black {
					bg = ansiBlackBg
				}
				if bg != last {
					fmt.Fprint(w, bg)
					last = bg
				}
				fmt.Fprint(w, "  ")
			case black:
				fmt.Fprint(w, "  ")
			default:
				fmt.Fprint(w, "##")
			}
		}
		if colored {
			fmt.Fprint(w, ansiReset)
		}
		fmt.Fprintln(w)
	}
}

// image draws the code with scale pixels per module.
func (m *qrMatrix) image(scale int) *image.Paletted {
	img := image.NewPaletted(image.Rect(0, 0, m.size*scale, m.size*scale), color.Palette{color.White, color.Black})
	for y := range m.size * scale {
		for x := range m.size * scale {
			if m.black(x/scale, y/scale) {
				img.SetColorIndex(x, y, 1)
			}
		}
	}
	return img
}

const (
	// The terminal scales kitty and iTerm2 images to the number of rows we
	// ask for, so this only has to be sharp enough.
	imageScale = 10

	sixelMinScale = 4
)

func writeKitty(w io.Writer, m *qrMatrix) error {
	return rasterm.KittyWriteImage(w, m.image(imageScale), rasterm.KittyImgOpts{DstRows: uint32(m.rows())})
}

func writeITerm(w io.Writer, m *qrMatrix) error {
	opts := rasterm.ItermImgOpts{Height: strconv.Itoa(m.rows()), DisplayInline: true}
	return rasterm.ItermWriteImageWithOptions(w, m.image(imageScale), opts)
}

func writeSixel(w io.Writer, m *qrMatrix, scale int) error {
	return rasterm.SixelWriteImage(w, m.image(scale))
}

// sixelScale returns the pixels per module that make the code as big as in
// the other modes. Sixels aren't scaled by the terminal.
func sixelScale(ui *os.File, m *qrMatrix) int {
	ws, err := unix.IoctlGetWinsize(int(ui.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Row == 0 || ws.Ypixel == 0 {
		return sixelMinScale
	}
	cell := int(ws.Ypixel) / int(ws.Row)
	return max(sixelMinScale, cell*m.rows()/m.size)
}

func useColor(ui *os.File) bool {
	return term.IsTerminal(int(ui.Fd())) && os.Getenv("TERM") != "dumb"
}
