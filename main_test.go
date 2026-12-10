package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mythologyli/zju-connect/internal/testcert"
)

func TestCLIOnlyAcceptsExplicitYAMLCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "customer.yaml")
	if err := os.WriteFile(path, []byte("schema_version: 1\nid: a\nprotocol: easyconnect\nserver: vpn.example\nauth:\n  username: user\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		args []string
		code int
	}{
		{[]string{"version"}, 0}, {[]string{"config-check", "--config", path}, 0},
		{[]string{"run", "--config", path, "--password", "PASSWORD_MARKER"}, 2},
		{[]string{"run", "--config", path, "--tun-mode"}, 2},
		{[]string{"run", "--config", path, "--resources", "PASSWORD_MARKER"}, 2},
		{[]string{"config-check", "--config", path, "--resources", "full"}, 2},
		{[]string{"config-check", "--config", path, "--resource-debug"}, 2},
		{[]string{"config-check", "--config", path, "--auth-debug"}, 2},
		{[]string{"run", "--config", path, "--auth-debug=PASSWORD_MARKER"}, 2},
		{[]string{"config-check", "--config", path, "--resource-debug-values"}, 2},
		{[]string{"run", "--config", path, "--resource-debug=PASSWORD_MARKER"}, 2},
		{[]string{"run", "--config", path, "--resource-debug-values=PASSWORD_MARKER"}, 2},
		{[]string{"credentials", "print", "--config", path}, 2},
		{[]string{"run"}, 2},
	} {
		var out, diagnostic bytes.Buffer
		code := runCLI(t.Context(), test.args, &out, &diagnostic)
		if code != test.code {
			t.Fatalf("%s: code %d, want %d", test.args[0], code, test.code)
		}
		if strings.Contains(out.String()+diagnostic.String(), "PASSWORD_MARKER") {
			t.Fatal("argument value leaked into output")
		}
	}
}

func TestManagementOnlyProfileWorksWithInspectionCommands(t *testing.T) {
	path := filepath.Join(t.TempDir(), "customer.yaml")
	data := "schema_version: 1\nid: managed\nmode: easyconnect\nserver: example.invalid\nauth:\n  username: test\nlisten:\n  socks5: ''\n  http: ''\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"config-check", "auth-info"} {
		var out, diagnostic bytes.Buffer
		if code := runCLI(t.Context(), []string{command, "--config", path}, &out, &diagnostic); code != 0 {
			t.Fatalf("%s: %d %s", command, code, diagnostic.String())
		}
	}
	var out, diagnostic bytes.Buffer
	if code := runCLI(t.Context(), []string{"run", "--config", path}, &out, &diagnostic); code != 2 || !strings.Contains(diagnostic.String(), "at least one proxy listener") {
		t.Fatalf("foreground run lost its listener requirement: %d %s", code, diagnostic.String())
	}
}

func TestOpenVPNCLICheckAndAuthInfo(t *testing.T) {
	base := t.TempDir()
	ca, cert, key := testcert.Client(t)
	content := "client\nremote vpn.example\n<ca>\n" + string(ca) + "</ca>\n<cert>\n" + string(cert) + "</cert>\n<key>\n" + string(key) + "</key>\nfuture-option SECRET_MARKER\nfuture-option SECRET_MARKER\n"
	ovpn := filepath.Join(base, "vpn.ovpn")
	if err := os.WriteFile(ovpn, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "customer.yaml")
	if err := os.WriteFile(path, []byte("schema_version: 1\nid: vpn\nmode: openvpn\novpn_file: vpn.ovpn\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"config-check", "auth-info"} {
		var out, diagnostic bytes.Buffer
		if code := runCLI(t.Context(), []string{command, "--config", path}, &out, &diagnostic); code != 0 {
			t.Fatalf("%s: %d %s", command, code, diagnostic.String())
		}
		if command == "auth-info" && !strings.Contains(out.String(), `"protocol":"openvpn"`) {
			t.Fatal("wrong protocol reported")
		}
		if !json.Valid(out.Bytes()) {
			t.Fatal("warnings corrupted JSON output")
		}
		if strings.Count(diagnostic.String(), "ignoring future-option ") != 1 || strings.Contains(diagnostic.String(), "SECRET_MARKER") {
			t.Fatal("warning missing, duplicated, or leaked option arguments")
		}
	}
	if err := os.WriteFile(ovpn, []byte(content+"auth-user-pass\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var runOut, runDiagnostic bytes.Buffer
	if code := runCLI(t.Context(), []string{"run", "--config", path}, &runOut, &runDiagnostic); code != 2 || !strings.Contains(runDiagnostic.String(), "ignoring future-option ") || !strings.Contains(runDiagnostic.String(), "auth.username is required") {
		t.Fatal("run must warn about ignored options but still reject missing login information")
	}
	if err := os.WriteFile(ovpn, []byte(content+"verify-x509-name SECRET_MARKER name\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diagnostic bytes.Buffer
	if code := runCLI(t.Context(), []string{"config-check", "--config", path}, &out, &diagnostic); code != 2 || strings.Contains(diagnostic.String(), "SECRET_MARKER") {
		t.Fatal("unsupported identity directive was accepted or leaked its argument")
	}
}

func TestOpenVPNCLIInsecureConfiguration(t *testing.T) {
	base := t.TempDir()
	ca, _, _ := testcert.Client(t)
	content := "client\nremote vpn.example\nauth-user-pass\n<ca>\n" + string(ca) + "</ca>\n"
	ovpn := filepath.Join(base, "vpn.ovpn")
	path := filepath.Join(base, "customer.yaml")
	for _, tc := range []struct {
		name, ovpn, yaml, warning string
	}{
		{"YAML enables compatibility", "", "true", "Warning: using openvpn.insecure: true"},
		{"YAML overrides file", "tls-cert-profile insecure\n", "false", "overridden by YAML openvpn.insecure: false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(ovpn, []byte(content+tc.ovpn), 0600); err != nil {
				t.Fatal(err)
			}
			yaml := "schema_version: 1\nid: vpn\nmode: openvpn\novpn_file: vpn.ovpn\nauth:\n  username: alice\nopenvpn:\n  insecure: " + tc.yaml + "\n"
			if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
				t.Fatal(err)
			}
			for _, command := range []string{"config-check", "auth-info"} {
				var out, diagnostic bytes.Buffer
				if code := runCLI(t.Context(), []string{command, "--config", path}, &out, &diagnostic); code != 0 {
					t.Fatalf("%s: %d %s", command, code, diagnostic.String())
				}
				if !json.Valid(out.Bytes()) || !strings.Contains(diagnostic.String(), tc.warning) {
					t.Fatal("TLS compatibility warning missing or corrupted JSON output")
				}
				if strings.Contains(diagnostic.String(), "disables VPN server identity verification") || (tc.yaml == "false" && strings.Contains(diagnostic.String(), "using tls-cert-profile")) {
					t.Fatal("diagnostics misrepresented the effective verification policy")
				}
			}
		})
	}
}

func TestConfigCheckRejectsPlaintextWithoutEcho(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.yaml")
	os.WriteFile(path, []byte("schema_version: 1\nid: a\nprotocol: atrust\nserver: vpn.example\nauth:\n  password: SECRET_MARKER\n"), 0600)
	var out, diagnostic bytes.Buffer
	if code := runCLI(t.Context(), []string{"config-check", "--config", path}, &out, &diagnostic); code != 2 {
		t.Fatalf("code %d", code)
	}
	if strings.Contains(diagnostic.String(), "SECRET_MARKER") {
		t.Fatal("secret exposed")
	}
}
