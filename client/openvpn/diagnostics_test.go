package openvpn

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/internal/authdiag"
	vpntls "github.com/mythologyli/zju-connect/internal/compat/legacytls"
	wire "github.com/mythologyli/zju-connect/internal/ovpnwire"
	"github.com/mythologyli/zju-connect/internal/testcert"
)

func TestOpenVPNFailureDetailsWithoutServerSecrets(t *testing.T) {
	tests := []struct {
		name, code, stage string
		err               error
	}{
		{"account rejection", "authentication_rejected", "authentication", errors.New("openvpn authentication failed: AUTH_FAILED,SECRET_MARKER")},
		{"tls-auth HMAC", "control_authentication_failed", "control", errors.New("tls-auth authentication failed")},
		{"tls-crypt HMAC", "control_authentication_failed", "control", errors.New("tls-crypt authentication failed")},
		{"CBC HMAC", "data_authentication_failed", "data", errors.New("openvpn CBC data packet HMAC authentication failed")},
		{"AEAD", "data_authentication_failed", "data", errors.New("cipher: message authentication failed")},
		{"unknown CA", "certificate_unknown_authority", "certificate", fmt.Errorf("openvpn tls handshake: %w", x509.UnknownAuthorityError{})},
		{"certificate validity", "certificate_time_invalid", "certificate", x509.CertificateInvalidError{Reason: x509.Expired, Detail: "SECRET_MARKER"}},
		{"TLS alert", "tls_alert", "tls", fmt.Errorf("openvpn tls handshake: %w", &net.OpError{Op: "remote error", Err: vpntls.AlertError(40)})},
		{"DH size", "tls_dhe_size_unsupported", "tls", fmt.Errorf("openvpn tls handshake: %w", errors.New("tls: DHE modulus must be between 1024 and 4096 bits"))},
		{"socket error", "socket_error", "server_reset", fmt.Errorf("read hard reset response after 3 retransmits: %w", &net.OpError{Op: "read", Net: "udp", Err: &os.SyscallError{Syscall: "wsarecv", Err: syscall.Errno(10054)}})},
		{"key exchange EOF", "peer_closed", "key_exchange", fmt.Errorf("read key method 2 server record: %w", io.EOF)},
		{"push timeout", "timeout", "server_push", fmt.Errorf("read push reply: %w", context.DeadlineExceeded)},
		{"cipher mismatch", "no_common_data_cipher", "cipher", fmt.Errorf("negotiate data cipher: %w", errors.New("no common data cipher between client [AES-256-CBC] and server [SECRET_MARKER]"))},
		{"invalid push", "invalid_push_reply", "handshake", errors.New("unexpected openvpn push message SECRET_MARKER")},
		{"unknown control message", "unclassified_error", "handshake", errors.New("server control token SECRET_MARKER")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := protocolError("handshake", tt.err)
			f := describeFailure("handshake", err)
			data, marshalErr := json.Marshal(f)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			if f.Code != tt.code || f.Stage != tt.stage {
				t.Fatalf("unexpected classification: %s", data)
			}
			if bytes.Contains(data, []byte("SECRET_MARKER")) || strings.Contains(err.Error(), "SECRET_MARKER") {
				t.Fatal("server text leaked into diagnostic or terminal error")
			}
			if errors.Is(err, client.ErrAuthenticationRejected) != (tt.code == "authentication_rejected") {
				t.Fatal("packet integrity failure was confused with account authentication")
			}
			if !errors.Is(err, tt.err) {
				t.Fatal("original typed error was lost")
			}
			if tt.code == "socket_error" && (f.OSCode == nil || *f.OSCode != 10054 || f.Operation != "read" || f.Syscall != "wsarecv") {
				t.Fatal("socket failure lost its numeric code or operation")
			}
			if tt.code == "tls_alert" && (f.TLSAlert == nil || *f.TLSAlert != 40 || f.Message != "tls: handshake failure") {
				t.Fatal("TLS alert lost its type or reason")
			}
		})
	}
}

func TestOpenVPNConnectDiagnosticIncludesFailureAndOmitsCredentials(t *testing.T) {
	ca, _, _ := testcert.Client(t)
	p, err := parse([]byte("client\nremote vpn.example 1194 udp\nauth-user-pass\n"+inline("ca", ca)), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var events []authdiag.Event
	c := NewClient(Options{
		Profile: p, Username: "USERNAME_MARKER",
		PasswordProvider: func(context.Context) (string, error) { return "PASSWORD_MARKER", nil },
		Diagnostics:      func(event authdiag.Event) { events = append(events, event) },
		Underlay: testUnderlay(func(context.Context, string, string) (net.Conn, error) {
			return nil, &net.OpError{Op: "dial", Net: "udp", Err: syscall.Errno(10054)}
		}),
	})
	defer c.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := c.SetupContext(ctx); err == nil || !strings.Contains(err.Error(), "os_code=10054") {
		t.Fatalf("missing actionable error: %v", err)
	}
	data, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"USERNAME_MARKER", "PASSWORD_MARKER", "BEGIN CERTIFICATE"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("diagnostic exposed %s", secret)
		}
	}
	if len(events) == 0 || events[0].Outcome != "setup_started" || events[len(events)-1].Outcome != "setup_failed" {
		t.Fatalf("connection lifecycle missing: %s", data)
	}
	last := events[len(events)-1].OpenVPN
	if last.Failure.Code != "socket_error" || last.SetupRemainingMS == nil || last.Remote != "vpn.example:1194" || last.Configuration == nil {
		t.Fatalf("failed setup lacks connection context: %s", data)
	}
}

type diagnosticTestPacketIO struct {
	packet   []byte
	readErr  error
	writeErr error
	written  []byte
	closed   bool
}

func (p *diagnosticTestPacketIO) ReadPacket() ([]byte, error) { return p.packet, p.readErr }
func (p *diagnosticTestPacketIO) WritePacket(packet []byte) error {
	p.written = append([]byte(nil), packet...)
	return p.writeErr
}
func (p *diagnosticTestPacketIO) Close() error         { p.closed = true; return nil }
func (p *diagnosticTestPacketIO) LocalAddr() net.Addr  { return &net.UDPAddr{Port: 12345} }
func (p *diagnosticTestPacketIO) RemoteAddr() net.Addr { return &net.UDPAddr{Port: 1194} }

func TestOpenVPNPacketDiagnosticPreservesIOAndNeverCapturesPayload(t *testing.T) {
	var events []authdiag.Event
	d := newDiagnostics(func(e authdiag.Event) { events = append(events, e) })
	d.begin(t.Context(), nil)
	d.phase("handshake", "handshake_started", "Starting handshake")
	packet := append([]byte{byte(wire.PControlHardResetServerV2) << wire.OpcodeShift}, []byte("SECRET_PACKET_PAYLOAD")...)
	raw := &diagnosticTestPacketIO{packet: packet, readErr: io.EOF}
	p := &diagnosticPacketIO{PacketIO: raw, diagnostics: d}
	received, err := p.ReadPacket()
	if !bytes.Equal(received, packet) || err != io.EOF {
		t.Fatal("diagnostic wrapper changed packet-plus-error semantics")
	}
	if err := p.WritePacket(packet); err != nil || !bytes.Equal(raw.written, packet) {
		t.Fatal("diagnostic wrapper changed writes")
	}
	if p.LocalAddr().String() != raw.LocalAddr().String() || p.RemoteAddr().String() != raw.RemoteAddr().String() {
		t.Fatal("diagnostic wrapper changed addresses")
	}
	if err := p.Close(); err != nil || !raw.closed {
		t.Fatal("diagnostic wrapper did not forward Close")
	}
	d.failure("setup_failed", protocolError("handshake", net.ErrClosed))
	last := events[len(events)-1].OpenVPN
	if last.Traffic.ReceivedPackets != 1 || last.Traffic.SentPackets != 1 || last.Traffic.ReadErrors != 1 || last.TransportFailure.Code != "peer_closed" {
		t.Fatal("transport counters or original transport error were lost")
	}
	data, _ := json.Marshal(events)
	if bytes.Contains(data, []byte("SECRET_PACKET_PAYLOAD")) {
		t.Fatal("packet payload leaked")
	}
}

func TestOpenVPNPacketDiagnosticIsBoundedAndConcurrent(t *testing.T) {
	var events []authdiag.Event
	d := newDiagnostics(func(e authdiag.Event) { events = append(events, e) })
	d.begin(t.Context(), nil)
	d.phase("handshake", "handshake_started", "Starting handshake")
	var wg sync.WaitGroup
	for direction := 0; direction < 2; direction++ {
		wg.Add(1)
		go func(direction int) {
			defer wg.Done()
			for i := 0; i < 2048; i++ {
				opcode := wire.PDataV2
				if direction == 0 {
					opcode = wire.PControlHardResetClientV2
				}
				d.packet(direction, []byte{byte(opcode) << wire.OpcodeShift, 0})
			}
		}(direction)
	}
	wg.Wait()
	d.waiting()
	d.failure("setup_failed", context.DeadlineExceeded)
	last := events[len(events)-1].OpenVPN
	if len(events) > 20 || last.Traffic.SentPackets != 2048 || last.Traffic.ReceivedPackets != 2048 || last.Traffic.HardResetRetries != 2047 {
		t.Fatal("packet logging is unbounded or lost concurrent counts")
	}
	if events[0].OpenVPN.Traffic.SentPackets != 0 {
		t.Fatal("previous event changed when later packets arrived")
	}
	before := len(events)
	d.close()
	d.transportError(1, net.ErrClosed)
	if len(events) != before {
		t.Fatal("normal shutdown introduced a second failure")
	}
}
