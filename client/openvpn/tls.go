package openvpn

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"

	legacyx509 "github.com/google/certificate-transparency-go/x509"
	"github.com/mythologyli/zju-connect/internal/authdiag"
	tls "github.com/mythologyli/zju-connect/internal/compat/legacytls"
)

// TLSCertProfile reports the effective policy after applying customer overrides.
func (p *Profile) TLSCertProfile() string {
	if p.tlsInsecure {
		return "insecure"
	}
	return "default"
}

func newTLSConfig(p *Profile, d *diagnostics) (*tls.Config, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(p.config.CA) {
		return nil, errors.New("parse openvpn ca certificate")
	}
	var legacyRoots *legacyx509.CertPool
	if p.tlsInsecure {
		legacyRoots = legacyx509.NewCertPool()
		remaining := p.config.CA
		for len(remaining) > 0 {
			block, rest := pem.Decode(remaining)
			if block == nil {
				break
			}
			remaining = rest
			if block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
				continue
			}
			// Use the same strictly parsed trust material as the default path.
			if _, err := x509.ParseCertificate(block.Bytes); err != nil {
				return nil, fmt.Errorf("parse openvpn ca certificate: %w", err)
			}
			cert, err := legacyx509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("parse openvpn ca certificate: %w", err)
			}
			legacyRoots.AddCert(cert)
		}
	}
	config := &tls.Config{
		MinVersion: tls.VersionTLS12,
		// OpenVPN identities are anchored to the profile's CA, without a DNS
		// hostname requirement. VerifyConnection performs the full CA check.
		InsecureSkipVerify: true,
		Renegotiation:      tls.RenegotiateFreelyAsClient,
	}
	if p.tlsInsecure {
		// Keep modern suites first, then the DHE-GCM and RSA-AES suites used
		// by older OpenVPN servers. RC4, 3DES and TLS 1.0/1.1 remain disabled.
		config.InsecureAllowSHA1Signatures = true
		for _, suite := range tls.CipherSuites() {
			if len(suite.SupportedVersions) > 0 && suite.SupportedVersions[0] != tls.VersionTLS13 {
				config.CipherSuites = append(config.CipherSuites, suite.ID)
			}
		}
		config.CipherSuites = append(config.CipherSuites,
			tls.TLS_DHE_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_DHE_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_RSA_WITH_AES_128_GCM_SHA256, tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
			tls.TLS_RSA_WITH_AES_128_CBC_SHA, tls.TLS_RSA_WITH_AES_256_CBC_SHA)
		config.CurvePreferences = []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384, tls.CurveP521}
	}
	config.VerifyConnection = func(state tls.ConnectionState) error {
		d.tlsState("tls_peer_certificate", "Received the server TLS certificate chain", state, false, false, nil)
		usedSHA1, err := verifyServerCertificates(state.PeerCertificates, roots, legacyRoots)
		if err != nil {
			d.tlsState("tls_certificate_rejected", "Server certificate verification failed", state, false, false, err)
			return err
		}
		d.tlsState("tls_certificate_verified", "Server certificate chain and server authentication usage verified", state, true, usedSHA1, nil)
		return nil
	}
	if len(p.config.Cert) > 0 {
		cert, err := tls.X509KeyPair(p.config.Cert, p.config.Key)
		if err != nil {
			return nil, fmt.Errorf("parse client certificate/key: %w", err)
		}
		config.Certificates = []tls.Certificate{cert}
		config.Certificates[0].InsecureAllowSHA1Signatures = p.tlsInsecure
	}
	return config, nil
}

// Prefer the current Go verifier. The compatibility verifier is used only for
// a SHA1-bearing chain, only after an explicit per-profile opt-in. It still
// verifies signatures, CA trust, validity, EKU, path length, name constraints
// and critical extensions; none of its Disable* switches are set.
func verifyServerCertificates(certs []*x509.Certificate, roots *x509.CertPool, legacyRoots *legacyx509.CertPool) (bool, error) {
	if len(certs) == 0 {
		return false, errors.New("openvpn server did not provide certificate")
	}
	if len(certs) > 16 {
		return false, errors.New("openvpn server certificate chain exceeds 16 certificates")
	}
	intermediates := x509.NewCertPool()
	for _, cert := range certs[1:] {
		intermediates.AddCert(cert)
	}
	_, err := certs[0].Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: intermediates,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err == nil {
		return false, nil
	}
	if legacyRoots == nil || !hasSHA1Certificate(certs) {
		return false, err
	}
	parsed := make([]*legacyx509.Certificate, len(certs))
	legacyIntermediates := legacyx509.NewCertPool()
	for i, cert := range certs {
		parsed[i], err = legacyx509.ParseCertificate(cert.Raw)
		if err != nil {
			return false, err
		}
		if i > 0 {
			legacyIntermediates.AddCert(parsed[i])
		}
	}
	chains, err := parsed[0].Verify(legacyx509.VerifyOptions{
		Roots: legacyRoots, Intermediates: legacyIntermediates,
		KeyUsages: []legacyx509.ExtKeyUsage{legacyx509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return false, err
	}
	// The CT parser understands extensions outside crypto/x509's supported
	// subset. Do not silently relax the standard parser's critical-extension
	// rules when taking the SHA1 compatibility path.
	for _, chain := range chains {
		valid := true
		for _, cert := range chain {
			strict, parseErr := x509.ParseCertificate(cert.Raw)
			if parseErr != nil {
				return false, parseErr
			}
			if len(strict.UnhandledCriticalExtensions) != 0 {
				valid = false
				break
			}
		}
		if valid {
			return true, nil
		}
	}
	return false, x509.UnhandledCriticalExtension{}
}

func hasSHA1Certificate(certs []*x509.Certificate) bool {
	for _, cert := range certs {
		if cert.SignatureAlgorithm == x509.SHA1WithRSA || cert.SignatureAlgorithm == x509.ECDSAWithSHA1 {
			return true
		}
	}
	return false
}

func tlsMetadata(state tls.ConnectionState, verified, usedSHA1 bool) authdiag.OpenVPNTLS {
	result := authdiag.OpenVPNTLS{
		Version: tls.VersionName(state.Version), CipherSuite: tls.CipherSuiteName(state.CipherSuite),
		HandshakeComplete: state.HandshakeComplete, CertificateVerified: verified,
		SHA1Accepted: usedSHA1, DHEBits: state.DHEBits,
	}
	for depth, cert := range state.PeerCertificates {
		if depth >= 16 {
			break
		}
		bits := 0
		switch key := cert.PublicKey.(type) {
		case *rsa.PublicKey:
			bits = key.N.BitLen()
		case *ecdsa.PublicKey:
			bits = key.Curve.Params().BitSize
		case ed25519.PublicKey:
			bits = len(key) * 8
		}
		fingerprint := sha256.Sum256(cert.Raw)
		result.Certificates = append(result.Certificates, authdiag.OpenVPNCertificate{
			Depth: depth, SignatureAlgorithm: cert.SignatureAlgorithm.String(),
			PublicKeyAlgorithm: cert.PublicKeyAlgorithm.String(), KeyBits: bits,
			SHA256: hex.EncodeToString(fingerprint[:]), NotBefore: cert.NotBefore.UTC(), NotAfter: cert.NotAfter.UTC(),
		})
	}
	return result
}
