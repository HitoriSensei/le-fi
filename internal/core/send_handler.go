package core

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
)

// SourceProvider opens a fresh, from-the-start reader over whatever's
// being sent. Called once per GET attempt when retry is enabled, so a
// failed attempt can be retried without needing to rewind a non-seekable
// source. When retry is disabled (piped stdin), it's only ever called
// once - see NewSendHandler's "retry" parameter.
type SourceProvider func() (io.ReadCloser, error)

// NewSendHandler returns the handler that serves the source to whoever
// GETs it, and the channel each attempt's result is reported on. A failed
// login isn't an attempt.
//
// With retry off only one request ever gets to read the source: two
// concurrent GETs would race to read the same pipe and corrupt both
// transfers.
func NewSendHandler(filename string, size int64, provider SourceProvider, retry bool, password string, prog *Progress) (http.Handler, <-chan XferResult) {
	done := make(chan XferResult, 1)
	var attempted atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Le-Fi-Role", "sender")

		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			http.Error(w, "this end is offering to SEND a file, not receive one\n", http.StatusNotAcceptable)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "use GET\n", http.StatusMethodNotAllowed)
			return
		}
		// Before anything below touches the transfer state: a failed
		// login must leave the send exactly as it was.
		if !checkBasicAuth(w, r, password) {
			return
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		if size >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		}

		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}

		if !retry && !attempted.CompareAndSwap(false, true) {
			// Piped stdin, already consumed (or being consumed) by a
			// previous request - nothing left to serve a second time.
			http.Error(w, "already sent (or failed) and this source can't be retried\n", http.StatusConflict)
			return
		}

		src, err := provider()
		if err != nil {
			http.Error(w, "error opening source\n", http.StatusInternalServerError)
			return
		}
		defer src.Close()

		prog.markActive()
		counted := &countingWriter{w: w, p: prog}
		n, err := io.Copy(counted, src)
		done <- XferResult{Bytes: n, Err: err}
	})

	return mux, done
}
