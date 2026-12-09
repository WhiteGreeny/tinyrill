package configs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mythologyli/zju-connect/internal/testcert"
)

func openVPNFixture(t *testing.T, auth string) string {
	t.Helper()
	base := t.TempDir()
	ca, cert, key := testcert.Client(t)
	for name, data := range map[string][]byte{"ca.pem": ca, "client.pem": cert, "client.key": key, "login.txt": []byte("alice\npassword\n")} {
		if err := os.WriteFile(filepath.Join(base, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	content := "client\nremote vpn.example 1194\nca ca.pem\ncert client.pem\nkey client.key\n" + auth
	if err := os.WriteFile(filepath.Join(base, "vpn.ovpn"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return base
}

func TestOpenVPNModeAndPaths(t *testing.T) {
	base := openVPNFixture(t, "auth-user-pass login.txt\n")
	for _, selector := range []string{"mode: openvpn", "protocol: openvpn", "mode: openvpn\nprotocol: openvpn"} {
		p, err := ParseProfile([]byte("schema_version: 1\nid: test\n"+selector+"\novpn_file: vpn.ovpn\n"), base)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.ValidateForRun(); err != nil {
			t.Fatal(err)
		}
		if p.Protocol != "openvpn" || p.Server != "vpn.example:1194" || p.Auth.Username != "alice" || p.Auth.Method != "password" || p.OpenVPN.AuthFile != filepath.Join(base, "login.txt") || p.OVPNFile != filepath.Join(base, "vpn.ovpn") {
			t.Fatal("derived OpenVPN configuration differs")
		}
	}
}

func TestOpenVPNAuthenticationAndConflicts(t *testing.T) {
	cases := []struct {
		name, ovpn, yaml string
		parseOK, runOK   bool
	}{
		{"certificate", "", "", true, true},
		{"interactive password", "auth-user-pass\n", "auth:\n  username: alice\n", true, true},
		{"missing username", "auth-user-pass\n", "", true, false},
		{"file password", "auth-user-pass login.txt\n", "", true, true},
		{"username mismatch", "auth-user-pass login.txt\n", "auth:\n  username: bob\n", false, false},
		{"duplicate password source", "auth-user-pass login.txt\n", "auth:\n  secret_file: password.txt\n", false, false},
		{"remember file password", "auth-user-pass login.txt\n", "auth:\n  remember_password: true\n", false, false},
		{"auth method mismatch", "", "auth:\n  method: password\n", false, false},
		{"wrong protocol", "", "protocol: atrust\n", false, false},
		{"server override", "", "server: other.example\n", false, false},
		{"tls override", "", "tls:\n  mode: insecure\n", false, false},
		{"legacy certificate", "", "auth:\n  certificate_file: client.p12\n", false, false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			base := openVPNFixture(t, tt.ovpn)
			p, err := ParseProfile([]byte("schema_version: 1\nid: test\nmode: openvpn\novpn_file: vpn.ovpn\n"+tt.yaml), base)
			if (err == nil) != tt.parseOK {
				t.Fatalf("parse = %v, want success %t", err, tt.parseOK)
			}
			if err == nil && (p.ValidateForRun() == nil) != tt.runOK {
				t.Fatal("incorrect run validation")
			}
		})
	}
}

func TestOpenVPNInsecureOverride(t *testing.T) {
	for _, tc := range []struct {
		name, ovpn, yaml, wantProfile string
	}{
		{"default", "", "", "default"},
		{"ovpn compatibility", "tls-cert-profile insecure\n", "", "insecure"},
		{"YAML enables compatibility", "", "openvpn:\n  insecure: true\n", "insecure"},
		{"YAML selects default", "", "openvpn:\n  insecure: false\n", "default"},
		{"both enable compatibility", "tls-cert-profile insecure\n", "openvpn:\n  insecure: true\n", "insecure"},
		{"YAML disables ovpn compatibility", "tls-cert-profile insecure\n", "openvpn:\n  insecure: false\n", "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := openVPNFixture(t, tc.ovpn)
			p, err := ParseProfile([]byte("schema_version: 1\nid: test\nmode: openvpn\novpn_file: vpn.ovpn\n"+tc.yaml), base)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.ValidateForRun(); err != nil {
				t.Fatal(err)
			}
			if got := p.OpenVPN.TLSCertProfile(); got != tc.wantProfile {
				t.Fatalf("TLS profile = %q, want %q", got, tc.wantProfile)
			}
			if (p.OpenVPNOptions.Insecure == nil) != (tc.yaml == "") || p.TLS.Mode != "verify" {
				t.Fatal("optional OpenVPN policy was lost or changed the shared TLS policy")
			}
		})
	}
}

func TestOpenVPNInsecureRequiresBooleanAndOpenVPNMode(t *testing.T) {
	base := openVPNFixture(t, "")
	profile := "schema_version: 1\nid: test\nmode: openvpn\novpn_file: vpn.ovpn\nopenvpn:\n  insecure: "
	for _, value := range []string{"\"true\"", "1", "null", "", "[]", "{}"} {
		if _, err := ParseProfile([]byte(profile+value+"\n"), base); err == nil {
			t.Fatalf("non-boolean insecure value accepted: %q", value)
		}
	}
	for _, protocol := range []string{"easyconnect", "atrust"} {
		for _, value := range []string{"true", "false"} {
			content := "schema_version: 1\nid: test\nmode: " + protocol + "\nserver: vpn.example\nauth:\n  username: alice\nopenvpn:\n  insecure: " + value + "\n"
			if _, err := ParseProfile([]byte(content), base); err == nil || !strings.Contains(err.Error(), "openvpn.insecure requires mode/protocol openvpn") {
				t.Fatalf("OpenVPN setting in %s mode: %v", protocol, err)
			}
		}
	}
}

func TestModeAliasPreservesLegacyConfiguration(t *testing.T) {
	base := "schema_version: 1\nid: test\nmode: easyconnect\nserver: vpn.example\nauth:\n  username: alice\n"
	p, err := ParseProfile([]byte(base), t.TempDir())
	if err != nil || p.Protocol != "easyconnect" || p.Server != "vpn.example:443" {
		t.Fatalf("legacy mode alias: %v", err)
	}
	for _, extra := range []string{"protocol: atrust\n", "ovpn_file: vpn.ovpn\n", "'-': {}\n"} {
		if _, err := ParseProfile([]byte(base+extra), t.TempDir()); err == nil {
			t.Fatal("conflicting/hidden configuration accepted")
		}
	}
	if _, err := ParseProfile([]byte(strings.ReplaceAll(base, "easyconnect", "openvpn")), t.TempDir()); err == nil {
		t.Fatal("missing ovpn_file accepted")
	}
}
