package configs

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestManagerConfigurationAndOrderedRules(t *testing.T) {
	data := `schema_version: 1
connections:
  - id: a
    config: a.yaml
  - id: b
    config: b.yaml
groups:
  - id: default
    members: [a, b]
    rules:
      - domain_suffix: Corp.Example.
        ports: [443]
        target: a
      - cidr: 10.1.2.3/16
        target: b
    default: REJECT
`
	base := t.TempDir()
	m, err := ParseManager([]byte(data), base)
	if err != nil {
		t.Fatal(err)
	}
	if m.Connections[0].Config != filepath.Join(base, "a.yaml") || m.Groups[0].Rules[0].DomainSuffix != "corp.example" || m.Groups[0].Rules[1].CIDR != "10.1.0.0/16" {
		t.Fatalf("configuration not normalized: %#v", m)
	}
	if m.Logs.MaxSizeMB != 4 || m.Connections[0].AutoConnect {
		t.Fatal("unexpected defaults")
	}
	for name, changed := range map[string]string{
		"outside member":    strings.Replace(data, "members: [a, b]", "members: [b]", 1),
		"unknown field":     data + "password: not-allowed\n",
		"duplicate field":   data + "schema_version: 1\n",
		"wrong boolean":     strings.Replace(data, "config: a.yaml", "config: a.yaml\n    auto_connect: 'true'", 1),
		"bad port":          strings.Replace(data, "[443]", "[0]", 1),
		"ambiguous address": strings.Replace(data, "ports: [443]", "cidr: 10.0.0.0/8", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseManager([]byte(changed), base); err == nil {
				t.Fatal("invalid manager configuration accepted")
			}
		})
	}
}

func TestTUNConfiguration(t *testing.T) {
	data := `tun:
  enabled: true
  default_group: default
  dns: {mode: fake-ip}
  rules:
    - process_name: idea64.exe
      domain_suffix: Corp.Example.
      ports: [53]
      protocol: udp
      group: office
groups:
  - id: office
    default: DIRECT
`
	m, err := ParseManager([]byte(data), t.TempDir())
	if err != nil || m.TUN.Rules[0].DomainSuffix != "corp.example" || !m.TUN.Uses("office") {
		t.Fatalf("TUN configuration %v: %v", m.TUN, err)
	}
	for from, to := range map[string]string{
		"fake-ip": "public", "protocol: udp": "protocol: all",
		"group: office": "group: unknown", "ports: [53]": "ports: [65536]",
		"default: DIRECT": "disabled: true", "domain_suffix: Corp.Example.": "cidr: 198.19.128.0/24",
	} {
		if _, err := ParseManager([]byte(strings.Replace(data, from, to, 1)), t.TempDir()); err == nil {
			t.Errorf("accepted %q", to)
		}
	}
}

func TestManagerSharedMembersAndListenerConflicts(t *testing.T) {
	m := DefaultManager()
	m.Connections = []ManagedConnection{{ID: "a", Config: "a.yaml"}}
	m.Groups[0].Members = []string{"a"}
	m.Groups = append(m.Groups, Group{ID: "second", Members: []string{"a"}, Default: "a"})
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	m.Groups[1].Listen.SOCKS5 = "0.0.0.0:1080"
	if err := m.Validate(); err == nil {
		t.Fatal("wildcard listener conflict accepted")
	}
}

func TestManagedProfileCanDisableBothPublicListeners(t *testing.T) {
	data := []byte(validProfile + "listen:\n  socks5: ''\n  http: ''\n")
	if _, err := ParseProfile(data, t.TempDir()); err == nil {
		t.Fatal("foreground configuration behavior changed")
	}
	p, err := parseProfile(data, t.TempDir(), true)
	if err != nil || !p.Managed || p.Listen != (Listen{}) {
		t.Fatalf("managed profile: %#v %v", p, err)
	}
}
