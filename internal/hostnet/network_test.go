package hostnet

import (
	"net/netip"
	"testing"
)

func TestPreflightConflicts(t *testing.T) {
	for _, tc := range []struct {
		prefix, mode string
		conflict     bool
	}{
		{"0.0.0.0/0", "fake-ip", false},
		{"192.168.0.0/16", "fake-ip", false},
		{"0.0.0.0/1", "off", true},
		{"128.0.0.0/1", "off", true},
		{"198.19.0.0/24", "off", true},
		{"198.19.129.0/24", "off", false},
		{"198.19.129.0/24", "fake-ip", true},
	} {
		if err := checkRoute(netip.MustParsePrefix(tc.prefix), tc.mode); (err != nil) != tc.conflict {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
