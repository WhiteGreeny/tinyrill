package openvpn

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/google/certificate-transparency-go/asn1"
	legacyx509 "github.com/google/certificate-transparency-go/x509"
	legacypkix "github.com/google/certificate-transparency-go/x509/pkix"
	"github.com/mythologyli/zju-connect/internal/authdiag"
	tls "github.com/mythologyli/zju-connect/internal/compat/legacytls"
	wire "github.com/mythologyli/zju-connect/internal/ovpnwire"
	"github.com/mythologyli/zju-connect/internal/testcert"
)

func TestTLSCertProfileIsExplicitAndPreservesDefault(t *testing.T) {
	ca, _, _ := testcert.Client(t)
	base := "client\nremote vpn.example\nauth-user-pass\n" + inline("ca", ca)
	for _, option := range []string{"", "tls-cert-profile insecure", "setenv opt tls-cert-profile insecure"} {
		p, err := parse([]byte(base+option+"\n"), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		config, err := newTLSConfig(p, nil)
		if err != nil {
			t.Fatal(err)
		}
		if config.MinVersion != tls.VersionTLS12 || config.VerifyConnection == nil {
			t.Fatal("TLS version or certificate verification was weakened")
		}
		if option == "" {
			if p.tlsInsecure || config.CipherSuites != nil || len(p.Warnings) != 0 {
				t.Fatal("default profile acquired compatibility settings")
			}
		} else {
			if !p.tlsInsecure || len(p.Warnings) != 1 || !p.Warnings[0].Applied || len(p.Ignored) != 0 {
				t.Fatal("insecure setting was not applied or was reported as ignored")
			}
			foundDHE := false
			for _, id := range config.CipherSuites {
				foundDHE = foundDHE || id == tls.TLS_DHE_RSA_WITH_AES_256_GCM_SHA384
				if id == tls.TLS_RSA_WITH_RC4_128_SHA || id == tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA {
					t.Fatal("unrelated obsolete algorithms were enabled")
				}
			}
			if !foundDHE {
				t.Fatal("customer's DHE-GCM suite was not offered")
			}
		}
	}
	for _, option := range []string{"tls-cert-profile", "tls-cert-profile insecure extra", "tls-cert-profile preferred", "tls-cert-profile insecure\ntls-cert-profile insecure"} {
		if _, err := parse([]byte(base+option+"\n"), t.TempDir()); err == nil {
			t.Fatalf("unsupported or ambiguous certificate policy accepted: %q", option)
		}
	}
}

func TestTLSCertProfileOverrides(t *testing.T) {
	ca, cert, key := testcert.Client(t)
	base := "client\nremote vpn.example\n" + inline("ca", ca) + inline("cert", cert) + inline("key", key)
	enabled, disabled := true, false
	for _, option := range []string{"", "tls-cert-profile insecure\n", "setenv opt tls-cert-profile insecure\n"} {
		for _, override := range []*bool{nil, &enabled, &disabled} {
			p, err := parseWithOptions([]byte(base+option), t.TempDir(), LoadOptions{Insecure: override})
			if err != nil {
				t.Fatal(err)
			}
			wantInsecure := option != ""
			if override != nil {
				wantInsecure = *override
			}
			config, err := newTLSConfig(p, nil)
			if err != nil {
				t.Fatal(err)
			}
			if config.MinVersion != tls.VersionTLS12 || config.VerifyConnection == nil {
				t.Fatal("override weakened the TLS version or certificate verification")
			}
			if p.tlsInsecure != wantInsecure || config.InsecureAllowSHA1Signatures != wantInsecure || config.Certificates[0].InsecureAllowSHA1Signatures != wantInsecure {
				t.Fatal("effective TLS or client-certificate policy differs from override")
			}
			foundDHE := false
			for _, id := range config.CipherSuites {
				foundDHE = foundDHE || id == tls.TLS_DHE_RSA_WITH_AES_256_GCM_SHA384
			}
			if foundDHE != wantInsecure || (!wantInsecure && config.CipherSuites != nil) {
				t.Fatal("cipher suites differ from effective TLS policy")
			}
			if option != "" {
				if len(p.Warnings) != 1 || p.Warnings[0].Applied != wantInsecure {
					t.Fatal("ovpn warning does not describe the effective policy")
				}
				if !wantInsecure && !strings.Contains(p.Warnings[0].Reason, "openvpn.insecure: false") {
					t.Fatal("overridden ovpn directive has no explanation")
				}
			}
			var events []authdiag.Event
			d := newDiagnostics(func(e authdiag.Event) { events = append(events, e) })
			d.begin(context.Background(), p)
			wantProfile := "default"
			if wantInsecure {
				wantProfile = "insecure"
			}
			if events[0].OpenVPN.Configuration.TLSCertProfile != wantProfile {
				t.Fatal("diagnostics do not report the effective TLS profile")
			}
		}
	}
}

func TestSHA1CompatibilityPreservesCertificateValidation(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	root := &legacyx509.Certificate{
		SerialNumber: big.NewInt(1), Subject: legacypkix.Name{CommonName: "ROOT_IDENTITY_MARKER"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: legacyx509.KeyUsageCertSign,
		SignatureAlgorithm: legacyx509.SHA256WithRSA,
	}
	rootDER, err := legacyx509.CreateCertificate(rand.Reader, root, root, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	root, err = legacyx509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})
	wrongCA, _, _ := testcert.Client(t)
	for _, tc := range []struct {
		name     string
		insecure bool
		wrongCA  bool
		tamper   bool
		mutate   func(*legacyx509.Certificate)
		wantOK   bool
	}{
		{name: "default rejects SHA1"},
		{name: "insecure accepts trusted SHA1", insecure: true, wantOK: true},
		{name: "wrong CA rejected", insecure: true, wrongCA: true},
		{name: "bad signature rejected", insecure: true, tamper: true},
		{name: "expired rejected", insecure: true, mutate: func(c *legacyx509.Certificate) { c.NotAfter = now.Add(-time.Minute) }},
		{name: "not yet valid rejected", insecure: true, mutate: func(c *legacyx509.Certificate) { c.NotBefore = now.Add(time.Minute) }},
		{name: "client-only usage rejected", insecure: true, mutate: func(c *legacyx509.Certificate) {
			c.ExtKeyUsage = []legacyx509.ExtKeyUsage{legacyx509.ExtKeyUsageClientAuth}
		}},
		{name: "unknown critical extension rejected", insecure: true, mutate: func(c *legacyx509.Certificate) {
			c.ExtraExtensions = []legacypkix.Extension{{Id: asn1.ObjectIdentifier{1, 2, 3, 4, 5}, Critical: true, Value: []byte{5, 0}}}
		}},
		{name: "SHA256 remains accepted", insecure: true, wantOK: true, mutate: func(c *legacyx509.Certificate) { c.SignatureAlgorithm = legacyx509.SHA256WithRSA }},
		{name: "SHA256 default accepted", wantOK: true, mutate: func(c *legacyx509.Certificate) { c.SignatureAlgorithm = legacyx509.SHA256WithRSA }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leaf := &legacyx509.Certificate{
				SerialNumber: big.NewInt(2), Subject: legacypkix.Name{CommonName: "SERVER_IDENTITY_MARKER"},
				NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
				BasicConstraintsValid: true, KeyUsage: legacyx509.KeyUsageDigitalSignature,
				ExtKeyUsage:        []legacyx509.ExtKeyUsage{legacyx509.ExtKeyUsageServerAuth},
				SignatureAlgorithm: legacyx509.SHA1WithRSA,
			}
			if tc.mutate != nil {
				tc.mutate(leaf)
			}
			der, err := legacyx509.CreateCertificate(rand.Reader, leaf, root, &key.PublicKey, key)
			if err != nil {
				t.Fatal(err)
			}
			if tc.tamper {
				der[len(der)-1] ^= 1
			}
			peer, err := x509.ParseCertificate(der)
			if err != nil {
				t.Fatal(err)
			}
			profileCA := ca
			if tc.wrongCA {
				profileCA = wrongCA
			}
			p, err := parseWithOptions([]byte("client\nremote vpn.example\nauth-user-pass\n"+inline("ca", profileCA)), t.TempDir(), LoadOptions{Insecure: &tc.insecure})
			if err != nil {
				t.Fatal(err)
			}
			var events []authdiag.Event
			d := newDiagnostics(func(e authdiag.Event) { events = append(events, e) })
			d.begin(context.Background(), p)
			config, err := newTLSConfig(p, d)
			if err != nil {
				t.Fatal(err)
			}
			state := tls.ConnectionState{Version: tls.VersionTLS12, CipherSuite: tls.TLS_DHE_RSA_WITH_AES_256_GCM_SHA384, PeerCertificates: []*x509.Certificate{peer}}
			err = config.VerifyConnection(state)
			if (err == nil) != tc.wantOK {
				t.Fatalf("certificate verification result = %v; want success %t", err, tc.wantOK)
			}
			data, err := json.Marshal(events)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"IDENTITY_MARKER", "BEGIN CERTIFICATE", "PRIVATE KEY"} {
				if strings.Contains(string(data), forbidden) {
					t.Fatalf("certificate diagnostic leaked %q", forbidden)
				}
			}
			last := events[len(events)-1].OpenVPN
			if last.TLS == nil || last.TLS.CertificateVerified != tc.wantOK || last.TLS.CipherSuite != "TLS_DHE_RSA_WITH_AES_256_GCM_SHA384" {
				t.Fatal("TLS diagnostics lost certificate verification outcome")
			}
			if !tc.wantOK && last.Failure == nil {
				t.Fatal("certificate failure was not recorded")
			}
			wantSHA1 := tc.wantOK && peer.SignatureAlgorithm == x509.SHA1WithRSA
			if last.TLS.SHA1Accepted != wantSHA1 || last.TLS.Certificates[0].KeyBits != 2048 {
				t.Fatal("certificate signature policy or key size was logged incorrectly")
			}
			if tc.wantOK {
				state.HandshakeComplete, state.DHEBits = true, 2048
				d.tlsState("tls_handshake_completed", "TLS completed", state, true, false, nil)
				if !events[len(events)-1].OpenVPN.TLS.HandshakeComplete || events[len(events)-1].OpenVPN.TLS.SHA1Accepted != wantSHA1 {
					t.Fatal("completed handshake lost the certificate compatibility result")
				}
			}
		})
	}
}

func TestSHA1CompatibilityPreservesCAConstraints(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	issue := func(template, parent *legacyx509.Certificate) (*legacyx509.Certificate, *x509.Certificate) {
		t.Helper()
		der, err := legacyx509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		legacy, err := legacyx509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		strict, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return legacy, strict
	}
	for _, tc := range []struct {
		name         string
		mutateRoot   func(*legacyx509.Certificate)
		intermediate bool
		wantOK       bool
	}{
		{name: "valid intermediate", intermediate: true, wantOK: true},
		{name: "issuer not CA", mutateRoot: func(c *legacyx509.Certificate) { c.IsCA = false }},
		{name: "issuer cannot sign certificates", mutateRoot: func(c *legacyx509.Certificate) { c.KeyUsage = legacyx509.KeyUsageDigitalSignature }},
		{name: "path length exceeded", intermediate: true, mutateRoot: func(c *legacyx509.Certificate) { c.MaxPathLen, c.MaxPathLenZero = 0, true }},
		{name: "CA usage mismatch", mutateRoot: func(c *legacyx509.Certificate) {
			c.ExtKeyUsage = []legacyx509.ExtKeyUsage{legacyx509.ExtKeyUsageClientAuth}
		}},
		{name: "CA name constraint mismatch", mutateRoot: func(c *legacyx509.Certificate) {
			c.PermittedDNSDomainsCritical = true
			c.PermittedDNSDomains = []string{"allowed.example"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rootTemplate := &legacyx509.Certificate{
				SerialNumber: big.NewInt(1), Subject: legacypkix.Name{CommonName: "constraint-root"},
				NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
				IsCA: true, BasicConstraintsValid: true, KeyUsage: legacyx509.KeyUsageCertSign,
				SignatureAlgorithm: legacyx509.SHA256WithRSA,
			}
			if tc.mutateRoot != nil {
				tc.mutateRoot(rootTemplate)
			}
			root, _ := issue(rootTemplate, rootTemplate)
			parent := root
			var intermediate *x509.Certificate
			if tc.intermediate {
				parent, intermediate = issue(&legacyx509.Certificate{
					SerialNumber: big.NewInt(2), Subject: legacypkix.Name{CommonName: "constraint-intermediate"},
					NotBefore: root.NotBefore, NotAfter: root.NotAfter,
					IsCA: true, BasicConstraintsValid: true, KeyUsage: legacyx509.KeyUsageCertSign,
					SignatureAlgorithm: legacyx509.SHA1WithRSA,
				}, root)
			}
			_, peer := issue(&legacyx509.Certificate{
				SerialNumber: big.NewInt(3), Subject: legacypkix.Name{CommonName: "constraint-peer"},
				DNSNames: []string{"other.example"}, NotBefore: root.NotBefore, NotAfter: root.NotAfter,
				BasicConstraintsValid: true, KeyUsage: legacyx509.KeyUsageDigitalSignature,
				ExtKeyUsage:        []legacyx509.ExtKeyUsage{legacyx509.ExtKeyUsageServerAuth},
				SignatureAlgorithm: legacyx509.SHA1WithRSA,
			}, parent)
			config, err := newTLSConfig(&Profile{tlsInsecure: true, config: wire.ClientConfig{
				CA: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Raw}),
			}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			peers := []*x509.Certificate{peer}
			if intermediate != nil {
				peers = append(peers, intermediate)
			}
			err = config.VerifyConnection(tls.ConnectionState{PeerCertificates: peers})
			if (err == nil) != tc.wantOK {
				t.Fatalf("CA constraint result = %v; want success %t", err, tc.wantOK)
			}
		})
	}
}
