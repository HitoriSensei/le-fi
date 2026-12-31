package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	hostnameTimeout = 20 * time.Second
	tcpTimeout      = time.Minute
)

// Finding Cloudflare's servers counts too, and takes a while if the
// network's DNS doesn't answer.
var udpTimeout = 25 * time.Second

var errConnectTimeout = errors.New("couldn't connect to Cloudflare in time")

var (
	tunnelHostnameRe  = regexp.MustCompile(`https://([a-z0-9-]+\.trycloudflare\.com)`)
	tunnelConnectedRe = regexp.MustCompile(`(Registered tunnel connection)`)
)

// tunnelLog is cloudflared's logfile, the only place it tells the hostname
// and the state of the connection.
type tunnelLog struct{ *os.File }

var (
	// cloudflared opens its logfile once per process and writes the logs of
	// all later tunnels there too, whatever --logfile says.
	processLog *tunnelLog
	// previousTunnel is closed when the last started tunnel is down.
	previousTunnel <-chan struct{}
)

// newTunnelLog returns an empty log for the next tunnel. It waits until the
// previous one is down, since they'd share the log.
func newTunnelLog(ctx context.Context) (*tunnelLog, error) {
	if previousTunnel != nil {
		select {
		case <-previousTunnel:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if processLog == nil {
		f, err := os.CreateTemp("", "le-fi-*.log")
		if err != nil {
			return nil, fmt.Errorf("creating temp logfile: %w", err)
		}
		processLog = &tunnelLog{f}
		return processLog, nil
	}
	if err := processLog.Truncate(0); err != nil {
		return nil, fmt.Errorf("clearing temp logfile: %w", err)
	}
	return processLog, nil
}

// read doesn't open the file by name, as it's deleted after the first tunnel.
func (l *tunnelLog) read() string {
	info, err := l.Stat()
	if err != nil {
		return ""
	}
	data, _ := io.ReadAll(io.NewSectionReader(l, 0, info.Size()))
	return string(data)
}

// waitFor returns the first group of re once it shows up in the log.
func (l *tunnelLog) waitFor(ctx context.Context, re *regexp.Regexp, tunnelErrC <-chan error, timeout time.Duration) (string, error) {
	deadline := time.After(timeout)
	for {
		if m := re.FindStringSubmatch(l.read()); m != nil {
			return m[1], nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case err := <-tunnelErrC:
			if err == nil {
				err = errors.New("no error given")
			}
			return "", fmt.Errorf("cloudflared tunnel exited early: %w", err)
		case <-deadline:
			if reason := l.lastError(); reason != "" {
				return "", fmt.Errorf("%w: %s", errConnectTimeout, reason)
			}
			return "", errConnectTimeout
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (l *tunnelLog) lastError() string {
	last := ""
	for _, line := range strings.Split(l.read(), "\n") {
		var entry struct{ Error, Message string }
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Error != "" {
			last = entry.Message + ": " + entry.Error
		}
	}
	return last
}

// hostnameState is what DNS says about a hostname.
type hostnameState int

const (
	hostnameUnknown hostnameState = iota // couldn't ask
	hostnameMissing
	hostnameExists
)

// lookupHostname checks if the hostname exists. It asks Cloudflare's
// nameservers directly, since any resolver on the way would cache a "not
// found", and Google's over HTTPS on networks that don't let us.
var lookupHostname = func(ctx context.Context, hostname string) hostnameState {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if nameservers, err := net.DefaultResolver.LookupNS(ctx, "trycloudflare.com."); err == nil && len(nameservers) > 0 {
		server := net.JoinHostPort(strings.TrimSuffix(nameservers[0].Host, "."), "53")
		direct, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if state := lookupAt(direct, server, hostname); state != hostnameUnknown {
			return state
		}
	}
	return lookupOverHTTPS(ctx, "https://dns.google/resolve", hostname)
}

func lookupAt(ctx context.Context, server, hostname string) hostnameState {
	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, server)
		},
	}
	_, err := resolver.LookupHost(ctx, hostname+".")
	var dnsErr *net.DNSError
	switch {
	case err == nil:
		return hostnameExists
	case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
		return hostnameMissing
	}
	return hostnameUnknown
}

func lookupOverHTTPS(ctx context.Context, endpoint, hostname string) hostnameState {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?type=A&name="+url.QueryEscape(hostname), nil)
	if err != nil {
		return hostnameUnknown
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return hostnameUnknown
	}
	defer resp.Body.Close()
	var result struct {
		Status *int
		Answer []struct{}
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&result) != nil || result.Status == nil {
		return hostnameUnknown
	}
	switch {
	case *result.Status == 0 && len(result.Answer) > 0:
		return hostnameExists
	case *result.Status == 0 || *result.Status == 3: // 3 is "not found"
		return hostnameMissing
	}
	return hostnameUnknown
}

// maxUnknown is how many lookups in a row can fail before we stop waiting
// and show the link without knowing if it works.
const maxUnknown = 5

var dnsPollInterval = 2 * time.Second

// waitForDNS waits until the hostname exists. Cloudflare sometimes adds it
// many minutes after the tunnel connects. waiting is called once if it isn't
// there yet.
func waitForDNS(ctx context.Context, hostname string, lost <-chan error, waiting func()) error {
	unknown := 0
	for {
		switch lookupHostname(ctx, hostname) {
		case hostnameExists:
			return nil
		case hostnameMissing:
			unknown = 0
			if waiting != nil {
				waiting()
				waiting = nil
			}
		case hostnameUnknown:
			if unknown++; unknown >= maxUnknown {
				return ctx.Err()
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-lost:
			return fmt.Errorf("tunnel closed: %v", err)
		case <-time.After(dnsPollInterval):
		}
	}
}
