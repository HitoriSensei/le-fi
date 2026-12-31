package mobile

import (
	"errors"
	"net"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

type fakeDNS struct{ err error }

func (f fakeDNS) Query(packet []byte) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	var m dnsmessage.Message
	if err := m.Unpack(packet); err != nil {
		return nil, err
	}
	m.Response, m.RecursionAvailable = true, true
	m.Additionals = nil
	m.Answers = []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Type: dnsmessage.TypeSRV, Class: dnsmessage.ClassINET},
		Body:   &dnsmessage.SRVResource{Port: 7844, Target: dnsmessage.MustNewName("region1.example.com.")},
	}}
	return m.Pack()
}

func TestDNS(t *testing.T) {
	old := net.DefaultResolver
	defer func() { net.DefaultResolver = old }()

	SetDNS(fakeDNS{})
	_, addrs, err := net.LookupSRV("v2-origintunneld", "tcp", "argotunnel.com")
	if err != nil || len(addrs) != 1 || addrs[0].Port != 7844 || addrs[0].Target != "region1.example.com." {
		t.Errorf("got %v, err %v", addrs, err)
	}

	SetDNS(fakeDNS{errors.New("no network")})
	if _, _, err := net.LookupSRV("v2-origintunneld", "tcp", "argotunnel.com"); err == nil {
		t.Error("a failed query gave no error")
	}
}
