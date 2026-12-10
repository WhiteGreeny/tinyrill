package service

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/dial"
)

func TestRoutedSOCKSPreservesUnresolvedDomain(t *testing.T) {
	listeners, err := Reserve("", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listeners.Close()
	addresses := make(chan string, 1)
	listeners.StartWithDial(func(_ context.Context, network, address string) (net.Conn, error) {
		addresses <- address
		a, b := net.Pipe()
		go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
		return a, nil
	}, time.Second)
	conn, err := net.Dial("tcp", listeners.socks.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err = conn.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	var hello [2]byte
	if _, err = io.ReadFull(conn, hello[:]); err != nil || hello != [2]byte{5, 0} {
		t.Fatalf("handshake: %v %v", hello, err)
	}
	host := "unresolvable.customer.invalid"
	request := append([]byte{5, 1, 0, 3, byte(len(host))}, []byte(host)...)
	request = append(request, 1, 187)
	if _, err = conn.Write(request); err != nil {
		t.Fatal(err)
	}
	var reply [10]byte
	if _, err = io.ReadFull(conn, reply[:]); err != nil || reply[1] != 0 {
		t.Fatalf("CONNECT: %v %v", reply, err)
	}
	if got := <-addresses; got != host+":443" {
		t.Fatalf("hostname was changed: %q", got)
	}
	if _, err = conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 5)
	if _, err = io.ReadFull(conn, data); err != nil || string(data) != "hello" {
		t.Fatalf("relay: %q %v", data, err)
	}
}

func TestRoutedHTTPKeepsListenerAndAppliesChangesToNewRequests(t *testing.T) {
	listeners, err := Reserve("127.0.0.1:0", "")
	if err != nil {
		t.Fatal(err)
	}
	defer listeners.Close()
	var selected atomic.Int32
	targets := make(chan string, 3)
	listeners.StartWithDial(func(_ context.Context, network, address string) (net.Conn, error) {
		member := selected.Load()
		if member == 0 {
			return nil, dial.ErrSessionUnavailable
		}
		targets <- address
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			_ = b.SetDeadline(time.Now().Add(3 * time.Second))
			request, err := http.ReadRequest(bufio.NewReader(b))
			if err != nil {
				return
			}
			request.Body.Close()
			body := fmt.Sprintf("member-%d", member)
			fmt.Fprintf(b, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		}()
		return a, nil
	}, time.Second)
	proxyURL, err := url.Parse("http://" + listeners.http.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	for _, member := range []int32{0, 1, 2} {
		selected.Store(member)
		response, err := client.Get("http://unresolvable.customer.invalid/")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if member == 0 {
			if response.StatusCode < 400 {
				t.Fatal("unavailable member accepted a request")
			}
			continue
		}
		if string(body) != fmt.Sprintf("member-%d", member) {
			t.Fatalf("new request used an old route: %s", body)
		}
		if got := <-targets; got != "unresolvable.customer.invalid:80" {
			t.Fatalf("domain changed: %s", got)
		}
	}
}
