// Package routing selects a connection before any customer DNS lookup. It is
// independent of listener protocols, process management and system TUN setup.
package routing

import (
	"context"
	"errors"
	"net"
	"net/netip"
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

func Select(group configs.Group, network, address string) (Decision, error) {
	d := Decision{Group: group.ID, Rule: "default", Target: group.Default}
	if network != "tcp" && network != "tcp4" {
		return d, dial.ErrUnsupportedNetwork
	}
	host, portText, err := net.SplitHostPort(address)
	port, portErr := strconv.Atoi(portText)
	if err != nil || portErr != nil || port < 1 || port > 65535 || host == "" {
		return d, errors.New("invalid proxy destination")
	}
	ip, ipErr := netip.ParseAddr(host)
	if ipErr == nil {
		ip = ip.Unmap()
		if !ip.Is4() {
			return d, dial.ErrAddressFamily
		}
	} else {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
		if normalized, err := configs.NormalizeServer(host); err != nil || normalized != net.JoinHostPort(host, "443") {
			return d, errors.New("invalid proxy hostname")
		}
	}
	for i, rule := range group.Rules {
		if len(rule.Ports) > 0 && !slices.Contains(rule.Ports, port) {
			continue
		}
		if rule.Domain != "" && (ipErr == nil || host != rule.Domain) {
			continue
		}
		if rule.DomainSuffix != "" && (ipErr == nil || host != rule.DomainSuffix && !strings.HasSuffix(host, "."+rule.DomainSuffix)) {
			continue
		}
		if rule.CIDR != "" {
			prefix, err := netip.ParsePrefix(rule.CIDR)
			if err != nil || ipErr != nil || !prefix.Contains(ip) {
				continue
			}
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
	if d.Target == configs.Direct {
		conn, err := (&net.Dialer{Timeout: 30 * time.Second}).DialContext(ctx, "tcp4", address)
		return conn, d, err
	}
	conn, err := connector.DialConnection(ctx, d.Target, network, address)
	return conn, d, err
}
