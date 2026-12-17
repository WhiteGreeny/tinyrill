package service

import (
	"net"
	"time"
)

// RelayDatagrams copies one message per write. Traffic in either direction
// refreshes both deadlines. Closing either endpoint wakes the other reader.
func RelayDatagrams(a, b net.Conn) {
	refresh := func() {
		deadline := time.Now().Add(2 * time.Minute)
		_ = a.SetDeadline(deadline)
		_ = b.SetDeadline(deadline)
	}
	refresh()
	done := make(chan struct{}, 2)
	transfer := func(dst, src net.Conn) {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 65535)
		for {
			n, err := src.Read(buf)
			if err != nil {
				return
			}
			refresh()
			if written, err := dst.Write(buf[:n]); err != nil || written != n {
				return
			}
		}
	}
	go transfer(a, b)
	go transfer(b, a)
	<-done
	a.Close()
	b.Close()
	<-done
}
