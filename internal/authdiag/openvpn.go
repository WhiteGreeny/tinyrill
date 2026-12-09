package authdiag

import "time"

// OpenVPNEvent contains selected connection metadata, never a TLS record,
// control message, credential, certificate, key or application packet.
type OpenVPNEvent struct {
	Stage            string          `json:"stage"`
	Message          string          `json:"message"`
	ElapsedMS        int64           `json:"elapsed_ms"`
	StageElapsedMS   int64           `json:"stage_elapsed_ms"`
	SetupRemainingMS *int64          `json:"setup_remaining_ms,omitempty"`
	Network          string          `json:"network,omitempty"`
	Remote           string          `json:"remote,omitempty"`
	Local            string          `json:"local,omitempty"`
	Configuration    *OpenVPNConfig  `json:"configuration,omitempty"`
	Packet           *OpenVPNPacket  `json:"packet,omitempty"`
	Traffic          OpenVPNTraffic  `json:"traffic"`
	Tunnel           *OpenVPNTunnel  `json:"tunnel,omitempty"`
	TLS              *OpenVPNTLS     `json:"tls,omitempty"`
	Failure          *OpenVPNFailure `json:"failure,omitempty"`
	TransportFailure *OpenVPNFailure `json:"first_transport_failure,omitempty"`
}

type OpenVPNConfig struct {
	TLSCertProfile    string   `json:"tls_cert_profile"`
	TLSMinVersion     string   `json:"tls_min_version"`
	PasswordAuth      bool     `json:"password_auth"`
	ClientCertificate bool     `json:"client_certificate"`
	ControlProtection string   `json:"control_protection"`
	KeyDirection      string   `json:"key_direction,omitempty"`
	Cipher            string   `json:"cipher"`
	DataCiphers       []string `json:"data_ciphers,omitempty"`
	FallbackCipher    string   `json:"fallback_cipher,omitempty"`
	AuthDigest        string   `json:"auth_digest"`
	Compression       string   `json:"compression"`
	CompressionPolicy string   `json:"compression_policy"`
	MTU               uint32   `json:"mtu"`
}

type OpenVPNTLS struct {
	Version             string               `json:"version"`
	CipherSuite         string               `json:"cipher_suite"`
	HandshakeComplete   bool                 `json:"handshake_complete"`
	CertificateVerified bool                 `json:"certificate_verified"`
	SHA1Accepted        bool                 `json:"sha1_accepted"`
	DHEBits             int                  `json:"dhe_bits,omitempty"`
	Certificates        []OpenVPNCertificate `json:"certificates,omitempty"`
}

type OpenVPNCertificate struct {
	Depth              int       `json:"depth"`
	SignatureAlgorithm string    `json:"signature_algorithm"`
	PublicKeyAlgorithm string    `json:"public_key_algorithm"`
	KeyBits            int       `json:"key_bits"`
	SHA256             string    `json:"sha256"`
	NotBefore          time.Time `json:"not_before"`
	NotAfter           time.Time `json:"not_after"`
}

type OpenVPNPacket struct {
	Direction string `json:"direction"`
	Opcode    string `json:"opcode"`
	KeyID     uint8  `json:"key_id"`
	Bytes     int    `json:"bytes"`
	Count     uint64 `json:"count_for_opcode"`
}

// These counters describe transport packets, before authentication/decryption.
// A received packet is not evidence that the peer has been authenticated.
type OpenVPNTraffic struct {
	SentPackets        uint64 `json:"sent_packets"`
	ReceivedPackets    uint64 `json:"received_packets"`
	SentBytes          uint64 `json:"sent_bytes"`
	ReceivedBytes      uint64 `json:"received_bytes"`
	HardResetSends     uint64 `json:"hard_reset_sends"`
	HardResetRetries   uint64 `json:"hard_reset_retries"`
	ReadErrors         uint64 `json:"read_errors"`
	WriteErrors        uint64 `json:"write_errors"`
	KeepaliveSends     uint64 `json:"keepalive_sends"`
	LastReceiveAgoMS   *int64 `json:"last_receive_ago_ms,omitempty"`
	LastSentOpcode     string `json:"last_sent_opcode,omitempty"`
	LastReceivedOpcode string `json:"last_received_opcode,omitempty"`
}

type OpenVPNTunnel struct {
	IPv4           string   `json:"ipv4"`
	DNS            []string `json:"dns,omitempty"`
	Cipher         string   `json:"cipher"`
	Compression    string   `json:"compression"`
	PingSeconds    int64    `json:"ping_seconds"`
	RestartSeconds int64    `json:"restart_seconds"`
	PushedRoutes   int      `json:"pushed_routes"`
}

// Failure strings are generated from fixed vocabulary or typed OS/TLS errors.
// ErrorTypes and Steps preserve useful context without copying server prose.
type OpenVPNFailure struct {
	Stage      string   `json:"stage"`
	Code       string   `json:"code"`
	Message    string   `json:"message"`
	Operation  string   `json:"operation,omitempty"`
	Syscall    string   `json:"syscall,omitempty"`
	OSCode     *uint64  `json:"os_code,omitempty"`
	TLSAlert   *uint64  `json:"tls_alert,omitempty"`
	ErrorTypes []string `json:"error_types,omitempty"`
	Steps      []string `json:"steps,omitempty"`
}
