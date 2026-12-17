package tun

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

type memoryDevice struct {
	in, out chan []byte
	done    chan struct{}
}

func (d *memoryDevice) Activate(bool) error { return nil }
func (d *memoryDevice) Close() error        { close(d.done); return nil }
func (d *memoryDevice) Read(buf []byte) (int, error) {
	select {
	case b := <-d.in:
		return copy(buf, b), nil
	case <-d.done:
		return 0, net.ErrClosed
	}
}
func (d *memoryDevice) Write(buf []byte) (int, error) {
	select {
	case d.out <- append([]byte(nil), buf...):
		return len(buf), nil
	case <-d.done:
		return 0, net.ErrClosed
	}
}

func TestUDPForwardAndReply(t *testing.T) {
	d := &memoryDevice{make(chan []byte, 1), make(chan []byte, 1), make(chan struct{})}
	s, err := Start(t.Context(), d, func(_ context.Context, network string, src, dst netip.AddrPort, c net.Conn) {
		if network != "udp" || src.String() != "198.19.0.1:23456" || dst.String() != "198.19.0.2:53" {
			t.Errorf("unexpected tuple %s %s %s", network, src, dst)
			return
		}
		buf := make([]byte, 64)
		n, err := c.Read(buf)
		if err != nil || string(buf[:n]) != "query" {
			t.Errorf("unexpected first datagram %q, %v", buf[:n], err)
			return
		}
		_, _ = c.Write([]byte("reply"))
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	packet := []byte{0x45, 0, 0, 33, 0, 1, 0, 0, 64, 17, 0, 0, 198, 19, 0, 1, 198, 19, 0, 2,
		0x5b, 0xa0, 0, 53, 0, 13, 0, 0}
	binary.BigEndian.PutUint16(packet[10:], ^checksum.Checksum(packet[:20], 0))
	d.in <- append(packet, "query"...)
	select {
	case reply := <-d.out:
		if len(reply) != 33 || binary.BigEndian.Uint16(reply[20:]) != 53 || string(reply[28:]) != "reply" {
			t.Fatalf("unexpected packet %x", reply)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no reply from UDP forwarder")
	}
}

func TestTCPForwardAndReply(t *testing.T) {
	d := &memoryDevice{make(chan []byte, 16), make(chan []byte, 16), make(chan struct{})}
	s, err := Start(t.Context(), d, func(_ context.Context, network string, src, dst netip.AddrPort, c net.Conn) {
		if network != "tcp" || src.Addr().String() != "198.19.0.1" || dst.String() != "198.19.128.1:443" {
			t.Errorf("unexpected tuple %s %s %s", network, src, dst)
			return
		}
		_, _ = io.Copy(c, c)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	client := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol},
	})
	defer client.Destroy()
	link := channel.New(16, 1400, "")
	if err := client.CreateNIC(1, link); err != nil {
		t.Fatal(err)
	}
	addr := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: tcpip.AddrFrom4([4]byte{198, 19, 0, 1}).WithPrefix()}
	if err := client.AddProtocolAddress(1, addr, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	client.AddRoute(tcpip.Route{Destination: header.IPv4EmptySubnet, NIC: 1})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() {
		for {
			pkt := link.ReadContext(ctx)
			if pkt == nil {
				return
			}
			var wire []byte
			for _, part := range pkt.AsSlices() {
				wire = append(wire, part...)
			}
			pkt.DecRef()
			select {
			case d.in <- wire:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case wire := <-d.out:
				pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(wire)})
				link.InjectInbound(ipv4.ProtocolNumber, pkt)
				pkt.DecRef()
			case <-ctx.Done():
				return
			}
		}
	}()
	conn, err := gonet.DialContextTCP(ctx, client, tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{198, 19, 128, 1}), Port: 443}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err = io.ReadFull(conn, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("read %q: %v", buf, err)
	}
}
