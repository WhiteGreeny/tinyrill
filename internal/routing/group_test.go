package routing

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/mythologyli/zju-connect/configs"
)

func TestGroupSelectUsesOriginalDestinationAndFirstMatch(t *testing.T) {
	group := configs.Group{ID: "work", Members: []string{"a", "b"}, Default: configs.Reject, Rules: []configs.Rule{
		{Name: "https", DomainSuffix: "corp.example", Ports: []int{443}, Target: "b"},
		{Name: "domain", DomainSuffix: "corp.example", Target: "a"},
		{Name: "network", CIDR: "10.0.0.0/8", Target: "a"},
	}}
	for _, test := range []struct {
		address, target, rule string
		reject                bool
	}{
		{"SERVICE.CORP.EXAMPLE.:443", "b", "https", false},
		{"corp.example:80", "a", "domain", false},
		{"10.2.3.4:443", "a", "network", false},
		{"evilcorp.example:443", configs.Reject, "default", true},
		{"private.invalid:443", configs.Reject, "default", true},
	} {
		decision, err := Select(group, "tcp", test.address)
		if decision.Target != test.target || decision.Rule != test.rule || (err != nil) != test.reject {
			t.Fatalf("%s: %#v %v", test.address, decision, err)
		}
	}
	if _, err := Select(group, "udp", "corp.example:443"); err == nil {
		t.Fatal("UDP accepted")
	}
	if _, err := Select(group, "tcp", "[::1]:443"); err == nil {
		t.Fatal("IPv6 accepted")
	}
}

type recordingConnector struct {
	id, address string
	calls       int
	err         error
}

func (c *recordingConnector) DialConnection(_ context.Context, id, network, address string) (net.Conn, error) {
	c.id, c.address = id, address
	c.calls++
	return nil, c.err
}

func TestGroupDialPreservesDomainAndDoesNotFallback(t *testing.T) {
	failure := errors.New("selected customer DNS is unavailable")
	c := &recordingConnector{err: failure}
	group := configs.Group{ID: "default", Members: []string{"a", "b"}, Default: "b"}
	_, decision, err := Dial(context.Background(), group, c, "tcp", "private.invalid:443")
	if !errors.Is(err, failure) || c.calls != 1 || c.id != "b" || c.address != "private.invalid:443" || decision.Target != "b" {
		t.Fatalf("unexpected forwarding: %#v %#v %v", c, decision, err)
	}
	group.Default = "not-a-member"
	if _, _, err := Dial(context.Background(), group, c, "tcp", "private.invalid:443"); err == nil || c.calls != 1 {
		t.Fatal("unknown target reached connector")
	}
}
