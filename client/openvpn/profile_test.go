package openvpn

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mythologyli/zju-connect/internal/testcert"
)

func inline(name string, data []byte) string {
	return "<" + name + ">\n" + string(data) + "</" + name + ">\n"
}

func TestProfileInlineAndExternalMaterial(t *testing.T) {
	ca, cert, key := testcert.Client(t)
	base := t.TempDir()
	for name, data := range map[string][]byte{"ca cert.pem": ca, "client.pem": cert, "client.key": key, "login.txt": []byte("alice\r\n p@ss; #word \r\n")} {
		if err := os.WriteFile(filepath.Join(base, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name, config, network, user string
		port                        string
		certificate                 bool
	}{
		{"inline certificate", "client\ndev tun\nremote vpn.example 1194\n" + inline("ca", ca) + inline("cert", cert) + inline("key", key), "udp", "", "1194", true},
		{"external files", "client\nremote vpn.example 443 tcp-client\nproto udp\nca \"ca cert.pem\"\ncert client.pem\nkey client.key\nauth-user-pass login.txt\n", "tcp", "alice", "443", true},
		{"password only", "tls-client\nremote vpn.example\nport 1195\nproto udp4\nauth-user-pass\nca [inline]\n" + inline("ca", ca), "udp4", "", "1195", false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			p, err := parse([]byte(tt.config), base)
			if err != nil {
				t.Fatal(err)
			}
			if p.Server() != "vpn.example:"+tt.port || p.Network != tt.network || p.Username() != tt.user || p.HasCertificate() != tt.certificate {
				t.Fatal("profile parameters differ from input")
			}
			if !bytes.Equal(p.config.CA, ca) {
				t.Fatal("CA changed")
			}
		})
	}
	_, password, err := readAuthFile(filepath.Join(base, "login.txt"))
	if err != nil || password != " p@ss; #word " {
		t.Fatal("password whitespace was changed")
	}
}

func TestProfileRejectsUnsupportedAndInvalidInput(t *testing.T) {
	ca, _, _ := testcert.Client(t)
	base := "client\nremote vpn.example\nauth-user-pass\n" + inline("ca", ca)
	cases := []string{
		"dev tap", "proto invalid", "remote-cert-tls client", "config other.ovpn",
		"verify-x509-name SECRET_MARKER name", "cipher BF-CBC", "data-ciphers BAD-CIPHER",
		"key-direction 2", "comp-lzo SECRET_MARKER", "comp-lzo no extra", "allow-compression invalid", "compress lz4", "tun-mtu 9000", "reneg-sec 60",
		"auth-user-pass SECRET_MARKER", "cert missing.pem", "ca [inline]\n<ca>\nbogus\n</ca>",
		"<key>\nSECRET_MARKER", "<unknown>\nSECRET_MARKER", "verb \"unterminated SECRET_MARKER",
		"tls-auth [inline]", "tls-crypt [inline]", "tls-crypt-v2 [inline]", "cert [inline]",
		"<tls-auth>\n\n</tls-auth>", "dhcp-option DNS invalid-address",
		"tls-verify SECRET_MARKER", "tls-version-min 1.3", "crl-verify SECRET_MARKER",
		"peer-fingerprint SECRET_MARKER", "pkcs12 SECRET_MARKER", "http-proxy other.example 8080", "fragment 1300",
		"setenv opt verify-x509-name SECRET_MARKER name", "<peer-fingerprint>\nSECRET_MARKER\n</peer-fingerprint>",
	}
	for i, extra := range cases {
		t.Run(fmt.Sprintf("%02d_%s", i, strings.Fields(extra)[0]), func(t *testing.T) {
			_, err := parse([]byte(base+extra+"\n"), t.TempDir())
			if err == nil {
				t.Fatal("invalid option was accepted")
			}
			if strings.Contains(err.Error(), "SECRET_MARKER") {
				t.Fatal("configuration argument leaked in error")
			}
		})
	}
	for _, input := range []string{"", strings.Repeat("x", maxProfileBytes+1), base + "\x00", "remote vpn.example\n" + inline("ca", ca), "client\n" + inline("ca", ca)} {
		if _, err := parse([]byte(input), t.TempDir()); err == nil {
			t.Fatal("malformed profile accepted")
		}
	}
}

func TestProfileCompLZOAndPolicy(t *testing.T) {
	ca, _, _ := testcert.Client(t)
	base := "client\nremote vpn.example\nauth-user-pass\n" + inline("ca", ca)
	for _, tt := range []struct {
		options string
		framing packetFraming
	}{
		{"comp-lzo\n", framingLZO},
		{"comp-lzo yes\n", framingLZO},
		{"comp-lzo adaptive\n", framingLZO},
		{"setenv opt comp-lzo\n", framingLZO},
		{"comp-lzo no\n", framingLZOReceive},
		{"allow-compression no\ncomp-lzo\n", framingLZONo},
		{"comp-lzo yes\nallow-compression no\n", framingLZONo},
		{"comp-lzo no\nallow-compression no\n", framingLZONo},
		{"comp-lzo\nallow-compression asym\n", framingLZOReceive},
		{"comp-lzo\nallow-compression yes\n", framingLZO},
	} {
		p, err := parse([]byte(base+tt.options), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if p.framing != tt.framing || len(p.Warnings) != 0 {
			t.Fatalf("comp-lzo policy was not applied: %s", tt.options)
		}
		if p.config.CompLZO != "" || (p.config.PeerInfo["IV_LZO_STUB"] == "1") != (tt.framing == framingLZONo) || (p.config.PeerInfo["IV_LZO"] == "1") != (tt.framing != framingLZONo) {
			t.Fatal("compression capability does not match local policy")
		}
	}
}

func TestLegacyCustomerProfile(t *testing.T) {
	ca, cert, key := testcert.Client(t)
	base := t.TempDir()
	static := []byte("-----BEGIN OpenVPN Static key V1-----\n" + strings.Repeat("ab", 256) + "\n-----END OpenVPN Static key V1-----\n")
	for name, data := range map[string][]byte{"yunify-ca.crt": ca, "rtr-testdemo.crt": cert, "rtr-testdemo.key": key, "rtr-id57dkt6.takey": static} {
		if err := os.WriteFile(filepath.Join(base, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	text := `# openvpn client windows configuration sample
client
dev tun
proto udp
remote 192.168.99.55 19992
resolv-retry infinite
nobind
persist-key
persist-tun
ca yunify-ca.crt
cert rtr-testdemo.crt
key rtr-testdemo.key
tls-auth rtr-id57dkt6.takey 1
auth-user-pass
cipher AES-256-CBC
comp-lzo
mssfix 1400
`
	p, err := parse([]byte(text), base)
	if err != nil {
		t.Fatal(err)
	}
	if p.Server() != "192.168.99.55:19992" || p.Network != "udp" || !p.AuthUserPass || !p.HasCertificate() || p.config.Auth != "SHA1" || p.config.KeyDirection != "1" || p.framing != framingLZO {
		t.Fatal("legacy profile settings changed")
	}
	if p.config.FallbackCipher != "AES-256-CBC" || !contains(p.config.DataCiphers, "AES-256-CBC") {
		t.Fatal("legacy cipher is missing from fallback or negotiation")
	}
	if len(p.Warnings) != 5 || p.Warnings[4].Option != "mssfix" {
		t.Fatalf("unexpected ignored settings: %v", p.Warnings)
	}
	p, err = parse([]byte(text+"data-ciphers AES-128-GCM\n"), base)
	if err != nil || len(p.config.DataCiphers) != 1 || p.config.DataCiphers[0] != "AES-128-GCM" {
		t.Fatal("explicit data-ciphers restriction was broadened")
	}
}

func TestProfileWarnsAndSkipsUnsupportedOptions(t *testing.T) {
	ca, _, _ := testcert.Client(t)
	base := "client\nremote vpn.example 1194 udp\nauth-user-pass\n" + inline("ca", ca)
	extra := `future-option SECRET_MARKER
future-option ANOTHER_SECRET
up "/not/an/executable" SECRET_MARKER
script-security 2
route 10.1.0.0 255.255.0.0
remote other.example 443 tcp-client
<vendor-metadata>
remote injected.example 443
SECRET_MARKER
</vendor-metadata>
setenv opt vendor-option SECRET_MARKER
setenv opt tun-mtu 1280
ncp-ciphers AES-128-GCM
`
	p, err := parse([]byte(base+extra), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if p.Server() != "vpn.example:1194" || p.Network != "udp" || p.MTU != 1280 || len(p.config.DataCiphers) != 1 || p.config.DataCiphers[0] != "AES-128-GCM" {
		t.Fatal("ignored content changed supported connection settings")
	}
	if len(p.Warnings) != 7 || p.Warnings[0].Line != strings.Count(base, "\n")+1 {
		t.Fatalf("unexpected warnings: %v", p.Warnings)
	}
	for _, warning := range p.Warnings {
		if strings.Contains(warning.String(), "SECRET") || strings.Contains(warning.String(), "injected.example") || strings.Contains(warning.String(), "/not/an/executable") {
			t.Fatal("ignored option argument or block content leaked")
		}
	}
	if _, err := parse([]byte(base+extra+"data-ciphers AES-256-GCM\n"), t.TempDir()); err == nil {
		t.Fatal("conflicting cipher aliases accepted")
	}
}

func TestProfileWarningOutputIsBounded(t *testing.T) {
	ca, _, _ := testcert.Client(t)
	var data strings.Builder
	data.WriteString("client\nremote vpn.example\nauth-user-pass\n" + inline("ca", ca))
	for i := 0; i < maxProfileWarnings+10; i++ {
		fmt.Fprintf(&data, "unused-%d SECRET_MARKER\n", i)
	}
	p, err := parse([]byte(data.String()), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Warnings) != maxProfileWarnings || !p.WarningsTruncated {
		t.Fatal("ignored-option warnings were not bounded")
	}
}

func TestProfileRejectsEmptyReferencedKeys(t *testing.T) {
	ca, _, _ := testcert.Client(t)
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "empty.key"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{"tls-auth", "tls-crypt", "tls-crypt-v2"} {
		if _, err := parse([]byte("client\nremote vpn.example\nauth-user-pass\n"+inline("ca", ca)+option+" empty.key\n"), base); err == nil {
			t.Fatal("empty protection key silently ignored")
		}
	}
}

func TestProfileHostOptionsAndStaticKey(t *testing.T) {
	ca, _, _ := testcert.Client(t)
	static := []byte("-----BEGIN OpenVPN Static key V1-----\n" + strings.Repeat("ab", 256) + "\n-----END OpenVPN Static key V1-----\n")
	data := "client\nremote vpn.example\nauth-user-pass\nredirect-gateway def1\nroute 10.1.0.0 255.255.0.0\nblock-outside-dns\nroute-nopull\ntls-auth [inline] 1\nkey-direction 1\ncipher AES-128-CBC\ndata-ciphers-fallback AES-256-CBC\n" + inline("ca", ca) + inline("tls-auth", static)
	p, err := parse([]byte(data), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Ignored) != 4 || p.config.KeyDirection != "1" || p.config.FallbackCipher != "AES-256-CBC" {
		t.Fatal("host options or key settings differ")
	}
	if _, err := parse([]byte(data+"key-direction 0\n"), t.TempDir()); err == nil {
		t.Fatal("conflicting key direction accepted")
	}
	if _, err := parse([]byte(data+inline("tls-crypt", static)), t.TempDir()); err == nil {
		t.Fatal("conflicting static keys accepted")
	}
}

func TestAuthFileValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.txt")
	for _, value := range []string{"", "user", "user\n", "\npass", "user\npass\nextra", "user\np\x00ass", "user\n" + strings.Repeat("x", 4097)} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readAuthFile(path); err == nil {
			t.Fatal("malformed credentials accepted")
		}
	}
}

func TestSplitLine(t *testing.T) {
	for _, input := range []string{`ca "C:\\VPN Files\\root.pem" # comment`, `ca 'C:\VPN Files\root.pem' ; comment`} {
		fields, err := splitLine(input)
		if err != nil || len(fields) != 2 || fields[1] != `C:\VPN Files\root.pem` {
			t.Fatalf("quoted Windows path: %q, %v", fields, err)
		}
	}
}
