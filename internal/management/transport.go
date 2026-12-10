package management

import (
	"bufio"
	"context"
	"crypto/subtle"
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

// The worker's private data socket is authenticated, supports only one TCP
// stream per socket and carries the original destination without DNS lookup.
type dataRequest struct {
	Token   string `json:"token"`
	Network string `json:"network"`
	Address string `json:"address"`
}
type dataReply struct {
	Error string `json:"error,omitempty"`
}

type dataEndpoint struct {
	listener net.Listener
	token    string
	mu       sync.Mutex
	dial     client.DialContextFunc
	session  context.Context
	cancel   context.CancelFunc
	streams  map[net.Conn]struct{}
	closed   bool
	wg       sync.WaitGroup
}

func newDataEndpoint(token string) (*dataEndpoint, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	e := &dataEndpoint{listener: listener, token: token, streams: make(map[net.Conn]struct{})}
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

func (e *dataEndpoint) Clear() {
	e.mu.Lock()
	e.dial = nil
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
	fn, session := e.dial, e.session
	e.mu.Unlock()
	if fn == nil || session == nil {
		_ = json.NewEncoder(conn).Encode(dataReply{Error: dial.ErrSessionUnavailable.Error()})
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
	service.Relay(&bufferedConn{Conn: conn, reader: reader}, remote)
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
	if err = json.NewEncoder(conn).Encode(dataRequest{Token: token, Network: network, Address: destination}); err != nil {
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
	return &bufferedConn{Conn: conn, reader: reader}, nil
}

var _ io.ReadWriteCloser = (*bufferedConn)(nil)
