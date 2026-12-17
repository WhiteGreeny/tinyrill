package configs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/mythologyli/zju-connect/internal/securefile"
	"go.yaml.in/yaml/v3"
)

const (
	Direct = "DIRECT"
	Reject = "REJECT"
)

type Manager struct {
	TUN           TUN                 `yaml:"tun" json:"tun"`
	SchemaVersion int                 `yaml:"schema_version" json:"schema_version"`
	Connections   []ManagedConnection `yaml:"connections" json:"connections"`
	Groups        []Group             `yaml:"groups" json:"groups"`
	Logs          LogRetention        `yaml:"logs" json:"logs"`
}

type ManagedConnection struct {
	ID              string `yaml:"id" json:"id"`
	Config          string `yaml:"config" json:"config"`
	AutoConnect     bool   `yaml:"auto_connect" json:"auto_connect"`
	RestartAttempts int    `yaml:"restart_attempts" json:"restart_attempts"`
}

type Group struct {
	ID       string   `yaml:"id" json:"id"`
	Listen   Listen   `yaml:"listen" json:"listen"`
	Members  []string `yaml:"members" json:"members"`
	Rules    []Rule   `yaml:"rules" json:"rules"`
	Default  string   `yaml:"default" json:"default"`
	Disabled bool     `yaml:"disabled" json:"disabled"`
}

// Non-empty match fields in one rule are combined with AND. CIDR rules inspect
// only an IP supplied by the requester; routing never resolves names.
type Rule struct {
	Protocol     string `yaml:"protocol" json:"protocol"`
	Name         string `yaml:"name" json:"name"`
	Domain       string `yaml:"domain" json:"domain"`
	DomainSuffix string `yaml:"domain_suffix" json:"domain_suffix"`
	CIDR         string `yaml:"cidr" json:"cidr"`
	Ports        []int  `yaml:"ports" json:"ports"`
	Target       string `yaml:"target" json:"target"`
}

type LogRetention struct {
	MaxSizeMB int `yaml:"max_size_mb" json:"max_size_mb"`
	Files     int `yaml:"files" json:"files"`
	KeepDays  int `yaml:"keep_days" json:"keep_days"`
}

func DefaultManager() Manager {
	return Manager{SchemaVersion: 1, TUN: TUN{DefaultGroup: "default", DNS: TUNDNS{Mode: "off"}}, Logs: LogRetention{MaxSizeMB: 4, Files: 3, KeepDays: 7},
		Groups: []Group{{ID: "default", Listen: Listen{SOCKS5: "127.0.0.1:1080", HTTP: "127.0.0.1:1081"}, Default: Reject}}}
}

// DecodeStrict applies the same bounded YAML schema rules as customer profiles.
func DecodeStrict(data []byte, target any) error {
	if len(data) == 0 || len(data) > MaxConfigBytes {
		return errors.New("configuration is empty or exceeds 64 KiB")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document, extra yaml.Node
	if decoder.Decode(&document) != nil || len(document.Content) != 1 || decoder.Decode(&extra) != io.EOF {
		return errors.New("configuration must contain exactly one valid YAML document")
	}
	t := reflect.TypeOf(target)
	if t == nil || t.Kind() != reflect.Pointer {
		return errors.New("configuration destination must be a pointer")
	}
	count := 0
	if err := validateNode(document.Content[0], t.Elem(), 0, &count); err != nil {
		return err
	}
	if document.Decode(target) != nil {
		return errors.New("invalid configuration field type")
	}
	return nil
}

func LoadManager(path string) (Manager, error) {
	data, err := securefile.ReadLimited(path, MaxConfigBytes)
	if err != nil {
		return Manager{}, err
	}
	return ParseManager(data, filepath.Dir(path))
}

func ParseManager(data []byte, base string) (Manager, error) {
	m := DefaultManager()
	m.Groups = nil
	if err := DecodeStrict(data, &m); err != nil {
		return Manager{}, err
	}
	for i := range m.Connections {
		if !filepath.IsAbs(m.Connections[i].Config) {
			m.Connections[i].Config = filepath.Join(base, m.Connections[i].Config)
		}
	}
	haveDefault := false
	for _, g := range m.Groups {
		haveDefault = haveDefault || g.ID == "default"
	}
	if !haveDefault {
		m.Groups = append(m.Groups, Group{ID: "default", Default: Reject})
	}
	return m, m.Validate()
}

func ValidID(id string) bool {
	return profileID.MatchString(id) && id != Direct && id != Reject && id != "all"
}

func (m *Manager) Validate() error {
	if m.SchemaVersion != 1 || len(m.Connections) > 64 || len(m.Groups) > 64 {
		return errors.New("manager schema_version must be 1, with at most 64 connections and 64 groups")
	}
	if m.Logs.MaxSizeMB < 1 || m.Logs.MaxSizeMB > 64 || m.Logs.Files < 1 || m.Logs.Files > 10 || m.Logs.KeepDays < 1 || m.Logs.KeepDays > 365 {
		return errors.New("logs require max_size_mb 1–64, files 1–10 and keep_days 1–365")
	}
	ids := map[string]bool{}
	for _, c := range m.Connections {
		if !ValidID(c.ID) || ids[c.ID] || c.Config == "" || c.RestartAttempts < 0 || c.RestartAttempts > 10 {
			return errors.New("invalid or duplicate managed connection; restart_attempts must be 0–10")
		}
		ids[c.ID] = true
	}
	groups := map[string]bool{}
	var listeners []string
	for i := range m.Groups {
		g := &m.Groups[i]
		if !ValidID(g.ID) || groups[g.ID] {
			return errors.New("invalid or duplicate group id")
		}
		groups[g.ID] = true
		members := map[string]bool{}
		for _, id := range g.Members {
			if !ids[id] || members[id] {
				return fmt.Errorf("group %s contains an unknown or duplicate connection", g.ID)
			}
			members[id] = true
		}
		if g.Default == "" {
			g.Default = Reject
		}
		validTarget := func(target string) bool { return target == Direct || target == Reject || members[target] }
		if !validTarget(g.Default) || len(g.Rules) > 256 {
			return fmt.Errorf("group %s has an invalid default or too many rules", g.ID)
		}
		for j := range g.Rules {
			r := &g.Rules[j]
			if !validTarget(r.Target) || len(r.Name) > 128 || (r.Domain == "" && r.DomainSuffix == "" && r.CIDR == "" && len(r.Ports) == 0 && r.Protocol == "") {
				return fmt.Errorf("group %s rule %d needs a match and a valid target", g.ID, j+1)
			}
			if err := validateMatch(g.ID, j+1, r); err != nil {
				return err
			}
		}
		for _, address := range []string{g.Listen.HTTP, g.Listen.SOCKS5} {
			if address == "" {
				continue
			}
			if err := validateListen(address, false); err != nil {
				return fmt.Errorf("group %s: %w", g.ID, err)
			}
			for _, other := range listeners {
				if ListenersOverlap(address, other) {
					return fmt.Errorf("group %s has a conflicting proxy listener", g.ID)
				}
			}
			listeners = append(listeners, address)
		}
	}
	if !groups["default"] {
		return errors.New("the default group is required")
	}
	return m.validateTUN(groups)
}

func validateMatch(group string, index int, r *Rule) error {
	if r.Protocol != "" && r.Protocol != "tcp" && r.Protocol != "udp" {
		return fmt.Errorf("group %s rule %d requires tcp or udp", group, index)
	}
	if r.Domain != "" && r.DomainSuffix != "" || r.CIDR != "" && (r.Domain != "" || r.DomainSuffix != "") {
		return fmt.Errorf("group %s rule %d must choose one address match", group, index)
	}
	for _, domain := range []*string{&r.Domain, &r.DomainSuffix} {
		if *domain == "" {
			continue
		}
		*domain = strings.ToLower(strings.TrimSuffix(*domain, "."))
		server, err := NormalizeServer(*domain)
		if err != nil || net.ParseIP(*domain) != nil || server != net.JoinHostPort(*domain, "443") {
			return fmt.Errorf("group %s rule %d has an invalid domain", group, index)
		}
	}
	if r.CIDR != "" {
		prefix, err := netip.ParsePrefix(r.CIDR)
		if err != nil || !prefix.Addr().Is4() {
			return fmt.Errorf("group %s rule %d requires an IPv4 CIDR", group, index)
		}
		r.CIDR = prefix.Masked().String()
	}
	if len(r.Ports) > 64 {
		return errors.New("a rule supports at most 64 ports")
	}
	for _, port := range r.Ports {
		if port < 1 || port > 65535 {
			return errors.New("rule ports must be 1–65535")
		}
	}
	return nil
}

func ListenersOverlap(a, b string) bool {
	ah, ap, ae := net.SplitHostPort(a)
	bh, bp, be := net.SplitHostPort(b)
	aport, aerr := strconv.Atoi(ap)
	bport, berr := strconv.Atoi(bp)
	if ae != nil || be != nil || aerr != nil || berr != nil || aport != bport {
		return false
	}
	ai, bi := net.ParseIP(ah), net.ParseIP(bh)
	return ai != nil && bi != nil && (ai.Equal(bi) || ai.IsUnspecified() || bi.IsUnspecified())
}
