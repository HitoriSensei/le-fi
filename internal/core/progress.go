package core

import (
	"io"
	"sync/atomic"
	"time"
)

type XferPhase int32

const (
	PhaseWaiting XferPhase = iota
	PhaseActive
)

// XferResult carries the outcome of a single transfer attempt from the
// HTTP handler back to the main goroutine: how much moved, whether the
// connection failed outright, and whether a CRC-32 trailer was present
// and matched.
type XferResult struct {
	Bytes      int64
	Err        error // non-nil: the connection dropped/errored mid-transfer
	CRCChecked bool  // a checksum trailer was present at all
	CRCOK      bool  // meaningful only if CRCChecked
	Expected   string
	Computed   string

	// Both are for Session.Drain.
	received <-chan struct{} // nil when it's us who receive
	closed   <-chan struct{}
}

type Progress struct {
	Verb        string // "receiving" or "sending", for the status line
	phase       atomic.Int32
	Bytes       atomic.Int64
	WaitStart   time.Time // set once, before the spinner goroutine starts
	xferStartNs atomic.Int64
}

func NewProgress(verb string) *Progress {
	return &Progress{Verb: verb, WaitStart: time.Now()}
}

func (p *Progress) markActive() {
	if p.phase.CompareAndSwap(int32(PhaseWaiting), int32(PhaseActive)) {
		p.xferStartNs.Store(time.Now().UnixNano())
	}
}

func (p *Progress) IsActive() bool {
	return XferPhase(p.phase.Load()) == PhaseActive
}

func (p *Progress) addBytes(n int64) {
	p.Bytes.Add(n)
}

func (p *Progress) XferElapsed() time.Duration {
	start := p.xferStartNs.Load()
	if start == 0 {
		return 0
	}
	return time.Since(time.Unix(0, start))
}

// Reset returns a failed attempt back to "waiting", for send-servers that
// stay up and accept a retry after a dropped connection.
func (p *Progress) Reset() {
	p.Bytes.Store(0)
	p.xferStartNs.Store(0)
	p.WaitStart = time.Now()
	p.phase.Store(int32(PhaseWaiting))
}

// countingReader wraps an io.Reader, adding each chunk read to a progress
// counter and flipping the phase to "active" the moment bytes start
// flowing.
type countingReader struct {
	r io.Reader
	p *Progress
}

func (cr *countingReader) Read(buf []byte) (int, error) {
	n, err := cr.r.Read(buf)
	if n > 0 {
		cr.p.markActive()
		cr.p.addBytes(int64(n))
	}
	return n, err
}

// countingWriter mirrors countingReader for the sending direction.
type countingWriter struct {
	w io.Writer
	p *Progress
}

func (cw *countingWriter) Write(buf []byte) (int, error) {
	n, err := cw.w.Write(buf)
	if n > 0 {
		cw.p.markActive()
		cw.p.addBytes(int64(n))
	}
	return n, err
}

// Phase returns whether bytes are flowing yet.
func (p *Progress) Phase() XferPhase {
	return XferPhase(p.phase.Load())
}

// Reader returns r with everything read from it counted.
func (p *Progress) Reader(r io.Reader) io.Reader {
	return &countingReader{r: r, p: p}
}
