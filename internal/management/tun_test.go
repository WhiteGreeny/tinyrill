package management

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"
	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/hostnet"
	"github.com/mythologyli/zju-connect/internal/instance"
	"github.com/mythologyli/zju-connect/internal/tundns"
)

func TestTUNStatusWithoutManager(t *testing.T) {
	var out, diagnostics bytes.Buffer
	code, handled := RunCLI(t.Context(), []string{"tun", "status", "--manager-dir", t.TempDir()}, &out, &diagnostics, "", "")
	if !handled || code != 0 {
		t.Fatalf("status: %d %s", code, diagnostics.String())
	}
	var view TUNView
	if err := json.Unmarshal(out.Bytes(), &view); err != nil || view.State != "stopped" || view.Config.DNS.Mode != "off" || view.Defaults["default"] != configs.Reject {
		t.Fatalf("offline status: %v %s", err, out.String())
	}
}

func TestDataEndpointUDPAndResolver(t *testing.T) {
	e, err := newDataEndpoint("test-token")
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.Set(func(_ context.Context, network, addr string) (net.Conn, error) {
		if network != "udp" || addr != "a.example:443" {
			t.Errorf("unexpected endpoint %s %s", network, addr)
		}
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			buf := make([]byte, 65535)
			for {
				n, err := b.Read(buf)
				if err != nil {
					return
				}
				if _, err := b.Write(buf[:n]); err != nil {
					return
				}
			}
		}()
		return a, nil
	})
	e.SetResolver(func(context.Context, string) (net.IP, error) { return net.IPv4(10, 0, 0, 7), nil })
	addr := e.listener.Addr().String()
	lookup, err := dialData(t.Context(), addr, e.token, "dns", "a.example")
	if err != nil {
		t.Fatal(err)
	}
	defer lookup.Close()
	ip := make(net.IP, 4)
	if _, err := io.ReadFull(lookup, ip); err != nil || ip.String() != "10.0.0.7" {
		t.Fatalf("lookup %v %v", ip, err)
	}
	conn, err := dialData(t.Context(), addr, e.token, "udp", "a.example:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	packets := [][]byte{[]byte("one"), bytes.Repeat([]byte{7}, 60000), []byte("three")}
	for _, packet := range packets {
		if _, err := conn.Write(packet); err != nil {
			t.Fatal(err)
		}
	}
	buf := make([]byte, 65535)
	for _, packet := range packets {
		n, err := conn.Read(buf)
		if err != nil || !bytes.Equal(packet, buf[:n]) {
			t.Fatalf("read %d bytes, want %d: %v", n, len(packet), err)
		}
	}
	e.Clear()
	requireSessionClosed(t, conn)
}

func TestDataEndpointRejectsStaleGeneration(t *testing.T) {
	e, err := newSessionEndpoint("token", func() uint64 { return 2 })
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.Set(func(context.Context, string, string) (net.Conn, error) {
		t.Error("stale request reached the active session")
		return nil, net.ErrClosed
	})
	request := dataRequest{Generation: 1, Token: "token", Network: "tcp", Address: "a.example:443"}
	if c, err := dialSession(t.Context(), e.listener.Addr().String(), request); err == nil {
		c.Close()
		t.Fatal("stale session accepted")
	}
}

func TestTUNSessionCycle(t *testing.T) {
	m := &Manager{connections: map[string]*connectionState{}}
	for i, id := range []string{"a", "b"} {
		m.connections[id] = &connectionState{worker: &workerProcess{}, view: ConnectionView{Status: instance.Status{PID: i + 1, Generation: 1}}}
	}
	rt := &tunRuntime{paths: make(map[dependency]int)}
	release, err := m.trackDependency(rt, 1, "b")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := m.trackDependency(rt, 2, "a"); err == nil {
		t.Fatal("cycle accepted")
	}
	if _, err := m.trackDependency(rt, 2, "b"); err == nil {
		t.Fatal("self routing accepted")
	}
	m.connections["a"].view.Status.Generation++
	done, err := m.trackDependency(rt, 2, "a")
	if err != nil {
		t.Fatal(err)
	}
	done()
}

func TestTUNRulesWithNoListeners(t *testing.T) {
	m := testManager(t)
	config := configs.TUN{DefaultGroup: "default", DNS: configs.TUNDNS{Mode: "fake-ip"}}
	if err := m.tunAction(tunRequest{Action: "save", Config: &config}); err != nil {
		t.Fatal(err)
	}
	view := m.snapshot()
	if view.TUN.Config.DNS.Mode != "fake-ip" || view.TUN.State != "stopped" || !view.Groups[0].Enabled || view.Groups[0].TUN {
		t.Fatal("saving TUN settings changed runtime state")
	}
}

func TestFakeDNSRoutesOriginalNameToWorker(t *testing.T) {
	m := testManager(t)
	if _, err := m.addConnection(AddConnection{Config: customerFile(t, m.dir, "alpha")}); err != nil {
		t.Fatal(err)
	}
	g := configs.Group{ID: "work", Members: []string{"alpha"}, Default: configs.Reject, Rules: []configs.Rule{
		{Name: "inside", Domain: "git.example", Protocol: "tcp", Ports: []int{443}, Target: "alpha"},
	}}
	if err := m.putGroup(g); err != nil {
		t.Fatal(err)
	}
	cfg := &configs.TUN{DefaultGroup: "default", DNS: configs.TUNDNS{Mode: "fake-ip"}, Rules: []configs.SystemRule{
		{Name: "customer", DomainSuffix: "example", Group: "work", Ports: []int{443}},
	}}
	if err := m.tunAction(tunRequest{Action: "save", Config: cfg}); err != nil {
		t.Fatal(err)
	}
	e, err := newSessionEndpoint("token", func() uint64 { return 7 })
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.Set(func(_ context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != "git.example:443" {
			t.Errorf("worker received %s %s", network, address)
		}
		a, b := net.Pipe()
		go func() { defer b.Close(); _, _ = b.Write([]byte("ok")) }()
		return a, nil
	})
	m.tun = &tunRuntime{dns: tundns.New("fake-ip", nil), paths: make(map[dependency]int)}
	c := m.connections["alpha"]
	c.worker = &workerProcess{address: e.listener.Addr().String(), token: e.token}
	c.view.Status = instance.Status{State: "ready", Generation: 7}
	t.Cleanup(func() { m.tun = nil; c.worker = nil })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	open := func(network, destination string) net.Conn {
		app, local := net.Pipe()
		_ = app.SetDeadline(time.Now().Add(4 * time.Second))
		dst := netip.MustParseAddrPort(destination)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer local.Close()
			m.handleSystem(ctx, network, netip.MustParseAddrPort("198.19.0.1:41234"), dst, local)
		}()
		t.Cleanup(func() { app.Close(); <-done })
		return app
	}
	dnsConn := open("udp", configs.TUNServer+":53")
	var q, answer dns.Msg
	q.SetQuestion("git.example.", dns.TypeA)
	wire, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dnsConn.Write(wire); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1024)
	n, err := dnsConn.Read(buf)
	if err != nil || answer.Unpack(buf[:n]) != nil || len(answer.Answer) != 1 {
		t.Fatalf("DNS response %v: %v", answer, err)
	}
	addr := answer.Answer[0].(*dns.A).A.String()
	app := open("tcp", net.JoinHostPort(addr, "443"))
	if _, err := io.ReadFull(app, buf[:2]); err != nil || string(buf[:2]) != "ok" {
		t.Fatalf("worker did not receive mapped connection: %v", err)
	}
	records := m.logs.list(0, "alpha", "work")
	if len(records) != 1 || records[0].SystemRule != "customer" || records[0].Rule != "inside" {
		t.Fatalf("route log: %+v", records)
	}
}

type testAdapter struct {
	done            chan struct{}
	activationError error
}

func (d *testAdapter) Read([]byte) (int, error)    { <-d.done; return 0, net.ErrClosed }
func (d *testAdapter) Write(p []byte) (int, error) { return len(p), nil }
func (d *testAdapter) Close() error                { close(d.done); return nil }
func (d *testAdapter) Activate(bool) error         { return d.activationError }

func TestTUNActivationRollbackAndStop(t *testing.T) {
	m := testManager(t)
	failure := errors.New("DNS activation failed")
	var current *testAdapter
	platform := tunPlatform{
		detect: func(string, bool) (hostnet.Exit, error) { return hostnet.Exit{Name: "test"}, nil },
		open: func() (hostnet.Device, error) {
			current = &testAdapter{done: make(chan struct{}), activationError: failure}
			return current, nil
		},
		recovered: func() error {
			if current != nil {
				select {
				case <-current.done:
				default:
					return errors.New("adapter was not released")
				}
			}
			return nil
		},
	}
	if err := m.startTUNWith(platform); !errors.Is(err, failure) {
		t.Fatalf("unexpected start result: %v", err)
	}
	if view := m.snapshot().TUN; m.tun != nil || view.State != "failed" || view.Recovery != "adapter released" {
		t.Fatalf("incomplete rollback: %+v", view)
	}
	failure = nil
	if err := m.startTUNWith(platform); err != nil {
		t.Fatal(err)
	}
	if view := m.snapshot(); view.TUN.State != "running" || !view.Groups[0].TUN || !view.Groups[0].Enabled {
		t.Fatalf("TUN-only group inactive: %+v", view)
	}
	if err := m.groupAction("default", "stop"); err == nil {
		t.Fatal("disabled group while in use")
	}
	if err := m.tunAction(tunRequest{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	if view := m.snapshot(); view.TUN.State != "stopped" || view.Groups[0].TUN || !view.Groups[0].Enabled {
		t.Fatalf("stop changed group state: %+v", view)
	}
}
