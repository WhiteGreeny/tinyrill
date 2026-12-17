package management

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/dial"
	"github.com/mythologyli/zju-connect/service"
)

// The worker's private data socket is authenticated, carries one TCP stream,
// framed UDP session or IPv4 lookup and keeps the original destination.
type dataRequest struct {
	Generation uint64 `json:"generation"`
	Token      string `json:"token"`
	Network    string `json:"network"`
	Address    string `json:"address"`
}
type dataReply struct {
	Error string `json:"error,omitempty"`
}

type dataEndpoint struct {
	generation func() uint64
	listener   net.Listener
	token      string
	mu         sync.Mutex
	dial       client.DialContextFunc
	resolve    func(context.Context, string) (net.IP, error)
	session    context.Context
	cancel     context.CancelFunc
	streams    map[net.Conn]struct{}
	closed     bool
	wg         sync.WaitGroup
}

func newDataEndpoint(token string) (*dataEndpoint, error) {
	return newSessionEndpoint(token, nil)
}

func newSessionEndpoint(token string, generation func() uint64) (*dataEndpoint, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	e := &dataEndpoint{generation: generation, listener: listener, token: token, streams: make(map[net.Conn]struct{})}
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			e.mu.Lock()
			if e.closed || len(e.streams) >= 2048 {
				e.mu.Unlock()
				conn.Close()
				continue
			}
			e.streams[conn] = struct{}{}
			e.wg.Add(1)
			e.mu.Unlock()
			go e.serve(conn)
		}
	}()
	return e, nil
}

func (e *dataEndpoint) Set(fn client.DialContextFunc) {
	e.Clear()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.dial = fn
	e.session, e.cancel = context.WithCancel(context.Background())
}

func (e *dataEndpoint) SetResolver(fn func(context.Context, string) (net.IP, error)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.closed && e.dial != nil {
		e.resolve = fn
	}
}

func (e *dataEndpoint) Clear() {
	e.mu.Lock()
	e.dial, e.resolve = nil, nil
	if e.cancel != nil {
		e.cancel()
		e.cancel = nil
	}
	for conn := range e.streams {
		_ = conn.Close()
	}
	e.mu.Unlock()
}

func (e *dataEndpoint) Close() {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
	_ = e.listener.Close()
	e.Clear()
	e.wg.Wait()
}

func readFrame(reader *bufio.Reader, target any) error {
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return err
	}
	if len(line) > 16<<10 {
		return errors.New("internal frame exceeds limit")
	}
	return json.Unmarshal(line, target)
}

func (e *dataEndpoint) serve(conn net.Conn) {
	defer e.wg.Done()
	defer func() { conn.Close(); e.mu.Lock(); delete(e.streams, conn); e.mu.Unlock() }()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	reader := bufio.NewReaderSize(conn, 16<<10)
	var request dataRequest
	if readFrame(reader, &request) != nil || subtle.ConstantTimeCompare([]byte(request.Token), []byte(e.token)) != 1 {
		return
	}
	request.Token = ""
	e.mu.Lock()
	fn, session, resolve := e.dial, e.session, e.resolve
	e.mu.Unlock()
	if fn == nil || session == nil || (e.generation != nil && request.Generation != e.generation()) {
		_ = json.NewEncoder(conn).Encode(dataReply{Error: dial.ErrSessionUnavailable.Error()})
		return
	}
	if request.Network == "dns" {
		if resolve == nil {
			_ = json.NewEncoder(conn).Encode(dataReply{Error: "customer DNS unavailable"})
			return
		}
		ctx, cancel := context.WithTimeout(session, 10*time.Second)
		defer cancel()
		ip, err := resolve(ctx, request.Address)
		if err == nil && ip.To4() == nil {
			err = dial.ErrAddressFamily
		}
		if json.NewEncoder(conn).Encode(dataReply{Error: safeError(err)}) == nil && err == nil {
			_, _ = conn.Write(ip.To4())
		}
		return
	}
	// Set publishes an authorized dial function with the customer's timeout.
	// The initial socket deadline bounds only the authenticated frame exchange.
	_ = conn.SetDeadline(time.Time{})
	remote, err := fn(session, request.Network, request.Address)
	if err != nil {
		_ = json.NewEncoder(conn).Encode(dataReply{Error: safeError(err)})
		return
	}
	defer remote.Close()
	stop := context.AfterFunc(session, func() { conn.Close(); remote.Close() })
	defer stop()
	if json.NewEncoder(conn).Encode(dataReply{}) != nil {
		return
	}
	_ = conn.SetDeadline(time.Time{})
	local := &bufferedConn{Conn: conn, reader: reader}
	if request.Network == "udp" || request.Network == "udp4" {
		service.RelayDatagrams(&packetConn{Conn: local}, remote)
		return
	}
	service.Relay(local, remote)
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
func (c *bufferedConn) CloseWrite() error {
	if conn, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return conn.CloseWrite()
	}
	return c.Conn.Close()
}

func dialData(ctx context.Context, address, token, network, destination string) (net.Conn, error) {
	return dialSession(ctx, address, dataRequest{Token: token, Network: network, Address: destination})
}

func dialSession(ctx context.Context, address string, request dataRequest) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return nil, errors.New("invalid worker endpoint")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", address)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline := time.Now().Add(30 * time.Second)
	if value, ok := ctx.Deadline(); ok {
		deadline = value
	}
	_ = conn.SetDeadline(deadline)
	if err = json.NewEncoder(conn).Encode(request); err != nil {
		conn.Close()
		return nil, err
	}
	reader := bufio.NewReaderSize(conn, 16<<10)
	var reply dataReply
	if err = readFrame(reader, &reply); err != nil {
		conn.Close()
		return nil, err
	}
	if reply.Error != "" {
		conn.Close()
		return nil, errors.New(reply.Error)
	}
	if !stop() || ctx.Err() != nil {
		conn.Close()
		return nil, ctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})
	local := &bufferedConn{Conn: conn, reader: reader}
	if request.Network == "udp" || request.Network == "udp4" {
		return &packetConn{Conn: local}, nil
	}
	return local, nil
}

var _ io.ReadWriteCloser = (*bufferedConn)(nil)

// packetConn uses a two-byte length prefix even for empty datagrams.
type packetConn struct {
	net.Conn
	readMu, writeMu sync.Mutex
}

func (c *packetConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	var header [2]byte
	if _, err := io.ReadFull(c.Conn, header[:]); err != nil {
		return 0, err
	}
	size := int(binary.BigEndian.Uint16(header[:]))
	if size > len(p) {
		if _, err := io.CopyN(io.Discard, c.Conn, int64(size)); err != nil {
			return 0, err
		}
		return 0, io.ErrShortBuffer
	}
	return io.ReadFull(c.Conn, p[:size])
}

func (c *packetConn) Write(p []byte) (int, error) {
	if len(p) > 65535 {
		return 0, errors.New("UDP datagram exceeds frame limit")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	var header [2]byte
	binary.BigEndian.PutUint16(header[:], uint16(len(p)))
	if _, err := c.Conn.Write(header[:]); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	return c.Conn.Write(p)
}
