package mobile

import (
	"context"
	"encoding/binary"
	"io"
	"net"
)

// DNS sends a raw DNS query and returns the raw answer.
type DNS interface {
	Query(packet []byte) ([]byte, error)
}

// SetDNS sets what answers the lookups Go does itself. On Android these are
// the ones other than for a host's addresses, such as the SRV ones that
// cloudflared finds Cloudflare's servers with. Go would send them to the
// servers from /etc/resolv.conf, which Android doesn't have.
func SetDNS(dns DNS) {
	net.DefaultResolver = &net.Resolver{
		Dial: func(context.Context, string, string) (net.Conn, error) {
			// Go talks DNS over TCP to anything that isn't a UDP socket.
			client, server := net.Pipe()
			go serveDNS(server, dns)
			return client, nil
		},
	}
}

// serveDNS answers DNS over TCP queries, which have their length in front.
func serveDNS(conn net.Conn, dns DNS) {
	defer conn.Close()
	for {
		var length [2]byte
		if _, err := io.ReadFull(conn, length[:]); err != nil {
			return
		}
		query := make([]byte, binary.BigEndian.Uint16(length[:]))
		if _, err := io.ReadFull(conn, query); err != nil {
			return
		}
		answer, err := dns.Query(query)
		if err != nil || len(answer) > 0xffff {
			return
		}
		if _, err := conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(answer))), answer...)); err != nil {
			return
		}
	}
}
