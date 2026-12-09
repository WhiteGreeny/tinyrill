package tls

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"math/big"
	"testing"
)

// RFC 3526, section 3: 2048-bit MODP group, independent of the implementation.
const testDHEGroup14 = "FFFFFFFFFFFFFFFFC90FDAA22168C234C4C6628B80DC1CD1" +
	"29024E088A67CC74020BBEA63B139B22514A08798E3404DDEF9519B3CD" +
	"3A431B302B0A6DF25F14374FE1356D6D51C245E485B576625E7EC6F44" +
	"C42E9A637ED6B0BFF5CB6F406B7EDEE386BFB5A899FA5AE9F24117C4" +
	"B1FE649286651ECE45B3DC2007CB8A163BF0598DA48361C55D39A6916" +
	"3FA8FD24CF5F83655D23DCA3AD961C62F356208552BB9ED5290770969" +
	"66D670C354E4ABC9804F1746C08CA18217C32905E462E36CE3BE39E77" +
	"2C180E86039B2783A2EC07A28FB5C55DF06F4C52C9DE2BCBF6955817" +
	"183995497CEA956AE515D2261898FA051015728E5A8AACAA68FFFFFFFFFFFFFFFF"

func TestDHEClientAgreementAndAuthentication(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p, ok := new(big.Int).SetString(testDHEGroup14, 16)
	if !ok || p.BitLen() != 2048 {
		t.Fatal("invalid test group")
	}
	g, serverPrivate := big.NewInt(2), big.NewInt(37)
	y := new(big.Int).Exp(g, serverPrivate, p)
	client := &clientHelloMsg{random: bytes.Repeat([]byte{1}, 32), supportedSignatureAlgorithms: []SignatureScheme{PKCS1WithSHA256}}
	server := &serverHelloMsg{random: bytes.Repeat([]byte{2}, 32)}
	cert := &x509.Certificate{PublicKey: &key.PublicKey}
	packet := func(prime, generator, public []byte) *serverKeyExchangeMsg {
		var params []byte
		for _, value := range [][]byte{prime, generator, public} {
			params = binary.BigEndian.AppendUint16(params, uint16(len(value)))
			params = append(params, value...)
		}
		signed := append(append(append([]byte{}, client.random...), server.random...), params...)
		digest := sha256.Sum256(signed)
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		params = binary.BigEndian.AppendUint16(params, uint16(PKCS1WithSHA256))
		params = binary.BigEndian.AppendUint16(params, uint16(len(sig)))
		return &serverKeyExchangeMsg{key: append(params, sig...)}
	}
	valid := packet(p.Bytes(), g.Bytes(), y.Bytes())
	ka := &dheRSAKeyAgreement{version: VersionTLS12}
	if err := ka.processServerKeyExchange(&Config{}, client, server, cert, valid); err != nil {
		t.Fatal(err)
	}
	secret, ckx, err := ka.generateClientKeyExchange(&Config{}, client, cert)
	if err != nil || ckx == nil || ka.bits != 2048 {
		t.Fatalf("no valid client exchange: %v", err)
	}
	if int(binary.BigEndian.Uint16(ckx.ciphertext)) != len(ckx.ciphertext)-2 {
		t.Fatal("client DH vector length is invalid")
	}
	clientPublic := new(big.Int).SetBytes(ckx.ciphertext[2:])
	expected := new(big.Int).Exp(clientPublic, serverPrivate, p).Bytes()
	if !bytes.Equal(secret, expected) {
		t.Fatal("client and server derived different premaster secrets")
	}

	badSignature := &serverKeyExchangeMsg{key: append([]byte{}, valid.key...)}
	badSignature.key[len(badSignature.key)-1] ^= 1
	for name, skx := range map[string]*serverKeyExchangeMsg{
		"bad signature":    badSignature,
		"truncated vector": {key: []byte{0, 3, 1}},
		"oversized vector": {key: []byte{2, 1}},
		"too small":        packet(big.NewInt(23).Bytes(), g.Bytes(), big.NewInt(8).Bytes()),
		"even modulus":     packet(new(big.Int).Sub(p, big.NewInt(1)).Bytes(), g.Bytes(), y.Bytes()),
		"zero public":      packet(p.Bytes(), g.Bytes(), []byte{0}),
		"unit public":      packet(p.Bytes(), g.Bytes(), []byte{1}),
		"order two public": packet(p.Bytes(), g.Bytes(), new(big.Int).Sub(p, big.NewInt(1)).Bytes()),
		"unit generator":   packet(p.Bytes(), []byte{1}, y.Bytes()),
	} {
		t.Run(name, func(t *testing.T) {
			attempt := &dheRSAKeyAgreement{version: VersionTLS12}
			if err := attempt.processServerKeyExchange(&Config{}, client, server, cert, skx); err == nil {
				t.Fatal("invalid DH exchange accepted")
			}
			if _, _, err := attempt.generateClientKeyExchange(&Config{}, client, cert); err == nil {
				t.Fatal("failed DH exchange retained client key material")
			}
		})
	}
}

func TestDHENotOfferedByDefault(t *testing.T) {
	for _, id := range defaultCipherSuites(true) {
		if id == TLS_DHE_RSA_WITH_AES_128_GCM_SHA256 || id == TLS_DHE_RSA_WITH_AES_256_GCM_SHA384 {
			t.Fatal("default TLS configuration enabled DHE compatibility")
		}
	}
}

func TestSHA1HandshakeOptInAndTLS13Restriction(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cert := &Certificate{PrivateKey: key}
	if _, err := selectSignatureScheme(VersionTLS12, cert, []SignatureScheme{PKCS1WithSHA1}); err == nil {
		t.Fatal("SHA1 handshake signing was enabled by default")
	}
	cert.InsecureAllowSHA1Signatures = true
	for _, peer := range [][]SignatureScheme{{PKCS1WithSHA1}, nil} {
		if got, err := selectSignatureScheme(VersionTLS12, cert, peer); err != nil || got != PKCS1WithSHA1 {
			t.Fatalf("legacy handshake signature unavailable: %v", err)
		}
	}
	if _, err := selectSignatureScheme(VersionTLS13, cert, []SignatureScheme{PKCS1WithSHA1}); err == nil {
		t.Fatal("SHA1 was enabled for TLS 1.3")
	}
	for _, allow := range []bool{false, true} {
		cfg := &Config{InsecureSkipVerify: true, MinVersion: VersionTLS12, InsecureAllowSHA1Signatures: allow}
		conn := Client(nil, cfg.Clone())
		hello, _, _, err := conn.makeClientHello()
		if err != nil {
			t.Fatal(err)
		}
		if slicesContains(hello.supportedSignatureAlgorithms, PKCS1WithSHA1) != allow {
			t.Fatal("SHA1 ClientHello policy was lost during cloning")
		}
	}
}
