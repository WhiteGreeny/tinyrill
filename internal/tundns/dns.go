// Package tundns keeps host DNS state separate from every VPN's resolver.
package tundns

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/miekg/dns"
	"github.com/mythologyli/zju-connect/configs"
)

const (
	ttl       = 30
	retention = 5 * time.Minute
)

var (
	fake         = netip.MustParsePrefix(configs.FakePrefix)
	internalPool = netip.MustParsePrefix("198.18.0.0/16")
)

type entry struct {
	host    string
	expires time.Time
	active  int
}

type Lookup func(context.Context, string) (netip.Addr, error)

type Server struct {
	leases leases
	mode   string
	lookup Lookup
	mu     sync.Mutex
	byIP   map[netip.Addr]*entry
	byName map[string]netip.Addr
	next   netip.Addr
}

func New(mode string, lookup Lookup) *Server {
	return &Server{mode: mode, lookup: lookup, byIP: make(map[netip.Addr]*entry),
		byName: make(map[string]netip.Addr), next: fake.Addr().Next()}
}

func (s *Server) allocate(host string, now time.Time) (netip.Addr, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ip, ok := s.byName[host]; ok {
		if err := s.leases.reserve(ip, now); err != nil {
			return netip.Addr{}, err
		}
		s.byIP[ip].expires = now.Add(retention)
		return ip, nil
	}
	start := s.next
	for {
		ip := s.next
		s.next = ip.Next()
		if !fake.Contains(s.next.Next()) {
			s.next = fake.Addr().Next()
		}
		old := s.byIP[ip]
		if !s.leases.blocked(ip, now) && (old == nil || old.active == 0 && !now.Before(old.expires)) {
			if err := s.leases.reserve(ip, now); err != nil {
				return netip.Addr{}, err
			}
			if old != nil {
				delete(s.byName, old.host)
			}
			s.byName[host] = ip
			s.byIP[ip] = &entry{host: host, expires: now.Add(retention)}
			return ip, nil
		}
		if s.next == start {
			return netip.Addr{}, errors.New("fake-ip pool exhausted")
		}
	}
}

func (s *Server) resolve(ctx context.Context, host string) (netip.Addr, error) {
	if s.mode == "fake-ip" {
		return s.allocate(host, time.Now())
	}
	if s.mode != "redir-host" || s.lookup == nil {
		return netip.Addr{}, errors.New("TUN DNS disabled")
	}
	ip, err := s.lookup(ctx, host)
	if err != nil {
		return netip.Addr{}, err
	}
	if !ip.Is4() || internalPool.Contains(ip) || fake.Contains(ip) {
		return netip.Addr{}, errors.New("customer resolver did not return a real IPv4 address")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if len(s.byIP) >= 32768 {
		for addr, e := range s.byIP {
			if e.active == 0 && !now.Before(e.expires) {
				delete(s.byIP, addr)
			}
		}
		if s.byIP[ip] == nil && len(s.byIP) >= 32768 {
			return netip.Addr{}, errors.New("redir-host cache full")
		}
	}
	e := s.byIP[ip]
	if e == nil || e.active == 0 && !now.Before(e.expires) {
		e = &entry{host: host}
		s.byIP[ip] = e
	} else if e.host != host {
		// Once ambiguous, do not pick the most recent customer.
		e.host = ""
	}
	e.expires = now.Add(ttl * time.Second)
	return ip, nil
}

// Acquire pins the mapping until the TCP stream or UDP association ends.
func (s *Server) Acquire(ip netip.Addr) (string, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.byIP[ip]
	if e == nil || !time.Now().Before(e.expires) {
		if fake.Contains(ip) && s.mode == "fake-ip" || s.leases.blocked(ip, time.Now()) {
			return "", nil, errors.New("unknown or expired fake-ip")
		}
		return ip.String(), func() {}, nil
	}
	if e.host == "" {
		return "", nil, errors.New("ambiguous redir-host address")
	}
	e.active++
	return e.host, func() {
		s.mu.Lock()
		e.active--
		s.mu.Unlock()
	}, nil
}

func (s *Server) answer(ctx context.Context, wire []byte) ([]byte, error) {
	var q, reply dns.Msg
	if err := q.Unpack(wire); err != nil {
		return nil, err
	}
	reply.SetReply(&q)
	reply.RecursionAvailable = true
	if q.Response || q.Opcode != dns.OpcodeQuery || len(q.Question) != 1 || q.Question[0].Qclass != dns.ClassINET {
		reply.Rcode = dns.RcodeFormatError
	} else if question := q.Question[0]; question.Qtype == dns.TypeA {
		host := strings.ToLower(strings.TrimSuffix(question.Name, "."))
		if normalized, err := configs.NormalizeServer(host); err != nil || normalized != net.JoinHostPort(host, "443") || net.ParseIP(host) != nil {
			reply.Rcode = dns.RcodeNameError
		} else if ip, err := s.resolve(ctx, host); err != nil {
			reply.Rcode = dns.RcodeServerFailure
		} else {
			reply.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: question.Name,
				Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl}, A: net.IP(ip.AsSlice())}}
		}
	}
	return reply.Pack()
}

// Serve handles both ordinary UDP DNS and length-prefixed TCP DNS.
func (s *Server) Serve(ctx context.Context, network string, conn net.Conn) {
	buf := make([]byte, 65535)
	for {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
		var n int
		var err error
		if network == "tcp" {
			if _, err = io.ReadFull(conn, buf[:2]); err != nil {
				return
			}
			n, err = io.ReadFull(conn, buf[:binary.BigEndian.Uint16(buf[:2])])
		} else {
			n, err = conn.Read(buf)
		}
		if err != nil {
			return
		}
		query, cancel := context.WithTimeout(ctx, 10*time.Second)
		response, err := s.answer(query, buf[:n])
		cancel()
		if err != nil {
			continue
		}
		if network == "tcp" {
			response = append(binary.BigEndian.AppendUint16(nil, uint16(len(response))), response...)
		}
		if _, err = conn.Write(response); err != nil {
			return
		}
	}
}
