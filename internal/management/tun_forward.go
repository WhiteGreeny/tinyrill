package management

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/hostnet"
	"github.com/mythologyli/zju-connect/internal/routing"
	"github.com/mythologyli/zju-connect/service"
)

func (m *Manager) systemDecision(network, address string, process routing.Process) (routing.Decision, LogRecord, error) {
	record := LogRecord{Source: "tun", Protocol: network, Target: address}
	if process.Path != "" {
		record.Process = filepath.Base(process.Path)
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	group, rule, err := routing.SelectSystem(m.config.TUN, network, address, process)
	record.Group, record.SystemRule = group, rule
	if err != nil {
		return routing.Decision{}, record, err
	}
	g := m.groups[group]
	if g == nil {
		return routing.Decision{}, record, errors.New("TUN group unavailable")
	}
	d, err := routing.Select(g.view.Config, network, address)
	record.Rule, record.Connection = d.Rule, d.Target
	return d, record, err
}

func (m *Manager) resolveSystem(ctx context.Context, host string) (ip netip.Addr, err error) {
	d, record, err := m.systemDecision("dns", host, routing.Process{})
	defer func() {
		record.Message = "DNS resolved"
		if err != nil {
			record.Message = safeError(err)
		}
		m.logs.add(record)
	}()
	if err != nil {
		return netip.Addr{}, err
	}
	if d.Target == configs.Direct {
		m.mu.RLock()
		if m.tun == nil {
			m.mu.RUnlock()
			return netip.Addr{}, net.ErrClosed
		}
		exit := m.tun.exit
		m.mu.RUnlock()
		return exit.Lookup(ctx, host)
	}
	conn, err := m.DialConnection(ctx, d.Target, "dns", host)
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	var raw [4]byte
	if _, err := io.ReadFull(conn, raw[:]); err != nil {
		return netip.Addr{}, err
	}
	return netip.AddrFrom4(raw), nil
}

func (m *Manager) handleSystem(ctx context.Context, network string, src, dst netip.AddrPort, local net.Conn) {
	m.mu.RLock()
	rt, config := m.tun, m.config.TUN
	m.mu.RUnlock()
	if rt == nil || ctx.Err() != nil {
		return
	}
	if dst.Port() == 53 && config.DNS.Mode != "off" {
		rt.dns.Serve(ctx, network, local)
		return
	}
	host, release, err := rt.dns.Acquire(dst.Addr())
	if err != nil {
		m.logs.add(LogRecord{Source: "tun", Protocol: network, Target: dst.String(), Message: safeError(err)})
		return
	}
	defer release()
	address := net.JoinHostPort(host, strconv.Itoa(int(dst.Port())))
	process, ownerErr := hostnet.Owner(network, src, dst)
	d, record, err := m.systemDecision(network, address, process)
	if ownerErr != nil {
		for _, r := range config.Rules {
			if r.ProcessName != "" || r.ProcessPath != "" {
				record.Process = safeError(ownerErr)
				break
			}
		}
	}
	var remote net.Conn
	if err == nil {
		var done func()
		done, err = m.trackDependency(rt, process.PID, d.Target)
		if err == nil {
			defer done()
			dialCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			remote, err = routing.Forward(dialCtx, d, m, network, address)
			cancel()
		}
	}
	if err != nil {
		record.Message = safeError(err)
		m.logs.add(record)
		return
	}
	record.Message = "connection opened"
	m.logs.add(record)
	defer remote.Close()
	stop := context.AfterFunc(ctx, func() { remote.Close() })
	defer stop()
	if network == "udp" {
		service.RelayDatagrams(local, remote)
	} else {
		service.Relay(local, remote)
	}
}

type sessionID struct {
	id                string
	epoch, generation uint64
}

type dependency struct{ from, to sessionID }

// Only managed worker sockets create edges. A group can legitimately appear
// many times. A restarted worker or reauthenticated session has a new identity.
func (m *Manager) trackDependency(rt *tunRuntime, pid int, target string) (func(), error) {
	noop := func() {}
	if pid == 0 || target == configs.Direct {
		return noop, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var from, to sessionID
	for id, c := range m.connections {
		if c.worker == nil {
			continue
		}
		key := sessionID{id, c.epoch, c.view.Status.Generation}
		if c.view.Status.PID == pid {
			from = key
		}
		if id == target {
			to = key
		}
	}
	if from.id == "" || to.id == "" {
		return noop, nil
	}
	seen := map[sessionID]bool{}
	var reachesSource func(sessionID) bool
	reachesSource = func(current sessionID) bool {
		if current == from {
			return true
		}
		if seen[current] {
			return false
		}
		seen[current] = true
		for edge := range rt.paths {
			if edge.from == current && reachesSource(edge.to) {
				return true
			}
		}
		return false
	}
	if reachesSource(to) {
		return nil, fmt.Errorf("VPN routing cycle from %s to %s", from.id, to.id)
	}
	edge := dependency{from, to}
	rt.paths[edge]++
	return func() {
		m.mu.Lock()
		rt.paths[edge]--
		if rt.paths[edge] == 0 {
			delete(rt.paths, edge)
		}
		m.mu.Unlock()
	}, nil
}
