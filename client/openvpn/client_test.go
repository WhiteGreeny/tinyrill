package openvpn

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/internal/testcert"
)

type testUnderlay func(context.Context, string, string) (net.Conn, error)

func (testUnderlay) ExcludeIP(net.IP) {}

func (d testUnderlay) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d(ctx, network, address)
}

func TestSetupCancellationClosesTransport(t *testing.T) {
	ca, _, _ := testcert.Client(t)
	p, err := parse([]byte("client\nremote vpn.example 443 tcp-client\nauth-user-pass\n"+inline("ca", ca)), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	local, remote := net.Pipe()
	defer remote.Close()
	dialed := make(chan struct{})
	peerDone := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, remote); close(peerDone) }()
	c := NewClient(Options{Profile: p, Username: "alice", PasswordProvider: func(context.Context) (string, error) { return "password", nil }, Underlay: testUnderlay(func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != "vpn.example:443" {
			t.Error("incorrect remote")
		}
		close(dialed)
		return local, nil
	})})
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- c.SetupContext(ctx) }()
	<-dialed
	cancel()
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("cancelled setup succeeded")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("setup did not stop")
	}
	select {
	case <-peerDone:
	case <-time.After(time.Second):
		t.Fatal("transport leaked after cancellation")
	}
	if _, err := c.NewL3Conn(); !errors.Is(err, net.ErrClosed) {
		t.Fatal("closed client exposed data channel")
	}
	c.Close()
}

func TestProtocolErrorPreservesClassificationWithoutServerText(t *testing.T) {
	for _, raw := range []string{"AUTH_FAILED,SECRET_MARKER", "openvpn authentication failed", "auth failed: SECRET_MARKER"} {
		if !errors.Is(protocolError("handshake", errors.New(raw)), client.ErrAuthenticationRejected) {
			t.Fatal("auth rejection lost")
		}
	}
	cause := x509.UnknownAuthorityError{}
	err := protocolError("handshake", cause)
	var typed x509.UnknownAuthorityError
	if !errors.As(err, &typed) {
		t.Fatal("TLS cause lost")
	}
	err = protocolError("receive", errors.New("server control token SECRET_MARKER"))
	if strings.Contains(err.Error(), "SECRET_MARKER") {
		t.Fatal("server control text leaked")
	}
}
