package instance

import (
	"context"
	"crypto/tls"
	"errors"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/credentials"
	"github.com/mythologyli/zju-connect/internal/securefile"
	"golang.org/x/crypto/pkcs12"
)

// LoadMaterial allows foreground and managed frontends to use the same
// certificate/secret inputs without prompting on an invisible worker console.
func LoadMaterial(ctx context.Context, p configs.Profile, prompt credentials.Prompt) (Material, error) {
	var material Material
	var err error
	if p.Auth.TOTPSecretFile != "" {
		material.TOTP, err = ReadSecret(p.Auth.TOTPSecretFile)
		if err != nil {
			return material, err
		}
	}
	if p.Auth.CertificateFile != "" {
		data, err := securefile.ReadLimited(p.Auth.CertificateFile, 4<<20)
		if err != nil {
			return material, err
		}
		defer clear(data)
		var password string
		if p.Auth.CertificatePasswordFile != "" {
			password, err = ReadSecret(p.Auth.CertificatePasswordFile)
		} else {
			password, err = prompt(ctx, "Client certificate password (empty if none):")
		}
		if err != nil {
			return material, err
		}
		key, cert, err := pkcs12.Decode(data, password)
		if err != nil {
			return material, errors.New("cannot decrypt client PKCS#12 certificate")
		}
		material.Certificate = tls.Certificate{Certificate: [][]byte{cert.Raw}, PrivateKey: key, Leaf: cert}
	}
	return material, nil
}
