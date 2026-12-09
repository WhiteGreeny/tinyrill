package openvpn

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"reflect"
	"strings"
	"syscall"

	legacyx509 "github.com/google/certificate-transparency-go/x509"
	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/internal/authdiag"
)

// The upstream may include passwords or auth tokens in server control text.
// Preserve the original cause for errors.Is/As; display only classified facts.
type tunnelError struct {
	cause   error
	failure authdiag.OpenVPNFailure
}

func (e *tunnelError) Error() string {
	message := fmt.Sprintf("OpenVPN %s failed: %s (code=%s", e.failure.Stage, e.failure.Message, e.failure.Code)
	if e.failure.Operation != "" {
		message += ", operation=" + e.failure.Operation
	}
	if e.failure.OSCode != nil {
		message += fmt.Sprintf(", os_code=%d", *e.failure.OSCode)
	}
	if e.failure.TLSAlert != nil {
		message += fmt.Sprintf(", tls_alert=%d", *e.failure.TLSAlert)
	}
	return message + ")"
}

func (e *tunnelError) Unwrap() error { return e.cause }
func (e *tunnelError) Is(target error) bool {
	return target == client.ErrAuthenticationRejected && e.failure.Code == "authentication_rejected"
}

func protocolError(stage string, err error) error {
	if err == nil {
		return nil
	}
	return &tunnelError{cause: err, failure: describeFailure(stage, err)}
}

func describeFailure(stage string, err error) authdiag.OpenVPNFailure {
	var existing *tunnelError
	if errors.As(err, &existing) {
		return existing.failure
	}
	f := authdiag.OpenVPNFailure{Stage: stage, Code: "unclassified_error", Message: "unrecognized error; inspect error_types, steps and transport counters"}
	// Walk a bounded chain. No raw Error() output is retained, including the
	// values attached to AUTH_FAILED, PUSH_REPLY, x509 or net.OpError.
	for depth, cause := 0, err; cause != nil && depth < 16; depth, cause = depth+1, errors.Unwrap(cause) {
		f.ErrorTypes = append(f.ErrorTypes, fmt.Sprintf("%T", cause))
		text := strings.ToLower(cause.Error())
		for _, step := range failureSteps {
			if strings.HasPrefix(text, step.prefix) {
				f.Stage = step.stage
				if !contains(f.Steps, step.name) {
					f.Steps = append(f.Steps, step.name)
				}
				break
			}
		}
		for _, known := range failureMessages {
			if strings.HasPrefix(text, known.prefix) {
				f.Code, f.Message = known.code, known.message
				break
			}
		}
		switch value := cause.(type) {
		case *net.OpError:
			f.Operation = networkOperation(value.Op)
		case *os.SyscallError:
			f.Syscall = syscallName(value.Syscall)
		case syscall.Errno:
			code := uint64(value)
			f.OSCode = &code
			// Errno.Error formats an OS error code, not server-provided text.
			f.Code, f.Message = "socket_error", value.Error()
		case *net.DNSError:
			f.Code, f.Message = "dns_lookup_failed", "unable to resolve the OpenVPN server address"
			if value.IsTimeout {
				f.Code, f.Message = "dns_timeout", "OpenVPN server DNS lookup timed out"
			} else if value.IsNotFound {
				f.Code, f.Message = "dns_not_found", "OpenVPN server name was not found"
			}
		case x509.UnknownAuthorityError:
			f.Stage, f.Code, f.Message = "certificate", "certificate_unknown_authority", "server certificate is not trusted by the configured CA"
			if strings.Contains(text, "insecure algorithm sha1") {
				f.Code, f.Message = "certificate_sha1_disabled", "certificate chain uses SHA1 signatures; enable openvpn.insecure: true in YAML for this legacy server"
			}
		case x509.InsecureAlgorithmError:
			f.Stage, f.Code, f.Message = "certificate", "certificate_signature_weak", "certificate signature algorithm is disabled"
		case x509.UnhandledCriticalExtension, legacyx509.UnhandledCriticalExtension:
			f.Stage, f.Code, f.Message = "certificate", "certificate_critical_extension", "certificate contains an unsupported critical extension"
		case legacyx509.UnknownAuthorityError:
			f.Stage, f.Code, f.Message = "certificate", "certificate_unknown_authority", "server certificate is not trusted by the configured CA"
		case legacyx509.InsecureAlgorithmError:
			f.Stage, f.Code, f.Message = "certificate", "certificate_signature_weak", "certificate signature algorithm is not allowed by the compatibility policy"
		case legacyx509.CertificateInvalidError:
			f.Stage, f.Code, f.Message = "certificate", "certificate_invalid", "server certificate validation failed"
			switch value.Reason {
			case legacyx509.Expired:
				f.Code, f.Message = "certificate_time_invalid", "server certificate is expired or not yet valid; check certificate validity and the system clock"
			case legacyx509.IncompatibleUsage, legacyx509.CANotAuthorizedForExtKeyUsage:
				f.Code, f.Message = "certificate_usage_invalid", "certificate is not valid for server authentication"
			case legacyx509.NotAuthorizedToSign:
				f.Code, f.Message = "certificate_signer_invalid", "certificate issuer is not authorized to sign this certificate"
			}
		case x509.CertificateInvalidError:
			f.Stage, f.Code, f.Message = "certificate", "certificate_invalid", "server certificate validation failed"
			switch value.Reason {
			case x509.Expired:
				f.Code, f.Message = "certificate_time_invalid", "server certificate is expired or not yet valid; check certificate validity and the system clock"
			case x509.IncompatibleUsage:
				f.Code, f.Message = "certificate_usage_invalid", "certificate is not valid for server authentication"
			case x509.NotAuthorizedToSign:
				f.Code, f.Message = "certificate_signer_invalid", "certificate issuer is not authorized to sign this certificate"
			}
		case x509.HostnameError:
			f.Stage, f.Code, f.Message = "certificate", "certificate_name_mismatch", "server certificate identity did not match"
		case x509.SystemRootsError:
			f.Stage, f.Code, f.Message = "certificate", "certificate_roots_unavailable", "certificate trust roots are unavailable"
		}
		// Both Go TLS implementations keep network alerts in an unexported
		// uint8 type. Its Error method only formats the fixed alert vocabulary.
		typ := reflect.TypeOf(cause)
		if (typ.PkgPath() == "github.com/metacubex/tls" || typ.PkgPath() == "crypto/tls" || typ.PkgPath() == "github.com/mythologyli/zju-connect/internal/compat/legacytls") &&
			(typ.Name() == "alert" || typ.Name() == "AlertError") && typ.Kind() == reflect.Uint8 {
			code := reflect.ValueOf(cause).Uint()
			f.Stage, f.Code, f.Message, f.TLSAlert = "tls", "tls_alert", cause.Error(), &code
		}
	}
	// These sentinels do not carry server prose. Do not equate packet HMAC or
	// tls-crypt authentication failures with a rejected account/password.
	switch {
	case errors.Is(err, client.ErrAuthenticationRejected):
		f.Code, f.Message = "authentication_rejected", "server rejected OpenVPN authentication (AUTH_FAILED)"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		f.Code, f.Message = "timeout", "operation timed out"
	case errors.Is(err, context.Canceled):
		f.Code, f.Message = "cancelled", "operation was cancelled"
	case errors.Is(err, io.ErrUnexpectedEOF):
		f.Code, f.Message = "unexpected_eof", "connection ended before a complete protocol record was received"
	case errors.Is(err, io.EOF):
		f.Code, f.Message = "peer_closed", "peer closed the connection"
	case errors.Is(err, io.ErrShortBuffer):
		f.Code, f.Message = "short_buffer", "received IP packet exceeds the caller buffer"
	case errors.Is(err, net.ErrClosed) && f.Code == "unclassified_error":
		f.Code, f.Message = "transport_closed", "transport was closed"
	}
	if f.Code == "unclassified_error" {
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			f.Code, f.Message = "timeout", "network operation timed out"
		}
	}
	switch f.Code {
	case "authentication_rejected":
		f.Stage = "authentication"
	case "control_authentication_failed", "control_replay":
		f.Stage = "control"
	case "data_authentication_failed", "data_replay", "invalid_ciphertext":
		f.Stage = "data"
	case "keepalive_timeout":
		f.Stage = "keepalive"
	}
	return f
}

func networkOperation(value string) string {
	switch value {
	case "dial", "read", "write", "connect", "accept", "listen", "remote error", "local error":
		return value
	default:
		return "network"
	}
}

func syscallName(value string) string {
	switch strings.ToLower(value) {
	case "connect", "connectex", "read", "write", "readv", "writev", "recvfrom", "recvmsg", "sendto", "sendmsg", "wsarecv", "wsasend", "wsarecvfrom", "wsasendto", "getsockopt", "setsockopt", "socket", "bind":
		return strings.ToLower(value)
	default:
		return "socket"
	}
}

var failureSteps = []struct{ prefix, stage, name string }{
	{"send hard reset:", "server_reset", "send_hard_reset"},
	{"retransmit hard reset:", "server_reset", "retransmit_hard_reset"},
	{"read hard reset response after ", "server_reset", "read_hard_reset_response"},
	{"openvpn tls handshake:", "tls", "tls_handshake"},
	{"tls epoch handshake:", "tls", "tls_handshake"},
	{"parse client certificate/key:", "certificate", "load_client_certificate"},
	{"write key method 2 client record:", "key_exchange", "send_client_key_method_2"},
	{"read key method 2 server record:", "key_exchange", "read_server_key_method_2"},
	{"derive data channel keys:", "key_exchange", "derive_data_keys"},
	{"write push request:", "server_push", "send_push_request"},
	{"read push reply:", "server_push", "read_push_reply"},
	{"invalid openvpn push reply:", "server_push", "parse_push_reply"},
	{"negotiate data cipher:", "cipher", "negotiate_data_cipher"},
	{"renegotiate:", "rekey", "renegotiate"},
	{"rekey exchange:", "rekey", "rekey_exchange"},
	{"consume rekey push:", "rekey", "read_rekey_push"},
	{"wait for soft reset:", "control", "wait_for_soft_reset"},
	{"openvpn transport terminated:", "transport", "transport_terminated"},
	{"retransmit openvpn control packet:", "control", "retransmit_control"},
}

// Prefixes recognize pinned protocol-library errors; values following the
// prefixes are never copied. More specific prefixes must precede broad ones.
var failureMessages = []struct{ prefix, code, message string }{
	{"tls: dhe modulus must be between 1024 and 4096 bits", "tls_dhe_size_unsupported", "server DH modulus is outside the supported 1024-4096 bit range"},
	{"tls: dhe modulus is not a safe prime", "tls_dhe_parameters_invalid", "server DH modulus is not a safe prime"},
	{"tls: invalid dhe generator or public key", "tls_dhe_parameters_invalid", "server DH generator or public key is invalid"},
	{"tls: invalid dhe shared secret", "tls_dhe_parameters_invalid", "server DH parameters produced an invalid shared secret"},
	{"tls: invalid signature on dhe parameters", "tls_signature_invalid", "server DH parameter signature is invalid"},
	{"tls: invalid serverkeyexchange message", "tls_key_exchange_invalid", "server TLS key exchange message is malformed"},
	{"openvpn server certificate chain exceeds ", "certificate_chain_limit", "server certificate chain exceeds the supported size"},
	{"openvpn profile is missing", "profile_missing", "OpenVPN profile is missing"},
	{"openvpn auth-user-pass username changed", "username_changed", "auth-user-pass username changed; reload configuration"},
	{"openvpn username and password provider are required", "credentials_missing", "OpenVPN username and password provider are required"},
	{"cannot read ovpn auth-user-pass file", "credentials_file_unreadable", "unable to read the auth-user-pass file"},
	{"ovpn auth-user-pass file must contain ", "credentials_file_invalid", "auth-user-pass file must contain username and password on two non-empty lines"},
	{"openvpn authentication failed", "authentication_rejected", "server rejected OpenVPN authentication (AUTH_FAILED)"},
	{"auth_failed", "authentication_rejected", "server rejected OpenVPN authentication (AUTH_FAILED)"},
	{"auth failed:", "authentication_rejected", "server rejected OpenVPN authentication"},
	{"tls-auth authentication failed", "control_authentication_failed", "tls-auth packet authentication failed; check the shared key, key-direction and auth digest"},
	{"tls-auth hmac mismatch", "control_authentication_failed", "tls-auth packet authentication failed; check the shared key, key-direction and auth digest"},
	{"tls-crypt authentication failed", "control_authentication_failed", "tls-crypt packet authentication failed; check the control channel key"},
	{"openvpn cbc data packet hmac authentication failed", "data_authentication_failed", "CBC data packet HMAC verification failed"},
	{"cipher: message authentication failed", "data_authentication_failed", "encrypted packet authentication failed"},
	{"chacha20poly1305: message authentication failed", "data_authentication_failed", "encrypted packet authentication failed"},
	{"no common data cipher between ", "no_common_data_cipher", "client and server have no common data cipher"},
	{"server pushed unsupported cipher ", "unsupported_data_cipher", "server selected an unsupported data cipher"},
	{"unsupported openvpn cipher ", "unsupported_data_cipher", "unsupported OpenVPN data cipher"},
	{"openvpn server replied with unsupported key method 1 reset", "unsupported_key_method", "server requires unsupported OpenVPN key method 1"},
	{"unsupported key method ", "unsupported_key_method", "server selected an unsupported key method"},
	{"openvpn server did not provide certificate", "server_certificate_missing", "server did not provide a TLS certificate"},
	{"parse openvpn ca certificate", "invalid_ca", "unable to parse the configured CA certificate"},
	{"openvpn server terminated the control session", "server_terminated_session", "server terminated the OpenVPN control session"},
	{"openvpn push reply missing ifconfig address", "tunnel_address_missing", "server push did not contain a tunnel address"},
	{"openvpn server did not assign an ipv4 tunnel address", "tunnel_address_missing", "server did not assign an IPv4 tunnel address"},
	{"unexpected openvpn push message ", "invalid_push_reply", "server sent an unexpected push response"},
	{"parse pushed ", "invalid_push_reply", "server push contained an invalid address or parameter"},
	{"invalid push-continuation", "invalid_push_reply", "server push continuation is invalid"},
	{"openvpn continued push reply incomplete", "incomplete_push_reply", "server push continuation did not complete"},
	{"openvpn tls control buffer exceeds ", "control_buffer_limit", "TLS control response exceeded the protocol buffer limit"},
	{"openvpn server requires unsupported compress framing", "unsupported_compression", "server requires unsupported compress framing"},
	{"openvpn server sent an invalid comp-lzo option", "invalid_compression", "server sent an invalid comp-lzo option"},
	{"openvpn peer sent compressed lzo data despite allow-compression no", "compression_policy_violation", "peer sent compressed data while allow-compression no is configured"},
	{"openvpn received an invalid comp-lzo frame", "invalid_compression_frame", "received an invalid comp-lzo frame"},
	{"openvpn received an empty comp-lzo frame", "invalid_compression_frame", "received an empty comp-lzo frame"},
	{"openvpn received invalid or oversized lzo data", "invalid_lzo_data", "LZO data is invalid or exceeds the supported packet size"},
	{"openvpn receive timeout", "keepalive_timeout", "no authenticated tunnel packet arrived before ping-restart expired"},
	{"openvpn data packet with unknown key id", "unknown_data_key", "data packet references an unknown key ID"},
	{"openvpn data packet from expired retiring epoch", "expired_data_key", "data packet uses an expired key"},
	{"openvpn data packet after retiring deadline", "rekey_timeout", "old data key expired before key renegotiation completed"},
	{"invalid openvpn cbc ", "invalid_ciphertext", "invalid CBC ciphertext or padding"},
	{"openvpn control replay:", "control_replay", "control packet failed replay protection"},
	{"openvpn replayed data packet id ", "data_replay", "data packet failed replay protection"},
	{"invalid key method 2 prefix", "invalid_key_exchange", "server sent an invalid key method 2 record"},
	{"key method 2 packet too short", "invalid_key_exchange", "server key method 2 record was truncated"},
	{"openvpn string truncated", "invalid_key_exchange", "protocol string was truncated"},
	{"empty openvpn tcp packet", "invalid_transport_frame", "received an empty OpenVPN TCP frame"},
	{"tls: server selected unsupported protocol version", "tls_version_mismatch", "server selected an unsupported TLS version"},
	{"tls: server chose an unconfigured cipher suite", "tls_cipher_mismatch", "server selected an unconfigured TLS cipher suite"},
	{"tls: first record does not look like a tls handshake", "invalid_tls_record", "peer response was not a TLS handshake record"},
	{"tls: failed to verify certificate:", "certificate_invalid", "TLS certificate verification failed"},
	{"tls: failed to parse certificate from server:", "certificate_invalid", "unable to parse the server TLS certificate"},
	{"tls: received empty certificates message", "server_certificate_missing", "server sent an empty TLS certificate message"},
	{"tls: peer doesn't support any of the certificate's signature algorithms", "tls_signature_mismatch", "peer does not support the client certificate signature algorithms"},
	{"tls: certificate used with invalid signature algorithm", "tls_signature_mismatch", "certificate used an invalid signature algorithm"},
	{"tls: invalid signature by the server certificate:", "tls_signature_invalid", "server TLS handshake signature is invalid"},
	{"tls: failed to sign handshake:", "tls_signature_failed", "client could not sign the TLS handshake"},
	{"tls: server's certificate contains an unsupported type of public key:", "tls_public_key_unsupported", "server certificate uses an unsupported public key type"},
	{"tls: server selected unsupported group", "tls_group_mismatch", "server selected an unsupported TLS key exchange group"},
	{"tls: server selected unsupported compression format", "tls_compression_unsupported", "server selected an unsupported TLS compression format"},
	{"tls: server's identity changed during renegotiation", "rekey_identity_changed", "server certificate identity changed during TLS renegotiation"},
	{"tls: server selected tls 1.3 in a renegotiation", "rekey_tls_version_invalid", "server selected TLS 1.3 during renegotiation"},
	{"tls: server's finished message was incorrect", "tls_finished_invalid", "server TLS Finished verification failed"},
	{"tls: invalid server finished hash", "tls_finished_invalid", "server TLS Finished verification failed"},
	{"tls: received unexpected handshake message", "unexpected_tls_message", "server sent an unexpected TLS handshake message"},
}
