// Package routing selects a connection before any customer DNS lookup. It is
// independent of listener protocols, process management and system TUN setup.
package routing

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/dial"
)

var ErrRejected = errors.New("request rejected by group rules")

type Decision struct {
	Group  string `json:"group"`
	Rule   string `json:"rule"`
	Target string `json:"target"`
}

type Process struct {
	PID  int
	Path string
}

func (p Process) matches(r configs.SystemRule) bool {
	equal := func(actual, expected string) bool {
		return expected == "" || actual == expected || runtime.GOOS == "windows" && strings.EqualFold(actual, expected)
	}
	if p.Path == "" {
		return r.ProcessName == "" && r.ProcessPath == ""
	}
	return equal(p.Path, r.ProcessPath) && equal(filepath.Base(p.Path), r.ProcessName)
}

type destination struct {
	protocol, host string
	port           int
	ip             netip.Addr
}

// DNS selection has no application protocol or port. Never invent either.
func parse(network, address string) (destination, error) {
	var d destination
	switch network {
	case "tcp", "tcp4", "udp", "udp4":
		host, portText, err := net.SplitHostPort(address)
		port, portErr := strconv.Atoi(portText)
		if err != nil || portErr != nil || port < 1 || port > 65535 || host == "" {
			return d, errors.New("invalid proxy destination")
		}
		d.host, d.port, d.protocol = host, port, strings.TrimSuffix(network, "4")
	case "dns":
		d.host = address
	default:
		return d, dial.ErrUnsupportedNetwork
	}
	if ip, err := netip.ParseAddr(d.host); err == nil {
		d.ip = ip.Unmap()
		if !d.ip.Is4() || network == "dns" {
			return d, dial.ErrAddressFamily
		}
	} else {
		d.host = strings.ToLower(strings.TrimSuffix(d.host, "."))
		if normalized, err := configs.NormalizeServer(d.host); err != nil || normalized != net.JoinHostPort(d.host, "443") {
			return d, errors.New("invalid proxy hostname")
		}
	}
	return d, nil
}

func (d destination) matches(r configs.Rule) bool {
	if r.Protocol != "" && r.Protocol != d.protocol || len(r.Ports) > 0 && !slices.Contains(r.Ports, d.port) {
		return false
	}
	if r.Domain != "" && (d.ip.IsValid() || d.host != r.Domain) {
		return false
	}
	if r.DomainSuffix != "" && (d.ip.IsValid() || d.host != r.DomainSuffix && !strings.HasSuffix(d.host, "."+r.DomainSuffix)) {
		return false
	}
	if r.CIDR != "" {
		prefix, err := netip.ParsePrefix(r.CIDR)
		return err == nil && prefix.Contains(d.ip)
	}
	return true
}

func SelectSystem(t configs.TUN, network, address string, process Process) (group, rule string, err error) {
	dst, err := parse(network, address)
	if err != nil {
		return "", "", err
	}
	for i, r := range t.Rules {
		if process.matches(r) && dst.matches(r.Match()) {
			name := r.Name
			if name == "" {
				name = "rule-" + strconv.Itoa(i+1)
			}
			return r.Group, name, nil
		}
	}
	return t.DefaultGroup, "default", nil
}

func Select(group configs.Group, network, address string) (Decision, error) {
	d := Decision{Group: group.ID, Rule: "default", Target: group.Default}
	if group.Disabled {
		return d, errors.New("group is stopped")
	}
	dst, err := parse(network, address)
	if err != nil {
		return d, err
	}
	for i, rule := range group.Rules {
		if !dst.matches(rule) {
			continue
		}
		d.Rule = rule.Name
		if d.Rule == "" {
			d.Rule = "rule-" + strconv.Itoa(i+1)
		}
		d.Target = rule.Target
		break
	}
	if d.Target == "" {
		d.Target = configs.Reject
	}
	if d.Target == configs.Reject {
		return d, ErrRejected
	}
	if d.Target != configs.Direct && !slices.Contains(group.Members, d.Target) {
		return d, errors.New("rule selected a connection outside the group")
	}
	return d, nil
}

type Connector interface {
	DialConnection(context.Context, string, string, string) (net.Conn, error)
}

func Dial(ctx context.Context, group configs.Group, connector Connector, network, address string) (net.Conn, Decision, error) {
	d, err := Select(group, network, address)
	if err != nil {
		return nil, d, err
	}
	conn, err := Forward(ctx, d, connector, network, address)
	return conn, d, err
}

// Forward executes a successful Select decision without re-reading mutable rules.
func Forward(ctx context.Context, d Decision, connector Connector, network, address string) (net.Conn, error) {
	if d.Target == configs.Direct {
		if direct, ok := connector.(interface {
			DialDirect(context.Context, string, string) (net.Conn, error)
		}); ok {
			return direct.DialDirect(ctx, network, address)
		}
		return (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, strings.TrimSuffix(network, "4")+"4", address)
	}
	return connector.DialConnection(ctx, d.Target, network, address)
}
