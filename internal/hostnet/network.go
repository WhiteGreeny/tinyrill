// Package hostnet owns only the temporary adapter and settings attached to it.
package hostnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/platformdialer"
)

const Name = "tinyrill0"
const MTU = 1400

var routes = []string{"0.0.0.0/1", "128.0.0.0/1"}

type ServiceView struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Error     string `json:"error,omitempty"`
}

type Device interface {
	io.ReadWriteCloser
	Activate(dns bool) error
}

type Exit struct {
	Name string
	DNS  []netip.Addr
}

func checkRoute(prefix netip.Prefix, mode string) error {
	if prefix.Bits() == 0 {
		return nil
	}
	if prefix.Bits() == 1 || prefix.Overlaps(netip.MustParsePrefix(configs.TUNAddress)) ||
		mode == "fake-ip" && prefix.Overlaps(netip.MustParsePrefix(configs.FakePrefix)) {
		return fmt.Errorf("existing route %s conflicts with TUN", prefix)
	}
	return nil
}

func (e Exit) Lookup(ctx context.Context, host string) (netip.Addr, error) {
	if e.Name == "" || e.Name == Name {
		return netip.Addr{}, errors.New("no physical IPv4 exit")
	}
	d := platformdialer.Dialer{InterfaceName: e.Name}
	var last error
	for _, server := range e.DNS {
		server = server.Unmap()
		if !server.Is4() || server.IsLoopback() || server.String() == configs.TUNServer {
			continue
		}
		// Avoid system resolver recursion, including its TCP retry.
		resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, strings.TrimSuffix(network, "4")+"4", net.JoinHostPort(server.String(), "53"))
		}}
		ips, err := resolver.LookupNetIP(ctx, "ip4", strings.TrimSuffix(host, ".")+".")
		if err == nil && len(ips) > 0 {
			return ips[0].Unmap(), nil
		}
		last = err
	}
	return netip.Addr{}, errors.Join(errors.New("no usable IPv4 answer from exit DNS"), last)
}

func (e Exit) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	if e.Name == "" || e.Name == Name {
		return nil, errors.New("no physical IPv4 exit")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if net.ParseIP(host) == nil {
		ip, err := e.Lookup(ctx, host)
		if err != nil {
			return nil, err
		}
		address = net.JoinHostPort(ip.String(), port)
	}
	d := platformdialer.Dialer{InterfaceName: e.Name}
	return d.DialContext(ctx, strings.TrimSuffix(network, "4")+"4", address)
}

// Recovery never deletes an interface by name. Both supported drivers use
// non-persistent devices, so a surviving owner must release its own handle.
func Recovered() error {
	interfaces, err := net.Interfaces()
	if err != nil {
		return err
	}
	for _, iface := range interfaces {
		if strings.EqualFold(iface.Name, Name) {
			return fmt.Errorf("%s still exists; cannot confirm ownership", Name)
		}
	}
	return nil
}
