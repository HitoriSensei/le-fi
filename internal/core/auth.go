package core

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// ---------------------------------------------------------------------
// Optional password protection for the sending side (`-p <password>`).
//
// The sender answers every GET/HEAD with an HTTP basic auth challenge
// until the right password comes in. Any username is accepted - only the
// password is checked - so a browser's login prompt, `curl -u`, `wget
// --user` and another le-fi all work the same way.
//
// A wrong (or missing) password is just a 401 for that one request: it
// never counts as a transfer attempt and never ends the send, so the
// other side can keep trying for as long as the sender stays up.
// ---------------------------------------------------------------------

// basicAuthRealm is shown by browsers in their login prompt.
const basicAuthRealm = "le-fi"

// BasicAuthUser is the username le-fi itself sends, and the one shown in
// the curl/wget hints. The server accepts any username.
const BasicAuthUser = "le-fi"

// passwordMatches compares in constant time. Both sides are hashed first
// so the comparison doesn't leak the password's length either.
func passwordMatches(got, want string) bool {
	g := sha256.Sum256([]byte(got))
	w := sha256.Sum256([]byte(want))
	return subtle.ConstantTimeCompare(g[:], w[:]) == 1
}

// passwordGuard checks passwords one at a time and waits after a wrong one,
// so that trying them all takes forever.
type passwordGuard struct {
	password string
	mu       sync.Mutex
}

const wrongPasswordDelay = 500 * time.Millisecond

// check returns true when no password is configured, or when the
// request carries basic auth with the right password (any username).
// Otherwise it writes a 401 challenge and returns false. The caller must
// return straight away without touching any transfer state, so a failed
// attempt never affects the send.
func (g *passwordGuard) check(w http.ResponseWriter, r *http.Request) bool {
	if g.password == "" {
		return true
	}
	if _, got, ok := r.BasicAuth(); ok {
		g.mu.Lock()
		defer g.mu.Unlock()
		if passwordMatches(got, g.password) {
			return true
		}
		time.Sleep(wrongPasswordDelay)
	}
	w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Basic realm=%q, charset="UTF-8"`, basicAuthRealm))
	http.Error(w, "this file is password-protected\n", http.StatusUnauthorized)
	return false
}
