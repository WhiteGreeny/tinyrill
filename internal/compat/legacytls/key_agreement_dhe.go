// Copyright 2026 tinyrill contributors.
// Use of this source code is governed by the BSD-style LICENSE in this directory.

package tls

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"math/big"

	"filippo.io/bigmod"
)

// RFC 5288. These client-only suites are never advertised by default.
const (
	TLS_DHE_RSA_WITH_AES_128_GCM_SHA256 uint16 = 0x009e
	TLS_DHE_RSA_WITH_AES_256_GCM_SHA384 uint16 = 0x009f
)

type dheRSAKeyAgreement struct {
	version            uint16
	signatureAlgorithm SignatureScheme
	bits               int
	preMasterSecret    []byte
	ckx                *clientKeyExchangeMsg
}

func dheRSAKA(version uint16) keyAgreement {
	return &dheRSAKeyAgreement{version: version}
}

func (*dheRSAKeyAgreement) generateServerKeyExchange(*Config, *Certificate, *clientHelloMsg, *serverHelloMsg) (*serverKeyExchangeMsg, error) {
	return nil, errors.New("tls: DHE compatibility is client-only")
}

func (*dheRSAKeyAgreement) processClientKeyExchange(*Config, *Certificate, *clientKeyExchangeMsg, uint16) ([]byte, error) {
	return nil, errors.New("tls: DHE compatibility is client-only")
}

func (ka *dheRSAKeyAgreement) processServerKeyExchange(config *Config, clientHello *clientHelloMsg, serverHello *serverHelloMsg, cert *x509.Certificate, skx *serverKeyExchangeMsg) error {
	if ka.version != VersionTLS12 {
		return errors.New("tls: DHE compatibility requires TLS 1.2")
	}
	if _, ok := cert.PublicKey.(*rsa.PublicKey); !ok {
		return errServerKeyExchange
	}

	// RFC 5246, 7.4.3: three uint16-length-prefixed integers followed by a
	// TLS 1.2 DigitallySigned structure. Bound sizes before big integer work.
	rest := skx.key
	pBytes, ok := readDHEVector(&rest)
	if !ok {
		return errServerKeyExchange
	}
	gBytes, ok := readDHEVector(&rest)
	if !ok {
		return errServerKeyExchange
	}
	yBytes, ok := readDHEVector(&rest)
	if !ok || len(rest) < 4 {
		return errServerKeyExchange
	}
	params := skx.key[:len(skx.key)-len(rest)]
	ka.signatureAlgorithm = SignatureScheme(binary.BigEndian.Uint16(rest))
	rest = rest[2:]
	sigLen := int(binary.BigEndian.Uint16(rest))
	if sigLen == 0 || sigLen != len(rest)-2 {
		return errServerKeyExchange
	}
	if !isSupportedSignatureAlgorithm(ka.signatureAlgorithm, clientHello.supportedSignatureAlgorithms) {
		return errors.New("tls: certificate used with invalid signature algorithm")
	}
	sigType, sigHash, err := typeAndHashFromSignatureScheme(ka.signatureAlgorithm)
	if err != nil {
		return err
	}
	if sigType != signaturePKCS1v15 && sigType != signatureRSAPSS {
		return errServerKeyExchange
	}
	signed := slicesConcat(clientHello.random, serverHello.random, params)
	if err := verifyHandshakeSignature(sigType, cert.PublicKey, sigHash, signed, rest[2:]); err != nil {
		return errors.New("tls: invalid signature on DHE parameters")
	}

	// Authenticate the parameters before expensive checks. Older OpenVPN
	// deployments use custom safe primes rather than RFC 7919 named groups.
	// A safe prime and 1 < g,Y < p-1 exclude the small subgroups. The finite
	// field is allowed down to 1024 bits only on the explicit insecure path.
	p := new(big.Int).SetBytes(pBytes)
	if p.BitLen() < 1024 || p.BitLen() > 4096 {
		return errors.New("tls: DHE modulus must be between 1024 and 4096 bits")
	}
	q := new(big.Int).Sub(p, big.NewInt(1))
	q.Rsh(q, 1)
	if p.Bit(0) == 0 || !p.ProbablyPrime(32) || !q.ProbablyPrime(32) {
		return errors.New("tls: DHE modulus is not a safe prime")
	}
	pMinusOne := new(big.Int).Sub(p, big.NewInt(1))
	for _, value := range [][]byte{gBytes, yBytes} {
		n := new(big.Int).SetBytes(value)
		if n.Cmp(big.NewInt(1)) <= 0 || n.Cmp(pMinusOne) >= 0 {
			return errors.New("tls: invalid DHE generator or public key")
		}
	}
	m, err := bigmod.NewModulus(pBytes)
	if err != nil {
		return errServerKeyExchange
	}
	g, err := bigmod.NewNat().SetBytes(gBytes, m)
	if err != nil {
		return errServerKeyExchange
	}
	y, err := bigmod.NewNat().SetBytes(yBytes, m)
	if err != nil {
		return errServerKeyExchange
	}

	// A fresh fixed-length exponent with 383 random bits exceeds the
	// discrete-log security of every supported field size.
	// Only public group validation uses math/big. Secret exponentiation is
	// constant-time through bigmod, with no reused private DH value.
	private := make([]byte, 48)
	defer clear(private)
	if _, err := io.ReadFull(config.rand(), private); err != nil {
		return err
	}
	private[0] |= 0x80
	public := bigmod.NewNat().Exp(g, private, m).Bytes(m)
	shared := bigmod.NewNat().Exp(y, private, m)
	if shared.IsZero() == 1 || shared.IsOne() == 1 || shared.IsMinusOne(m) == 1 {
		return errors.New("tls: invalid DHE shared secret")
	}
	// TLS 1.2 removes leading zero octets from the DH premaster secret.
	ka.preMasterSecret = bytes.TrimLeft(shared.Bytes(m), "\x00")
	public = bytes.TrimLeft(public, "\x00")
	ka.ckx = &clientKeyExchangeMsg{ciphertext: make([]byte, 2+len(public))}
	binary.BigEndian.PutUint16(ka.ckx.ciphertext, uint16(len(public)))
	copy(ka.ckx.ciphertext[2:], public)
	ka.bits = p.BitLen()
	return nil
}

func (ka *dheRSAKeyAgreement) generateClientKeyExchange(*Config, *clientHelloMsg, *x509.Certificate) ([]byte, *clientKeyExchangeMsg, error) {
	if ka.ckx == nil {
		return nil, nil, errors.New("tls: missing ServerKeyExchange message")
	}
	return ka.preMasterSecret, ka.ckx, nil
}

func readDHEVector(rest *[]byte) ([]byte, bool) {
	if len(*rest) < 2 {
		return nil, false
	}
	n := int(binary.BigEndian.Uint16(*rest))
	if n == 0 || n > 512 || n > len(*rest)-2 {
		return nil, false
	}
	value := (*rest)[2 : 2+n]
	*rest = (*rest)[2+n:]
	return value, true
}
