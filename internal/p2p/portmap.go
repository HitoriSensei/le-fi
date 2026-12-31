package p2p

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/huin/goupnp/dcps/internetgateway2"
	"github.com/jackpal/gateway"
	natpmp "github.com/jackpal/go-nat-pmp"
)

// portMapper asks the router to forward ports to us, over UPnP or NAT-PMP.
// It makes a direct connection possible even when the other device is behind
// a NAT that STUN isn't enough for, which is common on mobile networks.
type portMapper struct {
	found  chan struct{} // closed when the search is over
	router router        // nil when there's none

	mu     sync.Mutex
	ports  []uint16
	closed bool
}

type router interface {
	externalIP() (string, error)
	// forward returns the external port, which can differ from port.
	forward(ip string, port uint16) (uint16, error)
	remove(port uint16)
}

// mappingLifetime only limits how long a connection can take to start, the
// router keeps forwarding for as long as data flows.
const mappingLifetime = time.Hour

func newPortMapper() *portMapper {
	m := &portMapper{found: make(chan struct{})}
	go func() {
		defer close(m.found)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		m.router = findRouter(ctx)
	}()
	return m
}

func findRouter(ctx context.Context) router {
	found := make(chan router, 2)
	go func() { found <- findNATPMP() }()
	go func() { found <- findUPnP(ctx) }()
	for range 2 {
		select {
		case r := <-found:
			if r != nil {
				return r
			}
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}

// addTo adds the forwarded addresses to a description. It doesn't wait for
// the search, as that takes seconds when there's no such router.
func (m *portMapper) addTo(ctx context.Context, sdp string) string {
	select {
	case <-m.found:
	default:
		return sdp
	}
	if m.router == nil {
		return sdp
	}
	result := make(chan string, 1)
	go func() { result <- m.forwardAll(sdp) }()
	select {
	case sdp = <-result:
	case <-time.After(gatherTimeout):
	case <-ctx.Done():
	}
	return sdp
}

func (m *portMapper) forwardAll(sdp string) string {
	external, err := m.router.externalIP()
	if err != nil || !isPublic(external) {
		return sdp // there's another NAT behind the router
	}
	local := localIP()
	var out []string
	for _, line := range strings.Split(sdp, "\r\n") {
		out = append(out, line)
		// a=candidate:<foundation> <component> udp <priority> <ip> <port> typ host
		f := strings.Fields(line)
		if !strings.HasPrefix(line, "a=candidate:") || len(f) < 8 || f[1] != "1" || !strings.EqualFold(f[2], "udp") || f[4] != local || f[7] != "host" {
			continue
		}
		var port uint16
		if _, err := fmt.Sscan(f[5], &port); err != nil {
			continue
		}
		externalPort, err := m.router.forward(local, port)
		if err != nil {
			continue
		}
		if !m.keep(port) {
			break
		}
		out = append(out, fmt.Sprintf("a=candidate:lefi 1 udp 1694498815 %s %d typ srflx raddr %s rport %d", external, externalPort, local, port))
	}
	return strings.Join(out, "\r\n")
}

// keep remembers a forwarded port, or removes it when we're closed already.
func (m *portMapper) keep(port uint16) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		m.router.remove(port)
		return false
	}
	m.ports = append(m.ports, port)
	return true
}

// close stops forwarding. A router that doesn't reply in time drops the
// ports after mappingLifetime.
func (m *portMapper) close() {
	m.mu.Lock()
	ports := m.ports
	m.ports, m.closed = nil, true
	m.mu.Unlock()
	if len(ports) == 0 {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, port := range ports {
			m.router.remove(port)
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
	}
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func isPublic(ip string) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a)
}

// localIP returns the address used for the internet. Nothing is sent.
func localIP() string {
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

type natPMP struct{ client *natpmp.Client }

func findNATPMP() router {
	ip, err := gateway.DiscoverGateway()
	if err != nil {
		return nil
	}
	client := natpmp.NewClientWithTimeout(ip, 2*time.Second)
	if _, err := client.GetExternalAddress(); err != nil {
		return nil
	}
	return natPMP{client}
}

func (n natPMP) externalIP() (string, error) {
	r, err := n.client.GetExternalAddress()
	if err != nil {
		return "", err
	}
	return net.IP(r.ExternalIPAddress[:]).String(), nil
}

func (n natPMP) forward(_ string, port uint16) (uint16, error) {
	r, err := n.client.AddPortMapping("udp", int(port), int(port), int(mappingLifetime.Seconds()))
	if err != nil {
		return 0, err
	}
	return r.MappedExternalPort, nil
}

func (n natPMP) remove(port uint16) { _, _ = n.client.AddPortMapping("udp", int(port), 0, 0) }

type upnpClient interface {
	GetExternalIPAddress() (string, error)
	AddPortMapping(host string, externalPort uint16, protocol string, internalPort uint16, internalClient string, enabled bool, description string, lease uint32) error
	DeletePortMapping(host string, externalPort uint16, protocol string) error
}

type upnp struct{ upnpClient }

func findUPnP(ctx context.Context) router {
	found := make(chan router, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if clients, _, err := internetgateway2.NewWANIPConnection1ClientsCtx(ctx); err == nil && len(clients) > 0 {
			found <- upnp{clients[0]}
		}
	}()
	go func() {
		defer wg.Done()
		if clients, _, err := internetgateway2.NewWANIPConnection2ClientsCtx(ctx); err == nil && len(clients) > 0 {
			found <- upnp{clients[0]}
		}
	}()
	go func() {
		wg.Wait()
		close(found)
	}()
	return <-found
}

func (u upnp) externalIP() (string, error) { return u.GetExternalIPAddress() }

func (u upnp) forward(ip string, port uint16) (uint16, error) {
	err := u.AddPortMapping("", port, "UDP", port, ip, true, "le-fi", uint32(mappingLifetime.Seconds()))
	return port, err
}

func (u upnp) remove(port uint16) { _ = u.DeletePortMapping("", port, "UDP") }
