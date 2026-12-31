package core

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"mime"
	"net/http"
	"net/url"
)

// Values of the X-Le-Fi-Role header, which both ends set so that the other
// side can tell when it got the direction backwards.
const (
	roleHeader   = "X-Le-Fi-Role"
	RoleSender   = "sender"
	RoleReceiver = "receiver"
)

// ErrWrongDirection is returned when both ends want to send, or both want
// to receive.
var ErrWrongDirection = errors.New("the other end is going the same direction")

// StatusError is an HTTP error the other end (or Cloudflare) replied with.
type StatusError struct {
	Code int
	Body string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("HTTP %d\n%s", e.Code, e.Body)
}

// Probe asks the other end what it does with a HEAD request, which never
// starts a transfer. role is "" when it isn't a le-fi that answered.
func Probe(ctx context.Context, url, password string) (role string, unauthorized bool, err error) {
	req, err := newRequest(ctx, http.MethodHead, url, password, nil)
	if err != nil {
		return "", false, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false, err
	}
	resp.Body.Close()
	return resp.Header.Get(roleHeader), resp.StatusCode == http.StatusUnauthorized, nil
}

// Pull starts downloading from a remote send-server. The caller reads and
// closes the response body.
func Pull(ctx context.Context, url, password string) (*http.Response, error) {
	req, err := newRequest(ctx, http.MethodGet, url, password, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.Header.Get(roleHeader) == RoleReceiver {
		resp.Body.Close()
		return nil, ErrWrongDirection
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		return nil, statusError(resp)
	}
	return resp, nil
}

// ResponseFilename returns the name a send-server gave its file, or "".
func ResponseFilename(resp *http.Response) string {
	_, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	if err != nil {
		return ""
	}
	return params["filename"]
}

// Push uploads body to a remote receive-server. name is "" when the file
// has none (piped stdin).
func Push(ctx context.Context, target, password, name string, body io.Reader) error {
	crcBody := &crcTeeReader{
		r:   body,
		crc: crc32.NewIEEE(),
	}
	req, err := newRequest(ctx, http.MethodPut, target, password, crcBody)
	if err != nil {
		return err
	}
	crcBody.onEOF = func(sum uint32) {
		req.Trailer.Set(crc32TrailerHeader, fmt.Sprintf("%08x", sum))
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if name != "" {
		req.Header.Set(filenameHeader, url.PathEscape(name))
	}
	req.Trailer = http.Header{crc32TrailerHeader: nil}

	// Force HTTP/1.1: the request carries a trailer (the CRC-32 checksum,
	// only known once the body's fully read), and some TLS-inspecting
	// corporate proxies/VPN clients mishandle the HTTP/2 trailer HEADERS
	// frame that comes after the DATA frames, killing the connection with
	// an immediate GOAWAY(PROTOCOL_ERROR) before any real response - seen
	// in the wild on macOS behind such a proxy. HTTP/2 buys nothing here
	// (a single PUT, no multiplexing), so just avoid the whole class of
	// bugs: chunked-encoding trailers over HTTP/1.1 are much more widely
	// supported by middleboxes.
	client := &http.Client{
		Timeout: 0,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{NextProtos: []string{"http/1.1"}},
			TLSNextProto:    map[string]func(string, *tls.Conn) http.RoundTripper{},
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotAcceptable || resp.Header.Get(roleHeader) == RoleSender {
		return ErrWrongDirection
	}
	if resp.StatusCode >= 300 {
		return statusError(resp)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func newRequest(ctx context.Context, method, url, password string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	if password != "" {
		req.SetBasicAuth(BasicAuthUser, password)
	}
	return req, nil
}

func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(resp.Body)
	return &StatusError{Code: resp.StatusCode, Body: string(body)}
}
