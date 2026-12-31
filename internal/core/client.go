package core

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"le-fi/internal/wire"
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

// StatusError is an HTTP error the other end replied with.
type StatusError struct {
	Code int
	Body string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("HTTP %d\n%s", e.Code, e.Body)
}

// Probe asks the other end what it does with a HEAD request, which never
// starts a transfer. role is "" when it isn't a le-fi that answered.
func (p *Peer) Probe(ctx context.Context, password string) (role string, unauthorized bool, err error) {
	req, err := newRequest(ctx, http.MethodHead, p.url, password, nil)
	if err != nil {
		return "", false, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return "", false, err
	}
	resp.Body.Close()
	p.private = resp.Header.Get(wire.PrivacyHeader) != ""
	return resp.Header.Get(roleHeader), resp.StatusCode == http.StatusUnauthorized, nil
}

// Pull starts downloading from a remote send-server. The caller reads and
// closes the response body.
func (p *Peer) Pull(ctx context.Context, password string) (*http.Response, error) {
	req, err := newRequest(ctx, http.MethodGet, p.url, password, nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.client.Do(req)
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

// Confirm tells the sender that all of the file from Pull has arrived. The
// sender waits for it before it quits.
func (p *Peer) Confirm(ctx context.Context, resp *http.Response) {
	id := resp.Header.Get(wire.TransferHeader)
	if id == "" || p.conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := newRequest(ctx, http.MethodPost, strings.TrimSuffix(p.url, "/")+wire.ReceivedPath, "", strings.NewReader(id))
	if err != nil {
		return
	}
	if resp, err := p.client.Do(req); err == nil {
		resp.Body.Close()
	}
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
func (p *Peer) Push(ctx context.Context, password, name string, body io.Reader) error {
	crcBody := &crcTeeReader{
		r:   body,
		crc: crc32.NewIEEE(),
	}
	req, err := newRequest(ctx, http.MethodPut, p.url, password, crcBody)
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

	resp, err := p.client.Do(req)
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
	authorize(req, password)
	return req, nil
}

func authorize(req *http.Request, password string) {
	if password != "" {
		req.SetBasicAuth(BasicAuthUser, password)
	}
}

func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1000))
	return &StatusError{Code: resp.StatusCode, Body: wire.Printable(string(body))}
}
