package tundns

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func query(t *testing.T, s *Server, host string, kind uint16) *dns.Msg {
	t.Helper()
	var q, reply dns.Msg
	q.SetQuestion(dns.Fqdn(host), kind)
	wire, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	answer, err := s.answer(t.Context(), wire)
	if err != nil {
		t.Fatal(err)
	}
	if err := reply.Unpack(answer); err != nil || reply.Id != q.Id {
		t.Fatalf("invalid DNS response: %v", err)
	}
	return &reply
}

func TestFakeMappingAndRestart(t *testing.T) {
	dir := t.TempDir()
	s := New("fake-ip", nil)
	if err := s.LoadLeases(dir); err != nil {
		t.Fatal(err)
	}
	reply := query(t, s, "Git.Alpha.Example", dns.TypeA)
	if len(reply.Answer) != 1 || reply.Answer[0].Header().Ttl != ttl {
		t.Fatalf("unexpected answer %v", reply)
	}
	ip := netip.MustParseAddr(reply.Answer[0].(*dns.A).A.String())
	host, release, err := s.Acquire(ip)
	if err != nil || host != "git.alpha.example" || !fake.Contains(ip) {
		t.Fatalf("mapping %s: %q, %v", ip, host, err)
	}
	defer release()
	if next, err := s.resolve(t.Context(), host); next != ip || err != nil {
		t.Fatal("address changed before expiry")
	}
	if a := query(t, s, host, dns.TypeAAAA); len(a.Answer) != 0 || a.Rcode != dns.RcodeSuccess {
		t.Fatal("expected AAAA NODATA")
	}
	s.next = ip
	other, err := s.allocate("other.example", time.Now().Add(2*retention))
	if err != nil || other == ip {
		t.Fatal("active address reused")
	}
	restart := New("fake-ip", nil)
	if err := restart.LoadLeases(dir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := restart.Acquire(ip); err == nil {
		t.Fatal("accepted stale address")
	}
	if next, err := restart.resolve(t.Context(), "beta.example"); err != nil || next == ip {
		t.Fatal("reused cached address after restart")
	}
}

func TestRedirHostAmbiguityAndFailure(t *testing.T) {
	ip := netip.MustParseAddr("10.0.0.7")
	s := New("redir-host", func(_ context.Context, host string) (netip.Addr, error) {
		if host == "failed.example" {
			return netip.Addr{}, errors.New("unavailable")
		}
		return ip, nil
	})
	for _, name := range []string{"a.example", "b.example"} {
		if a := query(t, s, name, dns.TypeA); len(a.Answer) != 1 {
			t.Fatal(a)
		}
	}
	if _, _, err := s.Acquire(ip); err == nil {
		t.Fatal("ambiguous address accepted")
	}
	if a := query(t, s, "failed.example", dns.TypeA); a.Rcode != dns.RcodeServerFailure {
		t.Fatal(a)
	}
}
