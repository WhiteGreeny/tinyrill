package openvpn

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/mythologyli/zju-connect/internal/authdiag"
	tls "github.com/mythologyli/zju-connect/internal/compat/legacytls"
	wire "github.com/mythologyli/zju-connect/internal/ovpnwire"
)

type diagnostics struct {
	mu                  sync.Mutex
	observer            authdiag.Observer
	started             time.Time
	stageStarted        time.Time
	deadline            time.Time
	stage               string
	network             string
	remote              string
	local               string
	configuration       *authdiag.OpenVPNConfig
	traffic             authdiag.OpenVPNTraffic
	lastReceive         time.Time
	counts              [2][32]uint64
	lastPacketEvent     [2][32]time.Time
	dataKey             [2]int
	transportFailure    *authdiag.OpenVPNFailure
	closing             bool
	failed              bool
	certificateUsedSHA1 bool
}

func newDiagnostics(observer authdiag.Observer) *diagnostics {
	if observer == nil {
		return nil
	}
	return &diagnostics{observer: observer, dataKey: [2]int{-1, -1}}
}

func (d *diagnostics) begin(ctx context.Context, p *Profile) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.started = time.Now()
	d.stageStarted, d.stage = d.started, "configuration"
	d.deadline, _ = ctx.Deadline()
	if p != nil {
		c := p.config
		protection := "none"
		switch {
		case len(c.TLSCryptV2) > 0:
			protection = "tls-crypt-v2"
		case len(c.TLSCrypt) > 0:
			protection = "tls-crypt"
		case len(c.TLSAuth) > 0:
			protection = "tls-auth"
		}
		d.network, d.remote = p.Network, p.Server()
		d.configuration = &authdiag.OpenVPNConfig{
			TLSCertProfile: p.TLSCertProfile(), TLSMinVersion: "TLS 1.2",
			PasswordAuth: p.AuthUserPass, ClientCertificate: len(c.Cert) > 0,
			ControlProtection: protection, KeyDirection: c.KeyDirection,
			Cipher: c.Cipher, DataCiphers: append([]string(nil), c.DataCiphers...),
			FallbackCipher: c.FallbackCipher, AuthDigest: c.Auth,
			Compression: framingName(p.framing), CompressionPolicy: p.compressionPolicy, MTU: p.MTU,
		}
	}
	d.emitLocked("setup_started", authdiag.OpenVPNEvent{Message: "Starting OpenVPN setup", Configuration: d.configuration})
}

func (d *diagnostics) phase(stage, outcome, message string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stage != stage {
		d.stage, d.stageStarted = stage, time.Now()
	}
	d.emitLocked(outcome, authdiag.OpenVPNEvent{Message: message})
}

func (d *diagnostics) tlsState(outcome, message string, state tls.ConnectionState, verified, usedSHA1 bool, err error) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if outcome == "tls_peer_certificate" {
		d.certificateUsedSHA1 = false
	} else if outcome == "tls_certificate_verified" {
		d.certificateUsedSHA1 = usedSHA1
	} else if outcome == "tls_handshake_completed" {
		usedSHA1 = d.certificateUsedSHA1
	}
	metadata := tlsMetadata(state, verified, usedSHA1)
	event := authdiag.OpenVPNEvent{Message: message, TLS: &metadata}
	if err != nil {
		failure := describeFailure("certificate", err)
		event.Failure = &failure
	}
	d.emitLocked(outcome, event)
}

func (d *diagnostics) connected(conn net.Conn) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if addr := conn.LocalAddr(); addr != nil {
		d.local = addr.String()
	}
	if addr := conn.RemoteAddr(); addr != nil {
		d.remote = addr.String()
	}
	message := "TCP transport connected"
	if d.network == "udp" || d.network == "udp4" || d.network == "udp6" {
		message = "UDP socket opened; waiting for a server response during the handshake"
	}
	d.emitLocked("transport_opened", authdiag.OpenVPNEvent{Message: message})
}

func (d *diagnostics) ready(tunnel authdiag.OpenVPNTunnel) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stage, d.stageStarted, d.deadline = "ready", time.Now(), time.Time{}
	d.emitLocked("tunnel_ready", authdiag.OpenVPNEvent{Message: "OpenVPN handshake completed and IPv4 tunnel configured", Tunnel: &tunnel})
}

func (d *diagnostics) failure(outcome string, err error) {
	if d == nil || err == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.failed {
		return
	}
	d.failed = true
	failure := describeFailure(d.stage, err)
	d.emitLocked(outcome, authdiag.OpenVPNEvent{Message: failure.Message, Failure: &failure, Configuration: d.configuration})
}

func (d *diagnostics) close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closing = true
	if d.stage == "ready" && !d.failed {
		d.emitLocked("closed", authdiag.OpenVPNEvent{Message: "OpenVPN connection is closing"})
	}
}

// Waiting is reported after 10, 20 and 30 seconds, then every 30 seconds.
func (d *diagnostics) watch(ctx context.Context) func() {
	if d == nil {
		return func() {}
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for ticks := 1; ; ticks++ {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-ticker.C:
				if ticks <= 3 || ticks%3 == 0 {
					d.waiting()
				}
			}
		}
	}()
	return func() { close(stop); <-done }
}

func (d *diagnostics) waiting() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || d.failed || d.stage == "ready" {
		return
	}
	message := "Waiting for transport dial to complete"
	if d.stage == "handshake" {
		message = "Waiting for the first transport packet from the server"
		if d.traffic.ReceivedPackets > 0 {
			message = "Handshake has not completed; transport packets have been received"
		}
	}
	d.emitLocked("waiting", authdiag.OpenVPNEvent{Message: message})
}

// Caller holds mu. Snapshot values never change after delivery. Callbacks
// receive counters and selected configuration, never protocol payloads.
func (d *diagnostics) emitLocked(outcome string, event authdiag.OpenVPNEvent) {
	now := time.Now()
	event.Stage = d.stage
	event.ElapsedMS, event.StageElapsedMS = now.Sub(d.started).Milliseconds(), now.Sub(d.stageStarted).Milliseconds()
	if !d.deadline.IsZero() {
		remaining := max(int64(0), d.deadline.Sub(now).Milliseconds())
		event.SetupRemainingMS = &remaining
	}
	event.Network, event.Remote, event.Local = d.network, d.remote, d.local
	event.Traffic, event.TransportFailure = d.traffic, d.transportFailure
	if !d.lastReceive.IsZero() {
		elapsed := now.Sub(d.lastReceive).Milliseconds()
		event.Traffic.LastReceiveAgoMS = &elapsed
	}
	d.observer(authdiag.Event{At: now.UTC(), Endpoint: "openvpn/" + d.stage, Outcome: outcome, OpenVPN: &event})
}

func (d *diagnostics) packet(direction int, packet []byte) {
	if len(packet) == 0 {
		return
	}
	opcode, keyID := wire.Opcode(packet[0]>>wire.OpcodeShift), packet[0]&wire.KeyIDMask
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if direction == 0 {
		d.traffic.SentPackets++
		d.traffic.SentBytes += uint64(len(packet))
		d.traffic.LastSentOpcode = opcode.String()
	} else {
		d.traffic.ReceivedPackets++
		d.traffic.ReceivedBytes += uint64(len(packet))
		d.traffic.LastReceivedOpcode, d.lastReceive = opcode.String(), now
	}
	d.counts[direction][opcode]++
	count := d.counts[direction][opcode]
	hardReset := opcode == wire.PControlHardResetClientV2 || opcode == wire.PControlHardResetClientV3
	if direction == 0 && hardReset {
		d.traffic.HardResetSends++
		d.traffic.HardResetRetries = d.traffic.HardResetSends - 1
	}
	// Keep first packets, sparse reset retransmits, soft resets, and data
	// key-ID transitions. Business packet contents are never inspected.
	emit := count <= 2 && opcode != wire.PDataV1 && opcode != wire.PDataV2
	if hardReset && count <= 1024 && count&(count-1) == 0 {
		emit = true
	}
	if opcode == wire.PControlSoftResetV1 && now.Sub(d.lastPacketEvent[direction][opcode]) >= time.Second {
		emit = true
	}
	if opcode == wire.PDataV1 || opcode == wire.PDataV2 {
		emit = d.dataKey[direction] != int(keyID) && now.Sub(d.lastPacketEvent[direction][opcode]) >= time.Second
		if emit {
			d.dataKey[direction] = int(keyID)
		}
	}
	if !emit || d.closing || d.failed {
		return
	}
	d.lastPacketEvent[direction][opcode] = now
	directionName, message := "send", "Sent OpenVPN transport packet"
	if direction == 1 {
		directionName, message = "receive", "Received OpenVPN transport packet (before protocol verification)"
	}
	d.emitLocked("packet", authdiag.OpenVPNEvent{Message: message, Packet: &authdiag.OpenVPNPacket{
		Direction: directionName, Opcode: opcode.String(), KeyID: keyID, Bytes: len(packet), Count: count,
	}})
}

func (d *diagnostics) transportError(direction int, err error) {
	if err == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing || d.failed {
		return
	}
	count, stage := &d.traffic.ReadErrors, "transport_read"
	if direction == 0 {
		count, stage = &d.traffic.WriteErrors, "transport_write"
	}
	(*count)++
	failure := describeFailure(stage, err)
	if d.transportFailure == nil {
		d.transportFailure = &failure
	}
	if *count == 1 {
		d.emitLocked("transport_error", authdiag.OpenVPNEvent{Message: failure.Message, Failure: &failure})
	}
}

func (d *diagnostics) keepalive() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.traffic.KeepaliveSends++
	if d.traffic.KeepaliveSends == 1 {
		d.emitLocked("keepalive_sent", authdiag.OpenVPNEvent{Message: "Sent tunnel keepalive using the negotiated packet framing"})
	}
}

type diagnosticPacketIO struct {
	wire.PacketIO
	diagnostics *diagnostics
}

func (p *diagnosticPacketIO) ReadPacket() ([]byte, error) {
	packet, err := p.PacketIO.ReadPacket()
	p.diagnostics.packet(1, packet)
	p.diagnostics.transportError(1, err)
	return packet, err
}

func (p *diagnosticPacketIO) WritePacket(packet []byte) error {
	err := p.PacketIO.WritePacket(packet)
	if err == nil {
		p.diagnostics.packet(0, packet)
	} else {
		p.diagnostics.transportError(0, err)
	}
	return err
}

func framingName(f packetFraming) string {
	switch f {
	case framingLZONo:
		return "comp-lzo framing; compression disabled"
	case framingLZOReceive:
		return "comp-lzo; receive compression only"
	case framingLZO:
		return "comp-lzo; bidirectional compression"
	default:
		return "none"
	}
}
