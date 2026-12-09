// Package openvpn adapts an OpenVPN client to tinyrill's userspace L3 tunnel.
package openvpn

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	wire "github.com/mythologyli/zju-connect/internal/ovpnwire"
	"github.com/mythologyli/zju-connect/internal/securefile"
)

const maxProfileBytes = 4 << 20
const maxProfileWarnings = 64

// Warning contains only a validated option name and fixed diagnostic text.
// Option arguments and inline contents may contain secrets and are never kept.
type Warning struct {
	Line    int
	Option  string
	Reason  string
	Applied bool
}

func (w Warning) String() string {
	if w.Applied {
		return fmt.Sprintf("ovpn line %d: using %s (%s)", w.Line, w.Option, w.Reason)
	}
	return fmt.Sprintf("ovpn line %d: ignoring %s (%s)", w.Line, w.Option, w.Reason)
}

// Profile is a validated, bounded subset of a client .ovpn file. Host routes
// and host DNS settings are deliberately never applied.
type Profile struct {
	config            wire.ClientConfig
	Network           string
	AuthUserPass      bool
	AuthFile          string
	MTU               uint32
	Ignored           []string
	Warnings          []Warning
	WarningsTruncated bool
	dns               []string
	framing           packetFraming
	compressionPolicy string
	tlsInsecure       bool
}

func (p *Profile) Server() string {
	return net.JoinHostPort(p.config.RemoteHost, strconv.Itoa(int(p.config.RemotePort)))
}
func (p *Profile) Username() string     { return p.config.Username }
func (p *Profile) HasCertificate() bool { return len(p.config.Cert) > 0 }

// LoadOptions contains per-customer settings supplied outside the .ovpn file.
type LoadOptions struct {
	// Nil preserves tls-cert-profile from the file. An explicit true enables
	// legacy TLS compatibility; false selects the default policy. Both retain
	// certificate-chain and server-authentication verification.
	Insecure *bool
}

// Load reads certificates now, so config-check can reject unusable material
// before any socket or credential store is opened. Only the auth-file username
// is retained; passwords are read again on login.
func Load(path string) (*Profile, error) {
	return LoadWithOptions(path, LoadOptions{})
}

// LoadWithOptions applies customer overrides before validating the profile.
func LoadWithOptions(path string, options LoadOptions) (*Profile, error) {
	data, err := securefile.ReadLimited(path, maxProfileBytes)
	if err != nil {
		return nil, fmt.Errorf("read ovpn_file: %w", err)
	}
	defer clear(data)
	return parseWithOptions(data, filepath.Dir(path), options)
}

func parse(data []byte, base string) (*Profile, error) {
	return parseWithOptions(data, base, LoadOptions{})
}

func parseWithOptions(data []byte, base string, options LoadOptions) (*Profile, error) {
	if len(data) == 0 || len(data) > maxProfileBytes || bytes.IndexByte(data, 0) >= 0 {
		return nil, errors.New("ovpn file is empty, oversized, or contains NUL")
	}
	p := &Profile{Network: "udp", MTU: 1400, config: wire.ClientConfig{
		Proto: "udp", Dev: "tun", RemotePort: 1194, Cipher: wire.CipherAES256GCM,
		Auth: wire.AuthSHA1, DataCiphers: []string{wire.CipherAES256GCM, wire.CipherAES128GCM, wire.CipherChaCha20Poly1305},
		PingInterval: 10 * time.Second, PingRestart: 120 * time.Second,
		// Our adapter handles LZO framing and the local compression policy.
		// Keep the wire engine's own compressor/decompressor disabled.
	}}
	if options.Insecure != nil {
		p.tlsInsecure = *options.Insecure
	}
	seen := map[string]bool{}
	inlineRequired := map[string]bool{}
	inlineSeen := map[string]bool{}
	var remote []string
	var clientMode bool
	scanner := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	scanner.Buffer(make([]byte, 4096), 64<<10)
	line := 0
	for scanner.Scan() {
		line++
		text := strings.TrimSpace(scanner.Text())
		if text == "" || strings.HasPrefix(text, "#") || strings.HasPrefix(text, ";") {
			continue
		}
		fail := func(reason string) error { return fmt.Errorf("ovpn line %d: %s", line, reason) }
		if strings.HasPrefix(text, "<") {
			name := strings.TrimSuffix(strings.TrimPrefix(text, "<"), ">")
			if text != "<"+name+">" || !validOptionName(name) {
				return nil, fail("invalid inline block")
			}
			materialBlock := materialOption(name)
			if !materialBlock {
				if reason := unsupportedConnectionOption(name); reason != "" {
					return nil, fail("unsupported inline " + name + ": " + reason)
				}
			}
			if materialBlock && seen[name] {
				return nil, fail("duplicate " + name)
			}
			startLine := line
			var content strings.Builder
			closed := false
			for scanner.Scan() {
				line++
				if strings.TrimSpace(scanner.Text()) == "</"+name+">" {
					closed = true
					break
				}
				if materialBlock {
					content.WriteString(scanner.Text())
					content.WriteByte('\n')
				}
			}
			if !closed {
				return nil, fail("unclosed " + name + " block")
			}
			if !materialBlock {
				p.warn(startLine, "<"+name+">", "unsupported inline block; contents not applied")
				continue
			}
			material := []byte(content.String())
			if len(bytes.TrimSpace(material)) == 0 {
				return nil, fail("empty " + name + " block")
			}
			p.setMaterial(name, material)
			seen[name] = true
			inlineSeen[name] = true
			continue
		}
		fields, err := splitLine(text)
		if err != nil {
			return nil, fail("invalid quoting or escape")
		}
		if len(fields) == 0 {
			continue
		}
		name, args := strings.TrimPrefix(fields[0], "--"), fields[1:]
		// OpenVPN's optional-directive wrapper still contains a real option.
		// Parse it normally so supported settings apply and identity checks
		// cannot disappear behind a generic setenv warning.
		if name == "setenv" && len(args) > 0 && args[0] == "opt" {
			if len(args) < 2 {
				return nil, fail("setenv opt requires an option")
			}
			name, args = strings.TrimPrefix(args[1], "--"), args[2:]
		}
		if !validOptionName(name) {
			return nil, fail("invalid option name")
		}
		if name == "dhcp-option" && len(args) > 0 && args[0] == "DNS" {
			if len(args) != 2 || net.ParseIP(args[1]).To4() == nil {
				return nil, fail("dhcp-option DNS requires an IPv4 address")
			}
			if len(p.dns) < 2 && !contains(p.dns, args[1]) {
				p.dns = append(p.dns, args[1])
			}
			continue
		}
		if isHostOption(name) {
			p.warn(line, name, "host settings and runtime behavior are managed outside this OpenVPN profile")
			continue
		}
		if materialOption(name) {
			if len(args) < 1 || len(args) > 2 || (len(args) == 2 && name != "tls-auth") {
				return nil, fail("invalid " + name + " arguments")
			}
			if len(args) == 2 {
				if seen["key-direction"] && p.config.KeyDirection != args[1] {
					return nil, fail("conflicting key-direction")
				}
				p.config.KeyDirection = args[1]
				seen["key-direction"] = true
			}
			if args[0] == "[inline]" {
				inlineRequired[name] = true
				continue
			}
			if seen[name] {
				return nil, fail("duplicate " + name)
			}
			material, err := securefile.ReadLimited(relativePath(base, args[0]), maxProfileBytes)
			if err != nil {
				return nil, fail("cannot read " + name + " file")
			}
			if len(bytes.TrimSpace(material)) == 0 {
				return nil, fail("empty " + name + " file")
			}
			p.setMaterial(name, material)
			seen[name] = true
			continue
		}
		if name == "key-direction" && seen[name] && len(args) == 1 && p.config.KeyDirection == args[0] {
			continue
		}
		if name == "remote" && seen[name] {
			p.warn(line, name, "additional remote skipped; only the first remote is used")
			continue
		}
		if name == "ncp-ciphers" {
			name = "data-ciphers"
		}
		if seen[name] {
			return nil, fail("duplicate " + name)
		}
		seen[name] = true
		count := func(n int) bool { return len(args) == n }
		switch name {
		case "client", "tls-client":
			if !count(0) {
				return nil, fail("invalid " + name + " arguments")
			}
			clientMode = true
		case "dev", "dev-type":
			if !count(1) || args[0] != "tun" {
				return nil, fail("only dev tun is supported")
			}
		case "remote":
			if len(args) < 1 || len(args) > 3 {
				return nil, fail("remote requires host, optional port and protocol")
			}
			remote = args
		case "port", "rport":
			if !count(1) {
				return nil, fail("invalid port")
			}
			v, err := number(args[0], 1, 65535)
			if err != nil {
				return nil, fail("invalid port")
			}
			p.config.RemotePort = uint16(v)
		case "proto":
			if !count(1) || !p.setProto(args[0]) {
				return nil, fail("unsupported proto")
			}
		case "auth-user-pass":
			if len(args) > 1 {
				return nil, fail("invalid auth-user-pass arguments")
			}
			p.AuthUserPass = true
			if len(args) == 1 {
				p.AuthFile = relativePath(base, args[0])
			}
		case "remote-cert-tls":
			if !count(1) || args[0] != "server" {
				return nil, fail("remote-cert-tls must be server")
			}
		case "tls-cert-profile":
			if !count(1) || args[0] != "insecure" {
				return nil, fail("only tls-cert-profile insecure is supported; omit it to use the default certificate policy")
			}
			if options.Insecure != nil && !*options.Insecure {
				p.warn(line, name, "overridden by YAML openvpn.insecure: false; using the default TLS policy")
				continue
			}
			p.tlsInsecure = true
			if len(p.Warnings) < maxProfileWarnings {
				p.Warnings = append(p.Warnings, Warning{Line: line, Option: name, Applied: true,
					Reason: "insecure: enables SHA1 certificate signatures and legacy TLS key exchange; CA verification remains required"})
			} else {
				p.WarningsTruncated = true
			}
		case "cipher", "auth", "data-ciphers", "data-ciphers-fallback", "key-direction":
			if !count(1) {
				return nil, fail("invalid " + name + " arguments")
			}
			switch name {
			case "cipher":
				p.config.Cipher = strings.ToUpper(args[0])
			case "auth":
				p.config.Auth = strings.ToUpper(args[0])
			case "data-ciphers":
				p.config.DataCiphers = strings.Split(strings.ToUpper(args[0]), ":")
			case "data-ciphers-fallback":
				p.config.FallbackCipher = strings.ToUpper(args[0])
			case "key-direction":
				p.config.KeyDirection = args[0]
			}
		case "ping", "ping-restart", "tran-window":
			if !count(1) {
				return nil, fail("invalid " + name + " arguments")
			}
			v, err := number(args[0], 0, 86400)
			if err != nil {
				return nil, fail("invalid " + name + " interval")
			}
			switch name {
			case "ping":
				p.config.PingInterval = time.Duration(v) * time.Second
			case "ping-restart":
				p.config.PingRestart = time.Duration(v) * time.Second
			case "tran-window":
				p.config.TransitionWindow = time.Duration(v) * time.Second
				p.config.TransitionWindowSet = true
			}
		case "keepalive":
			if !count(2) {
				return nil, fail("keepalive requires two intervals")
			}
			a, errA := number(args[0], 1, 86400)
			b, errB := number(args[1], 1, 86400)
			if errA != nil || errB != nil || b <= a {
				return nil, fail("invalid keepalive intervals")
			}
			p.config.PingInterval, p.config.PingRestart = time.Duration(a)*time.Second, time.Duration(b)*time.Second
		case "tun-mtu":
			if !count(1) {
				return nil, fail("invalid tun-mtu")
			}
			v, err := number(args[0], 576, 1500)
			if err != nil {
				return nil, fail("tun-mtu must be between 576 and 1500")
			}
			p.MTU = uint32(v)
		case "allow-compression":
			if !count(1) || (args[0] != "no" && args[0] != "asym" && args[0] != "yes") {
				return nil, fail("allow-compression requires no, asym, or yes")
			}
			p.compressionPolicy = args[0]
		case "comp-lzo":
			framing, err := compLZOFraming(args)
			if err != nil {
				return nil, fail(err.Error())
			}
			p.framing = framing
		case "compress":
			return nil, fail("compress framing is not supported")
		case "reneg-sec", "reneg-bytes", "reneg-pkts":
			if !count(1) || args[0] != "0" {
				return nil, fail("only " + name + " 0 is supported; server-initiated rekey remains enabled")
			}
		default:
			if reason := unsupportedConnectionOption(name); reason != "" {
				return nil, fail("unsupported option " + name + ": " + reason)
			}
			delete(seen, name)
			p.warn(line, name, "unsupported option; not applied")
		}
	}
	if scanner.Err() != nil {
		return nil, errors.New("ovpn line exceeds size limit")
	}
	for name := range inlineRequired {
		if !inlineSeen[name] {
			return nil, fmt.Errorf("ovpn is missing inline %s material", name)
		}
	}
	if !clientMode || len(remote) == 0 {
		return nil, errors.New("ovpn requires client (or tls-client) and one remote")
	}
	host := strings.TrimSuffix(strings.TrimPrefix(remote[0], "["), "]")
	if host == "" || strings.ContainsAny(host, "/\\@?# \t\r\n") {
		return nil, errors.New("invalid ovpn remote host")
	}
	if strings.Contains(host, ":") && net.ParseIP(host) == nil {
		return nil, errors.New("remote port must be a separate argument")
	}
	p.config.RemoteHost = strings.ToLower(strings.TrimSuffix(host, "."))
	if len(remote) >= 2 {
		v, err := number(remote[1], 1, 65535)
		if err != nil {
			return nil, errors.New("invalid ovpn remote port")
		}
		p.config.RemotePort = uint16(v)
	}
	if len(remote) == 3 && !p.setProto(remote[2]) {
		return nil, errors.New("unsupported ovpn remote protocol")
	}
	if p.AuthFile != "" {
		user, _, err := readAuthFile(p.AuthFile)
		if err != nil {
			return nil, err
		}
		p.config.Username = user
	}
	if seen["cipher"] && !seen["data-ciphers-fallback"] {
		p.config.FallbackCipher = p.config.Cipher
	}
	// Legacy exports often contain only cipher. Include that explicit choice
	// in negotiation too, unless the user supplied a data-ciphers restriction.
	if seen["cipher"] && !seen["data-ciphers"] && !contains(p.config.DataCiphers, p.config.Cipher) {
		p.config.DataCiphers = append(p.config.DataCiphers, p.config.Cipher)
	}
	p.framing = p.framing.withPolicy(p.compressionPolicy)
	if p.compressionPolicy == "no" {
		p.config.PeerInfo = map[string]string{"IV_LZO_STUB": "1"}
	} else {
		p.config.PeerInfo = map[string]string{"IV_LZO": "1"}
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Profile) validate() error {
	config := p.config
	if p.AuthUserPass && config.Username == "" {
		config.Username = "pending-user"
	}
	if err := config.Prepare(); err != nil {
		return errors.New("invalid ovpn crypto, key material, or authentication configuration")
	}
	for _, cipher := range append(append([]string{}, config.DataCiphers...), config.FallbackCipher) {
		if cipher != "" && !supportedCipher(cipher) {
			return errors.New("unsupported ovpn data cipher")
		}
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(config.CA) {
		return errors.New("invalid ovpn CA certificate")
	}
	if len(config.Cert) > 0 {
		if _, err := tls.X509KeyPair(config.Cert, config.Key); err != nil {
			return errors.New("invalid ovpn certificate/key pair; encrypted private keys are not supported")
		}
	}
	if p.tlsInsecure {
		if _, err := newTLSConfig(p, nil); err != nil {
			return errors.New("invalid ovpn certificate material for insecure TLS compatibility")
		}
	}
	return nil
}

func supportedCipher(cipher string) bool {
	switch cipher {
	case wire.CipherAES128GCM, wire.CipherAES192GCM, wire.CipherAES256GCM, wire.CipherAES128CBC, wire.CipherAES192CBC, wire.CipherAES256CBC, wire.CipherChaCha20Poly1305:
		return true
	}
	return false
}

func (p *Profile) setProto(value string) bool {
	switch value {
	case "udp", "udp4", "udp6":
		p.Network, p.config.Proto = value, "udp"
	case "tcp", "tcp-client":
		p.Network, p.config.Proto = "tcp", "tcp"
	case "tcp4", "tcp4-client":
		p.Network, p.config.Proto = "tcp4", "tcp"
	case "tcp6", "tcp6-client":
		p.Network, p.config.Proto = "tcp6", "tcp"
	default:
		return false
	}
	return true
}

func materialOption(name string) bool {
	switch name {
	case "ca", "cert", "key", "tls-auth", "tls-crypt", "tls-crypt-v2":
		return true
	}
	return false
}
func (p *Profile) setMaterial(name string, data []byte) {
	switch name {
	case "ca":
		p.config.CA = data
	case "cert":
		p.config.Cert = data
	case "key":
		p.config.Key = data
	case "tls-auth":
		p.config.TLSAuth = data
	case "tls-crypt":
		p.config.TLSCrypt = data
	case "tls-crypt-v2":
		p.config.TLSCryptV2 = data
	}
}

func isHostOption(name string) bool {
	switch name {
	case "pull", "nobind", "persist-key", "persist-tun", "auth-nocache", "resolv-retry", "verb", "mute", "mute-replay-warnings", "explicit-exit-notify", "route", "route-ipv6", "route-gateway", "route-metric", "route-delay", "route-nopull", "route-noexec", "redirect-gateway", "redirect-private", "block-outside-dns", "register-dns", "dhcp-option", "topology":
		return true
	}
	return false
}

func (p *Profile) warn(line int, option, reason string) {
	if contains(p.Ignored, option) {
		return
	}
	if len(p.Warnings) == maxProfileWarnings {
		p.WarningsTruncated = true
		return
	}
	p.Ignored = append(p.Ignored, option)
	p.Warnings = append(p.Warnings, Warning{Line: line, Option: option, Reason: reason})
}

// Most unimplemented options can be skipped with a warning. These known
// connection/identity requirements must not silently become defaults instead.
func unsupportedConnectionOption(name string) string {
	switch name {
	case "tls-timeout", "tls-exit", "tls-export-cert":
		return "" // Timing and diagnostic export, not peer verification.
	case "ca", "cert", "key", "auth-user-pass", "askpass", "pkcs12", "capath", "cryptoapicert", "peer-fingerprint", "crl-verify", "ns-cert-type", "x509-username-field", "extra-certs", "plugin", "auth-token", "auth-token-user", "auth-gen-token", "auth-gen-token-secret", "auth-user-pass-verify", "auth-user-pass-optional", "static-challenge":
		return "the configured authentication or certificate requirement cannot be applied"
	case "secret", "comp-lzo", "compress", "fragment", "keysize", "ncp-disable", "compat-mode", "allow-compression":
		return "the configured encryption or packet format cannot be applied"
	case "connection", "config", "cd", "mode", "tls-server", "server", "server-bridge", "ifconfig", "http-proxy", "http-proxy-user-pass", "socks-proxy":
		return "the configured connection setup cannot be applied"
	case "reneg-sec", "reneg-bytes", "reneg-pkts":
		return "the configured client-initiated rekey limit cannot be applied"
	}
	for _, prefix := range []string{"tls-", "verify-", "remote-cert-", "pkcs11-"} {
		if strings.HasPrefix(name, prefix) {
			return "the configured authentication or TLS requirement cannot be applied"
		}
	}
	return ""
}
func validOptionName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, c := range name {
		if c != '-' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}
func relativePath(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}
func number(text string, min, max int) (int, error) {
	v, err := strconv.Atoi(text)
	if err != nil || v < min || v > max {
		return 0, errors.New("out of range")
	}
	return v, nil
}

func readAuthFile(path string) (string, string, error) {
	data, err := securefile.ReadLimited(path, 8196)
	if err != nil {
		return "", "", errors.New("cannot read ovpn auth-user-pass file")
	}
	defer clear(data)
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
	if len(lines) != 2 || len(lines[0]) == 0 || len(lines[0]) > 4096 || len(lines[1]) == 0 || len(lines[1]) > 4096 || strings.ContainsAny(lines[0]+lines[1], "\r\x00") {
		return "", "", errors.New("ovpn auth-user-pass file must contain username and password on two non-empty lines")
	}
	return lines[0], lines[1], nil
}

// splitLine supports the quoting used by exported .ovpn files. It does not
// expand variables, execute commands, or follow include/config directives.
func splitLine(line string) ([]string, error) {
	var fields []string
	var word strings.Builder
	var quote rune
	started := false
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if c == '\\' {
			if i+1 == len(runes) {
				return nil, errors.New("trailing escape")
			}
			next := runes[i+1]
			if next == '\\' || next == '"' || next == '\'' || unicode.IsSpace(next) {
				word.WriteRune(next)
				i++
			} else {
				word.WriteRune(c)
			}
			started = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				word.WriteRune(c)
			}
			continue
		}
		if (c == '#' || c == ';') && !started {
			break
		}
		if c == '"' || c == '\'' {
			quote = c
			started = true
			continue
		}
		if unicode.IsSpace(c) {
			if started {
				fields = append(fields, word.String())
				word.Reset()
				started = false
			}
			continue
		}
		word.WriteRune(c)
		started = true
	}
	if quote != 0 {
		return nil, errors.New("unclosed quote")
	}
	if started {
		fields = append(fields, word.String())
	}
	return fields, nil
}
