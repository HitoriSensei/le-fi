package core

import (
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
)

// filenameHeader carries the percent-encoded name of a pushed file. It's
// optional, curl doesn't send it.
const filenameHeader = "X-Le-Fi-Filename"

// uploadFilename returns the name the sender gave, or "" if there's none.
func uploadFilename(r *http.Request) string {
	name, err := url.PathUnescape(r.Header.Get(filenameHeader))
	if err != nil {
		return ""
	}
	return name
}

// identityHeader says who the file goes to, percent-encoded. The upload page
// shows it.
const identityHeader = "X-Le-Fi-Identity"

// NewReceiveHandler returns the handler that takes a single upload, and the
// channel its result is reported on. identity is shown on the upload page,
// unless high privacy is on. open
// gets the name from the sender (unchecked, "" if none was given) and
// returns where to write the file.
func NewReceiveHandler(identity string, open func(name string) (io.Writer, error), password string, prog *Progress) (http.Handler, <-chan XferResult) {
	var receivedOnce atomic.Bool
	guard := &passwordGuard{password: password}
	if HighPrivacy() {
		identity = ""
	}
	done := make(chan XferResult, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Le-Fi-Role", "receiver")

		// Before receivedOnce is touched: a failed login must leave the
		// receive exactly as it was.
		if !guard.check(w, r) {
			return
		}

		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			w.Header().Set(identityHeader, url.PathEscape(identity))
			_, _ = io.WriteString(w, "this end is waiting for a file, open the link in a browser or send one with PUT\n")
			return
		}

		if r.Method != http.MethodPut && r.Method != http.MethodPost {
			http.Error(w, "use PUT or POST\n", http.StatusMethodNotAllowed)
			return
		}
		if !receivedOnce.CompareAndSwap(false, true) {
			http.Error(w, "already received a file, refusing further uploads\n", http.StatusConflict)
			return
		}
		prog.markActive()

		dst, err := open(uploadFilename(r))
		if err != nil {
			http.Error(w, "error\n", http.StatusInternalServerError)
			done <- XferResult{Err: err}
			return
		}

		crc := crc32.NewIEEE()
		teed := io.TeeReader(r.Body, crc)            // feeds crc as bytes are read
		counted := &countingReader{r: teed, p: prog} // updates live progress
		n, err := io.Copy(dst, counted)
		if err != nil {
			http.Error(w, "error\n", http.StatusInternalServerError)
			done <- XferResult{Bytes: n, Err: err}
			return
		}

		// r.Trailer is only populated once the body has been fully
		// consumed - which io.Copy just did above. A missing trailer
		// means the sender was curl/wget/a browser, not this utility, so
		// no checksum was ever offered and none can be verified.
		expected := r.Trailer.Get(crc32TrailerHeader)
		computed := fmt.Sprintf("%08x", crc.Sum32())

		if expected != "" && !strings.EqualFold(expected, computed) {
			http.Error(w, fmt.Sprintf("checksum mismatch: expected %s, got %s\n", expected, computed), http.StatusUnprocessableEntity)
			done <- XferResult{Bytes: n, CRCChecked: true, CRCOK: false, Expected: expected, Computed: computed, closed: connClosed(r)}
			return
		}

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
		done <- XferResult{Bytes: n, CRCChecked: expected != "", CRCOK: true, Expected: expected, Computed: computed, closed: connClosed(r)}
	})

	return mux, done
}
