package hostnet

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// The service accepts a single activation request and then only IPv4 packets.
// No paths, routing commands, DNS server addresses or credentials cross this link.
type pipe interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

const bridgeVersion = 1

var modes = [...]string{"off", "redir-host", "fake-ip"}

type remoteDevice struct {
	conn        pipe
	reader      *bufio.Reader
	mode        string
	ready       chan struct{}
	closed      chan struct{}
	waitStopped func() error
	once        sync.Once
	err         error
}

func newRemote(conn pipe, mode string, waitStopped func() error) *remoteDevice {
	return &remoteDevice{conn: conn, reader: bufio.NewReaderSize(conn, 64<<10), mode: mode,
		ready: make(chan struct{}), closed: make(chan struct{}), waitStopped: waitStopped}
}

func (d *remoteDevice) Activate(dns bool) error {
	if dns != (d.mode != "off") {
		return errors.New("TUN DNS mode changed during activation")
	}
	for i, mode := range modes {
		if d.mode != mode {
			continue
		}
		if err := d.conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
			return err
		}
		if _, err := d.conn.Write([]byte{bridgeVersion, byte(i)}); err != nil {
			return err
		}
		var status [2]byte
		if _, err := io.ReadFull(d.reader, status[:]); err != nil {
			return fmt.Errorf("TUN service activation: %w", err)
		}
		if size := binary.BigEndian.Uint16(status[:]); size != 0 {
			if size > 2048 {
				return errors.New("invalid TUN service reply")
			}
			body := make([]byte, size)
			if _, err := io.ReadFull(d.reader, body); err != nil {
				return err
			}
			return fmt.Errorf("TUN service: %s", body)
		}
		if err := d.conn.SetDeadline(time.Time{}); err != nil {
			return err
		}
		close(d.ready)
		return nil
	}
	return errors.New("unknown TUN DNS mode")
}

func (d *remoteDevice) Read(p []byte) (int, error) {
	select {
	case <-d.ready:
		return readPacket(d.reader, p)
	case <-d.closed:
		return 0, net.ErrClosed
	}
}

func (d *remoteDevice) Write(p []byte) (int, error) {
	select {
	case <-d.ready:
		return writePacket(d.conn, p)
	case <-d.closed:
		return 0, net.ErrClosed
	}
}

func (d *remoteDevice) Close() error {
	d.once.Do(func() {
		close(d.closed)
		d.err = errors.Join(d.conn.Close(), d.waitStopped())
	})
	return d.err
}

func validIPv4(p []byte) bool {
	return len(p) >= 20 && len(p) <= MTU && p[0]>>4 == 4 &&
		p[0]&15 >= 5 && int(p[0]&15)*4 <= len(p) && int(binary.BigEndian.Uint16(p[2:4])) == len(p)
}

func readPacket(r io.Reader, p []byte) (int, error) {
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(header[:]))
	if n < 20 || n > MTU || n > len(p) {
		return 0, errors.New("invalid TUN packet length")
	}
	if _, err := io.ReadFull(r, p[:n]); err != nil {
		return 0, err
	}
	if !validIPv4(p[:n]) {
		return 0, errors.New("invalid TUN IPv4 packet")
	}
	return n, nil
}

func writePacket(w io.Writer, p []byte) (int, error) {
	if !validIPv4(p) {
		return 0, errors.New("invalid TUN IPv4 packet")
	}
	var frame [MTU + 2]byte
	binary.BigEndian.PutUint16(frame[:2], uint16(len(p)))
	copy(frame[2:], p)
	if _, err := w.Write(frame[:len(p)+2]); err != nil {
		return 0, err
	}
	return len(p), nil
}

func serveDevice(ctx context.Context, conn pipe, open func(string) (Device, error)) error {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return err
	}
	var request [2]byte
	if _, err := io.ReadFull(conn, request[:]); err != nil {
		return err
	}
	if request[0] != bridgeVersion || int(request[1]) >= len(modes) {
		return errors.New("unsupported TUN service request")
	}
	mode := modes[request[1]]
	dev, err := open(mode)
	if err == nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		} else {
			err = dev.Activate(mode != "off")
		}
	}
	if err != nil {
		if dev != nil {
			err = errors.Join(err, dev.Close())
		}
		msg := []byte(err.Error())
		msg = msg[:min(len(msg), 2048)]
		_, _ = conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(msg))), msg...))
		return err
	}
	if _, err := conn.Write([]byte{0, 0}); err != nil {
		return errors.Join(err, dev.Close())
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return errors.Join(err, dev.Close())
	}
	result := make(chan error, 2)
	go func() {
		r := bufio.NewReaderSize(conn, 64<<10)
		buf := make([]byte, MTU)
		for {
			n, err := readPacket(r, buf)
			if err == nil {
				_, err = dev.Write(buf[:n])
			}
			if err != nil {
				result <- err
				return
			}
		}
	}()
	go func() {
		buf := make([]byte, 65535)
		for {
			n, err := dev.Read(buf)
			if err == nil {
				if !validIPv4(buf[:n]) {
					continue
				}
				_, err = writePacket(conn, buf[:n])
			}
			if err != nil {
				result <- err
				return
			}
		}
	}()
	// Closing either side interrupts the other pump, including on manager death.
	first := <-result
	conn.Close()
	cleanup := dev.Close()
	<-result
	if errors.Is(first, io.EOF) || ctx.Err() != nil {
		return cleanup
	}
	return errors.Join(first, cleanup)
}
