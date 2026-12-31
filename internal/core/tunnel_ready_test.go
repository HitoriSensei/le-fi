package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func fakeLookups(t *testing.T, states ...hostnameState) {
	oldLookup, oldInterval := lookupHostname, dnsPollInterval
	t.Cleanup(func() { lookupHostname, dnsPollInterval = oldLookup, oldInterval })
	dnsPollInterval = time.Millisecond
	lookupHostname = func(context.Context, string) hostnameState {
		state := states[0]
		if len(states) > 1 {
			states = states[1:]
		}
		return state
	}
}

func TestWaitForDNS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for name, tc := range map[string]struct {
		states  []hostnameState
		waiting int
	}{
		"there already": {[]hostnameState{hostnameExists}, 0},
		"late":          {[]hostnameState{hostnameMissing, hostnameUnknown, hostnameMissing, hostnameExists}, 1},
		"can't ask":     {[]hostnameState{hostnameUnknown}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			fakeLookups(t, tc.states...)
			waiting := 0
			if err := waitForDNS(ctx, "a", nil, func() { waiting++ }); err != nil {
				t.Error(err)
			}
			if waiting != tc.waiting {
				t.Errorf("waiting called %d times, want %d", waiting, tc.waiting)
			}
		})
	}
}

func TestWaitForDNSEnds(t *testing.T) {
	fakeLookups(t, hostnameMissing)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := waitForDNS(ctx, "a", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	lost := make(chan error, 1)
	lost <- errors.New("gone")
	if err := waitForDNS(context.Background(), "a", lost, nil); err == nil {
		t.Error("no error for a closed tunnel")
	}
}

func TestLookupAt(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			var m dnsmessage.Message
			if m.Unpack(buf[:n]) != nil {
				continue
			}
			m.Response, m.Authoritative, m.Additionals = true, true, nil
			switch {
			case m.Questions[0].Name.String() != "there.trycloudflare.com.":
				m.RCode = dnsmessage.RCodeNameError
			case m.Questions[0].Type == dnsmessage.TypeA:
				m.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Class: dnsmessage.ClassINET},
					Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 1}},
				}}
			}
			packed, _ := m.Pack()
			_, _ = conn.WriteTo(packed, from)
		}
	}()
	addr := conn.LocalAddr().String()
	if got := lookupAt(context.Background(), addr, "there.trycloudflare.com"); got != hostnameExists {
		t.Errorf("existing: %v", got)
	}
	if got := lookupAt(context.Background(), addr, "missing.trycloudflare.com"); got != hostnameMissing {
		t.Errorf("missing: %v", got)
	}
}

func TestLookupOverHTTPS(t *testing.T) {
	for body, want := range map[string]hostnameState{
		`{"Status":0,"Answer":[{"data":"192.0.2.1"}]}`: hostnameExists,
		`{"Status":3}`:       hostnameMissing,
		`{"Status":2}`:       hostnameUnknown,
		`<html>login</html>`: hostnameUnknown,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
		if got := lookupOverHTTPS(context.Background(), srv.URL, "a.trycloudflare.com"); got != want {
			t.Errorf("%s: %v, want %v", body, got, want)
		}
		srv.Close()
	}
}
