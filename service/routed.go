package service

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/mythologyli/zju-connect/client"
)

// StartWithDial preserves the original hostname until the caller selects a
// connection. No group listener owns a resolver or a particular VPN session.
func (s *Listeners) StartWithDial(fn client.DialContextFunc, timeout time.Duration) {
	dial := s.wrapDial(fn, timeout)
	if s.http != nil {
		s.proxy = newHTTPProxyWithDial(dial)
		s.proxy.diagnostics = &s.diagnostics
		// A later HTTP request must observe the current group rules, rather than
		// reusing a connection selected before a rule update.
		s.proxy.client.Transport.(*http.Transport).DisableKeepAlives = true
		s.server = newHTTPServer(s.http.Addr().String(), s.proxy)
		s.server.BaseContext = func(net.Listener) context.Context { return s.ctx }
		s.serve(func() error { return s.server.Serve(&trackingListener{Listener: s.http, pool: &s.pool}) })
	}
	if s.socks != nil {
		listener := &trackingListener{Listener: s.socks, pool: &s.pool, handshakeTimeout: 30 * time.Second}
		s.serve(func() error {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return err
				}
				s.wg.Add(1)
				go func() { defer s.wg.Done(); defer conn.Close(); s.routedSOCKS(conn, dial) }()
			}
		})
	}
}

func (s *Listeners) routedSOCKS(conn net.Conn, dial client.DialContextFunc) {
	var head [2]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil || head[0] != 5 || head[1] == 0 {
		return
	}
	methods := make([]byte, int(head[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	noAuth := false
	for _, method := range methods {
		noAuth = noAuth || method == 0
	}
	if !noAuth {
		_, _ = conn.Write([]byte{5, 255})
		return
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		return
	}
	var request [4]byte
	if _, err := io.ReadFull(conn, request[:]); err != nil || request[0] != 5 || request[2] != 0 {
		return
	}
	reply := func(code byte) error {
		_, err := conn.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
		return err
	}
	if request[1] != 1 {
		_ = reply(7)
		return
	}
	var host string
	switch request[3] {
	case 1:
		var ip [4]byte
		if _, err := io.ReadFull(conn, ip[:]); err != nil {
			return
		}
		host = net.IP(ip[:]).String()
	case 3:
		var length [1]byte
		if _, err := io.ReadFull(conn, length[:]); err != nil || length[0] == 0 {
			return
		}
		name := make([]byte, int(length[0]))
		if _, err := io.ReadFull(conn, name); err != nil {
			return
		}
		host = string(name)
	default:
		_ = reply(8)
		return
	}
	var port [2]byte
	if _, err := io.ReadFull(conn, port[:]); err != nil {
		return
	}
	address := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port[:]))))
	// The listener timeout covers the SOCKS handshake; dialing is bounded by
	// the chosen connection's context and must honor its configured timeout.
	_ = conn.SetDeadline(time.Time{})
	remote, err := dial(s.ctx, "tcp", address)
	if err != nil {
		_ = reply(1)
		return
	}
	defer remote.Close()
	if reply(0) != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	Relay(conn, remote)
}

// Relay preserves TCP half-close while the owning listener/session can close
// both tracked streams on shutdown. It returns after both copies have ended.
func Relay(a, b net.Conn) {
	done := make(chan error, 2)
	copyStream := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if half, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		} else {
			_ = dst.Close()
		}
		done <- err
	}
	go copyStream(a, b)
	go copyStream(b, a)
	if err := <-done; err != nil && !errors.Is(err, net.ErrClosed) {
		_ = a.Close()
		_ = b.Close()
	}
	<-done
}
