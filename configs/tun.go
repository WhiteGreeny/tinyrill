package configs

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// Enabled controls startup. Runtime start and stop do not rewrite manager.yaml.
type TUN struct {
	Enabled      bool         `yaml:"enabled" json:"enabled"`
	DefaultGroup string       `yaml:"default_group" json:"default_group"`
	DNS          TUNDNS       `yaml:"dns" json:"dns"`
	Rules        []SystemRule `yaml:"rules" json:"rules"`
}

type TUNDNS struct {
	Mode string `yaml:"mode" json:"mode"`
}

type SystemRule struct {
	Name         string `yaml:"name" json:"name"`
	ProcessName  string `yaml:"process_name" json:"process_name"`
	ProcessPath  string `yaml:"process_path" json:"process_path"`
	Domain       string `yaml:"domain" json:"domain"`
	DomainSuffix string `yaml:"domain_suffix" json:"domain_suffix"`
	CIDR         string `yaml:"cidr" json:"cidr"`
	Ports        []int  `yaml:"ports" json:"ports"`
	Protocol     string `yaml:"protocol" json:"protocol"`
	Group        string `yaml:"group" json:"group"`
}

func (r SystemRule) Match() Rule {
	return Rule{Name: r.Name, Domain: r.Domain, DomainSuffix: r.DomainSuffix,
		CIDR: r.CIDR, Ports: r.Ports, Protocol: r.Protocol}
}

const (
	TUNAddress = "198.19.0.1/30"
	TUNServer  = "198.19.0.2"
	FakePrefix = "198.19.128.0/17"
)

func (t TUN) Uses(id string) bool {
	if t.DefaultGroup == id {
		return true
	}
	for _, r := range t.Rules {
		if r.Group == id {
			return true
		}
	}
	return false
}

func (m *Manager) validateTUN(groups map[string]bool) error {
	t := &m.TUN
	if t.DNS.Mode == "" {
		t.DNS.Mode = "off"
	}
	switch t.DNS.Mode {
	case "off", "redir-host", "fake-ip":
	default:
		return errors.New("tun.dns.mode must be off, redir-host or fake-ip")
	}
	if t.DefaultGroup == "" {
		t.DefaultGroup = "default"
	}
	if !groups[t.DefaultGroup] || len(t.Rules) > 256 {
		return errors.New("tun requires a known default_group and at most 256 rules")
	}
	for i := range t.Rules {
		r := &t.Rules[i]
		match := r.Match()
		if !groups[r.Group] || len(r.Name) > 128 || len(r.ProcessName) > 255 || len(r.ProcessPath) > 4096 ||
			strings.ContainsAny(r.ProcessName, "/\\") || strings.ContainsAny(r.ProcessName+r.ProcessPath, "\x00\r\n") ||
			(r.ProcessName == "" && r.ProcessPath == "" && r.Domain == "" && r.DomainSuffix == "" &&
				r.CIDR == "" && len(r.Ports) == 0 && r.Protocol == "") {
			return fmt.Errorf("tun rule %d needs a valid match and an existing group", i+1)
		}
		if err := validateMatch("tun", i+1, &match); err != nil {
			return err
		}
		r.Domain, r.DomainSuffix, r.CIDR = match.Domain, match.DomainSuffix, match.CIDR
		if err := t.checkCIDR(r.CIDR); err != nil {
			return err
		}
	}
	for _, g := range m.Groups {
		if !t.Enabled || !t.Uses(g.ID) {
			continue
		}
		if g.Disabled {
			return fmt.Errorf("tun references disabled group %s", g.ID)
		}
		for _, r := range g.Rules {
			if err := t.checkCIDR(r.CIDR); err != nil {
				return err
			}
		}
	}
	return nil
}

func (t TUN) checkCIDR(value string) error {
	if value == "" {
		return nil
	}
	p := netip.MustParsePrefix(value)
	if p.Bits() == 0 {
		return nil
	}
	if p.Overlaps(netip.MustParsePrefix(TUNAddress)) ||
		t.DNS.Mode == "fake-ip" && p.Overlaps(netip.MustParsePrefix(FakePrefix)) {
		return fmt.Errorf("route %s overlaps the TUN or fake-ip network", p)
	}
	return nil
}
