package hostnet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

type fakeAdapter struct {
	closed          chan struct{}
	in              chan []byte
	out             chan []byte
	dns             bool
	activationError error
}

func newFakeAdapter() *fakeAdapter {
	return &fakeAdapter{closed: make(chan struct{}), in: make(chan []byte, 1), out: make(chan []byte, 1)}
}
func (d *fakeAdapter) Activate(dns bool) error {
	d.dns = dns
	return d.activationError
}
func (d *fakeAdapter) Close() error { close(d.closed); return nil }
func (d *fakeAdapter) Read(b []byte) (int, error) {
	select {
	case <-d.closed:
		return 0, net.ErrClosed
	case packet := <-d.out:
		return copy(b, packet), nil
	}
}
func (d *fakeAdapter) Write(b []byte) (int, error) {
	select {
	case <-d.closed:
		return 0, net.ErrClosed
	case d.in <- bytes.Clone(b):
		return len(b), nil
	}
}

func checkBridge(t *testing.T, server, client pipe) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dev := newFakeAdapter()
	done := make(chan error, 1)
	go func() {
		done <- serveDevice(ctx, server, func(mode string) (Device, error) {
			if mode != "fake-ip" {
				return nil, errors.New("incorrect mode")
			}
			return dev, nil
		})
	}()
	remote := newRemote(client, "fake-ip", func() error {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	defer remote.Close()
	if err := remote.Activate(true); err != nil {
		t.Fatal(err)
	}
	packet := []byte{0x45, 0, 0, 20, 0, 0, 0, 0, 64, 17, 0, 0, 198, 19, 0, 1, 198, 19, 0, 2}
	if _, err := remote.Write(packet); err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-dev.in:
		if !bytes.Equal(b, packet) || !dev.dns {
			t.Fatal("incorrect packet or disabled DNS")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	dev.out <- packet
	buf := make([]byte, MTU)
	n, err := remote.Read(buf)
	if err != nil || !bytes.Equal(buf[:n], packet) {
		t.Fatalf("return packet: %x %v", buf[:n], err)
	}
	if err := remote.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-dev.closed:
	default:
		t.Fatal("manager disconnect did not release adapter")
	}
}

func TestServiceBridge(t *testing.T) {
	server, client := net.Pipe()
	checkBridge(t, server, client)
}

func TestServiceActivationFailure(t *testing.T) {
	server, client := net.Pipe()
	dev := newFakeAdapter()
	dev.activationError = errors.New("route conflict")
	done := make(chan error, 1)
	go func() { done <- serveDevice(t.Context(), server, func(string) (Device, error) { return dev, nil }) }()
	remote := newRemote(client, "off", func() error { return nil })
	readDone := make(chan error, 1)
	go func() { _, err := remote.Read(make([]byte, MTU)); readDone <- err }()
	if err := remote.Activate(false); err == nil || !strings.Contains(err.Error(), "route conflict") {
		t.Fatalf("unexpected reply %v", err)
	}
	remote.Close()
	if err := <-readDone; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("read: %v", err)
	}
	if err := <-done; !errors.Is(err, dev.activationError) {
		t.Fatalf("activation: %v", err)
	}
	select {
	case <-dev.closed:
	default:
		t.Fatal("activation failure did not release adapter")
	}
}

func TestServiceRejectsMalformedRequests(t *testing.T) {
	for _, request := range [][]byte{{0, 1}, {bridgeVersion, 255}} {
		server, client := net.Pipe()
		done := make(chan error, 1)
		go func() {
			done <- serveDevice(t.Context(), server, func(string) (Device, error) {
				t.Error("invalid request reached adapter")
				return nil, io.ErrUnexpectedEOF
			})
		}()
		_, _ = client.Write(request)
		client.Close()
		if err := <-done; err == nil {
			t.Fatal("malformed request accepted")
		}
	}
	for _, input := range [][]byte{{0, 0}, {255, 255}, append([]byte{0, 20}, make([]byte, 20)...)} {
		if _, err := readPacket(bytes.NewReader(input), make([]byte, MTU)); err == nil {
			t.Fatal("invalid packet accepted")
		}
	}
}
