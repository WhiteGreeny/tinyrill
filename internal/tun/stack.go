// Package tun terminates host TCP streams and UDP associations in a dedicated
// IPv4 stack. The stack never shares NICs or addresses with a VPN session.
package tun

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"sync"

	"github.com/mythologyli/zju-connect/internal/hostnet"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

type Handler func(context.Context, string, netip.AddrPort, netip.AddrPort, net.Conn)

type Stack struct {
	ctx    context.Context
	cancel context.CancelFunc
	dev    hostnet.Device
	link   *channel.Endpoint
	stack  *stack.Stack
	handle Handler
	errors chan error
	pumps  sync.WaitGroup
	mu     sync.Mutex
	closed bool
	active int
	flows  sync.WaitGroup
}

func Start(parent context.Context, dev hostnet.Device, handle Handler) (*Stack, error) {
	ctx, cancel := context.WithCancel(parent)
	s := &Stack{ctx: ctx, cancel: cancel, dev: dev, handle: handle,
		link: channel.New(512, hostnet.MTU, ""), errors: make(chan error, 1)}
	n := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	s.stack = n
	err := n.CreateNIC(1, s.link)
	if err == nil {
		err = n.SetPromiscuousMode(1, true)
	}
	if err == nil {
		err = n.SetSpoofing(1, true)
	}
	if err != nil {
		cancel()
		n.Destroy()
		return nil, fmt.Errorf("TUN network stack: %s", err)
	}
	n.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	n.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(n, 0, 512, s.acceptTCP).HandlePacket)
	n.SetTransportProtocolHandler(udp.ProtocolNumber, s.acceptUDP)
	s.pumps.Add(2)
	go s.read()
	go s.write()
	return s, nil
}

func (s *Stack) reserve() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.active >= 2048 {
		return false
	}
	s.flows.Add(1)
	s.active++
	return true
}

func (s *Stack) release() {
	s.mu.Lock()
	s.active--
	s.mu.Unlock()
	s.flows.Done()
}

func (s *Stack) acceptTCP(r *tcp.ForwarderRequest) {
	if !s.reserve() {
		r.Complete(true)
		return
	}
	defer s.release()
	id := r.ID()
	var queue waiter.Queue
	ep, err := r.CreateEndpoint(&queue)
	r.Complete(err != nil)
	if err == nil {
		s.serve("tcp", id, gonet.NewTCPConn(&queue, ep))
	}
}

func (s *Stack) acceptUDP(id stack.TransportEndpointID, packet *stack.PacketBuffer) bool {
	if !s.reserve() {
		return false
	}
	// Register synchronously before the next packet for this tuple arrives.
	var queue waiter.Queue
	r := udp.NewForwarderRequest(s.stack, id, packet)
	ep, err := r.CreateEndpoint(&queue)
	if err != nil {
		s.release()
		return false
	}
	go func() {
		defer s.release()
		s.serve("udp", id, gonet.NewUDPConn(&queue, ep))
	}()
	return true
}

func (s *Stack) serve(network string, id stack.TransportEndpointID, conn net.Conn) {
	defer conn.Close()
	stop := context.AfterFunc(s.ctx, func() { conn.Close() })
	defer stop()
	src := netip.AddrPortFrom(netip.AddrFrom4(id.RemoteAddress.As4()), id.RemotePort)
	dst := netip.AddrPortFrom(netip.AddrFrom4(id.LocalAddress.As4()), id.LocalPort)
	s.handle(s.ctx, network, src, dst, conn)
}

func (s *Stack) Errors() <-chan error { return s.errors }

func (s *Stack) fail(err error) {
	select {
	case s.errors <- err:
	default:
	}
}

func (s *Stack) read() {
	defer s.pumps.Done()
	buf := make([]byte, 65535)
	for s.ctx.Err() == nil {
		n, err := s.dev.Read(buf)
		if err != nil {
			s.fail(err)
			return
		}
		if n < 20 || buf[0]>>4 != 4 {
			continue
		}
		packet := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(append([]byte(nil), buf[:n]...))})
		s.link.InjectInbound(header.IPv4ProtocolNumber, packet)
		packet.DecRef()
	}
}

func (s *Stack) write() {
	defer s.pumps.Done()
	buf := make([]byte, 0, hostnet.MTU)
	for s.ctx.Err() == nil {
		packet := s.link.ReadContext(s.ctx)
		if packet == nil {
			return
		}
		buf = buf[:0]
		for _, part := range packet.AsSlices() {
			buf = append(buf, part...)
		}
		packet.DecRef()
		if _, err := s.dev.Write(buf); err != nil {
			s.fail(err)
			return
		}
	}
}

func (s *Stack) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	err := s.dev.Close()
	s.pumps.Wait()
	s.stack.Close()
	s.flows.Wait()
	s.stack.Wait()
	return err
}
