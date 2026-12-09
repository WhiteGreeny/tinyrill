package openvpn

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/internal/authdiag"
	tls "github.com/mythologyli/zju-connect/internal/compat/legacytls"
	wire "github.com/mythologyli/zju-connect/internal/ovpnwire"
	"inet.af/netaddr"
)

type Options struct {
	Profile          *Profile
	Underlay         client.UnderlayDialer
	Username         string
	PasswordProvider func(context.Context) (string, error)
	Diagnostics      authdiag.Observer
}

type Client struct {
	options               Options
	ctx                   context.Context
	cancel                context.CancelFunc
	mu                    sync.Mutex
	closed, setup, opened bool
	conn                  net.Conn
	wire                  *wire.Client
	ip                    net.IP
	dns                   []string
	framing               packetFraming
	errors                chan error
	diagnostics           *diagnostics
}

func NewClient(options Options) *Client {
	ctx, cancel := context.WithCancel(context.Background())
	return &Client{options: options, ctx: ctx, cancel: cancel, errors: make(chan error, 1), diagnostics: newDiagnostics(options.Diagnostics)}
}

func (c *Client) SetupContext(ctx context.Context) (setupErr error) {
	c.mu.Lock()
	if c.closed || c.setup {
		c.mu.Unlock()
		return net.ErrClosed
	}
	c.setup = true
	c.mu.Unlock()
	c.diagnostics.begin(ctx, c.options.Profile)
	success := false
	defer func() {
		if !success {
			c.diagnostics.failure("setup_failed", setupErr)
			c.Close()
		}
	}()
	if c.options.Profile == nil {
		return errors.New("OpenVPN profile is missing")
	}
	p := c.options.Profile
	config := p.config
	if p.AuthUserPass {
		c.diagnostics.phase("credentials", "credentials_requested", "Obtaining OpenVPN credentials")
		config.Username = c.options.Username
		if p.AuthFile != "" {
			user, password, err := readAuthFile(p.AuthFile)
			if err != nil {
				return err
			}
			if user != config.Username {
				return errors.New("OpenVPN auth-user-pass username changed; reload configuration")
			}
			config.Password = password
		} else {
			if config.Username == "" || c.options.PasswordProvider == nil {
				return errors.New("OpenVPN username and password provider are required")
			}
			password, err := c.options.PasswordProvider(ctx)
			if err != nil {
				return err
			}
			config.Password = password
		}
	}
	if p.AuthUserPass {
		c.diagnostics.phase("credentials", "credentials_available", "Credentials are available; server authentication has not completed")
	}
	c.diagnostics.phase("initialize", "preparing", "Preparing OpenVPN crypto configuration")
	tlsConfig, err := newTLSConfig(p, c.diagnostics)
	if err != nil {
		return protocolError("initialize", err)
	}
	config.TLSConfig = tlsConfig
	config.OnTLSHandshake = func(state tls.ConnectionState) {
		c.diagnostics.tlsState("tls_handshake_completed", "TLS handshake completed; starting OpenVPN authentication exchange", state, true, false, nil)
	}
	if err := config.Prepare(); err != nil {
		return protocolError("initialize", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dial := (&net.Dialer{}).DialContext
	if c.options.Underlay != nil {
		dial = c.options.Underlay.DialContext
	}
	c.diagnostics.phase("connect", "connecting", "Opening the OpenVPN transport")
	stopDiagnostic := c.diagnostics.watch(ctx)
	defer stopDiagnostic()
	conn, err := dial(ctx, p.Network, p.Server())
	if err != nil {
		return protocolError("connect", err)
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		conn.Close()
		return net.ErrClosed
	}
	c.conn = conn
	c.mu.Unlock()
	c.diagnostics.connected(conn)
	stop := context.AfterFunc(ctx, c.Close)
	defer stop()
	var packetIO wire.PacketIO
	if config.Proto == "udp" {
		packetIO = wire.NewDatagramPacketIO(conn)
	} else {
		packetIO = wire.NewTCPPacketIO(conn)
	}
	if c.diagnostics != nil {
		packetIO = &diagnosticPacketIO{PacketIO: packetIO, diagnostics: c.diagnostics}
	}
	engine, err := wire.NewClient(&config, packetIO)
	if err != nil {
		return protocolError("initialize", err)
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		engine.Close()
		return net.ErrClosed
	}
	c.wire = engine
	c.mu.Unlock()
	c.diagnostics.phase("handshake", "handshake_started", "Starting server reset, TLS handshake, authentication and server configuration exchange")
	push, err := engine.Handshake(ctx)
	if err != nil {
		if ctx.Err() != nil && errors.Is(err, net.ErrClosed) {
			err = ctx.Err()
		}
		return c.connectionError("handshake", err)
	}
	if !stop() && ctx.Err() != nil {
		return ctx.Err()
	}
	c.diagnostics.phase("handshake", "handshake_completed", "TLS and OpenVPN authentication completed; server configuration received")
	c.diagnostics.phase("server_push", "applying_configuration", "Applying the received tunnel configuration")
	var ip net.IP
	for _, prefix := range push.Prefixes {
		if prefix.Addr().Is4() {
			ip = net.IP(prefix.Addr().AsSlice())
			break
		}
	}
	if ip == nil {
		return errors.New("OpenVPN server did not assign an IPv4 tunnel address")
	}
	dns := append([]string(nil), p.dns...)
	for _, addr := range push.DNS {
		if addr.Is4() && !contains(dns, addr.String()) {
			dns = append(dns, addr.String())
		}
	}
	// These are tunnel keepalive parameters, not host routing/DNS operations.
	framing, err := pushedFraming(p.framing, push.Raw, p.compressionPolicy)
	if err != nil {
		return err
	}
	ping, restart := config.PingInterval, config.PingRestart
	for _, option := range strings.Split(push.Raw, ",") {
		fields := strings.Fields(option)
		if len(fields) != 2 {
			continue
		}
		seconds, err := number(fields[1], 0, 86400)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "ping":
			ping = time.Duration(seconds) * time.Second
		case "ping-restart":
			restart = time.Duration(seconds) * time.Second
		}
	}
	c.mu.Lock()
	if c.closed || ctx.Err() != nil {
		c.mu.Unlock()
		return net.ErrClosed
	}
	c.ip, c.dns = ip, dns
	c.framing = framing
	c.mu.Unlock()
	if c.diagnostics != nil {
		cipher, _ := config.NegotiateCipher(push.DataCiphers, push.Cipher)
		c.diagnostics.ready(authdiag.OpenVPNTunnel{
			IPv4: ip.String(), DNS: append([]string(nil), dns...), Cipher: cipher,
			Compression: framingName(framing), PingSeconds: int64(ping / time.Second),
			RestartSeconds: int64(restart / time.Second), PushedRoutes: len(push.Routes),
		})
	}
	go c.keepAlive(engine, ping, restart, framing)
	success = true
	return nil
}

func (c *Client) keepAlive(engine *wire.Client, ping, restart time.Duration, framing packetFraming) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			if restart > 0 && engine.SinceReceive() >= restart {
				c.fail(errors.New("OpenVPN receive timeout"))
				return
			}
			if ping > 0 && engine.SinceSend() >= ping {
				if err := writePing(c.ctx, engine, framing); err != nil {
					c.fail(c.connectionError("keepalive", err))
					return
				}
				c.diagnostics.keepalive()
			}
		}
	}
}

func (c *Client) fail(err error) {
	if c.ctx.Err() == nil {
		c.diagnostics.failure("tunnel_failed", err)
		select {
		case c.errors <- err:
		default:
		}
	}
	c.Close()
}

func (c *Client) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	engine, conn := c.wire, c.conn
	c.mu.Unlock()
	c.diagnostics.close()
	c.cancel()
	if engine != nil {
		_ = engine.Close()
	} else if conn != nil {
		_ = conn.Close()
	}
}

func (c *Client) Errors() <-chan error { return c.errors }
func (c *Client) IP() (net.IP, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.ip == nil {
		return nil, net.ErrClosed
	}
	return append(net.IP(nil), c.ip...), nil
}
func (c *Client) DNSServers() ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.dns...), nil
}
func (c *Client) DNSServer() (string, error) {
	servers, _ := c.DNSServers()
	if len(servers) == 0 {
		return "", nil
	}
	return servers[0], nil
}
func (c *Client) IPSet() (*netaddr.IPSet, error)                   { return nil, nil }
func (c *Client) IPResources() ([]client.IPResource, error)        { return nil, nil }
func (c *Client) DomainResources() (client.DomainResources, error) { return nil, nil }
func (c *Client) DNSResource() (map[string][]net.IP, error)        { return nil, nil }
func (c *Client) CanUseTCPTunnel() bool                            { return false }
func (c *Client) DialTCP(context.Context, *net.TCPAddr) (net.Conn, error) {
	return nil, errors.New("OpenVPN TCP connections use the userspace IP stack")
}
func (c *Client) TunnelMTU() uint32 { return c.options.Profile.MTU }

func (c *Client) NewL3Conn() (io.ReadWriteCloser, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.ip == nil || c.opened {
		return nil, net.ErrClosed
	}
	c.opened = true
	return &l3Conn{client: c, engine: c.wire, framing: c.framing}, nil
}

type l3Conn struct {
	client  *Client
	engine  ipPacketIO
	framing packetFraming
}

type ipPacketIO interface {
	ReadIPPacket(context.Context) ([]byte, error)
	WriteIPPacket(context.Context, []byte) error
}

func (l *l3Conn) Read(buffer []byte) (int, error) {
	for {
		packet, err := l.engine.ReadIPPacket(l.client.ctx)
		if err != nil {
			err = l.client.connectionError("receive", err)
			l.client.fail(err)
			return 0, err
		}
		packet, err = l.framing.decode(packet)
		if err != nil {
			l.client.fail(err)
			return 0, err
		}
		// Only IPv4 is exposed by tinyrill's current business stack.
		if len(packet) < 20 || packet[0]>>4 != 4 {
			continue
		}
		if len(packet) > len(buffer) {
			l.client.fail(io.ErrShortBuffer)
			return 0, io.ErrShortBuffer
		}
		return copy(buffer, packet), nil
	}
}
func (l *l3Conn) Write(packet []byte) (int, error) {
	if len(packet) < 20 || len(packet) > maxIPPacket || packet[0]>>4 != 4 {
		return 0, errors.New("OpenVPN tunnel requires an IPv4 packet")
	}
	if err := l.engine.WriteIPPacket(l.client.ctx, l.framing.encode(packet)); err != nil {
		err = l.client.connectionError("send", err)
		l.client.fail(err)
		return 0, err
	}
	return len(packet), nil
}
func (l *l3Conn) Close() error { l.client.Close(); return nil }

func (c *Client) connectionError(stage string, err error) error {
	c.mu.Lock()
	engine := c.wire
	c.mu.Unlock()
	if engine != nil {
		// Keep the original control/rekey failure when it caused the library
		// to close the transport; net.ErrClosed alone hides that cause.
		if controlErr := engine.LastRekeyError(); controlErr != nil {
			return protocolError("control", controlErr)
		}
	}
	return protocolError(stage, err)
}

var _ client.Client = (*Client)(nil)
