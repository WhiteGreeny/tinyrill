package management

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"time"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/hostnet"
	"github.com/mythologyli/zju-connect/internal/routing"
	"github.com/mythologyli/zju-connect/internal/tun"
	"github.com/mythologyli/zju-connect/internal/tundns"
)

type gatewayPreview struct {
	Connection string `json:"connection"`
	Address    string `json:"address"`
	Protocol   string `json:"protocol"`
	Group      string `json:"group,omitempty"`
	Target     string `json:"target,omitempty"`
	Error      string `json:"error,omitempty"`
}

func (c *connectionState) setProfile(p configs.Profile) {
	c.view.Protocol = p.Protocol
	c.gateway = gatewayPreview{Connection: p.ID, Address: p.Server, Protocol: "tcp"}
	if p.OpenVPN != nil {
		c.gateway.Protocol = p.OpenVPN.Network
	}
}

// Called with mu held. Never resolve a customer's gateway while previewing.
func (m *Manager) previewGateway(g gatewayPreview) gatewayPreview {
	host, _, err := net.SplitHostPort(g.Address)
	if err != nil || net.ParseIP(host) == nil && m.config.TUN.DNS.Mode == "off" {
		return g
	}
	var process routing.Process
	if runtime.GOOS == "windows" {
		process.Path = m.executable
	}
	group, _, err := routing.SelectSystem(m.config.TUN, g.Protocol, g.Address, process)
	if err != nil {
		g.Error = safeError(err)
		return g
	}
	if state := m.groups[group]; state != nil {
		d, err := routing.Select(state.view.Config, g.Protocol, g.Address)
		g.Group, g.Target, g.Error = group, d.Target, safeError(err)
		if d.Target == g.Connection {
			g.Error = "gateway would select its own VPN"
		}
	}
	return g
}

type TUNView struct {
	Service  *hostnet.ServiceView `json:"service,omitempty"`
	Gateways []gatewayPreview     `json:"gateways,omitempty"`
	Defaults map[string]string    `json:"defaults"`
	Config   configs.TUN          `json:"config"`
	State    string               `json:"state"`
	Exit     string               `json:"exit,omitempty"`
	Error    string               `json:"error,omitempty"`
	Recovery string               `json:"recovery,omitempty"`
}

type tunPlatform struct {
	detect    func(mode string, preflight bool) (hostnet.Exit, error)
	open      func() (hostnet.Device, error)
	recovered func() error
}

type tunRuntime struct {
	platform tunPlatform
	stack    *tun.Stack
	dns      *tundns.Server
	exit     hostnet.Exit
	cancel   context.CancelFunc
	paths    map[dependency]int
}

type tunRequest struct {
	Action string       `json:"action"`
	Config *configs.TUN `json:"config,omitempty"`
}

func (m *Manager) tunAction(req tunRequest) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	switch req.Action {
	case "start":
		return m.startTUN()
	case "stop":
		return m.stopTUN(nil)
	case "recover":
		if err := m.stopTUN(nil); err != nil {
			return err
		}
		err := hostnet.Recovered()
		m.tunResult(err, err)
		return err
	case "install", "uninstall":
		if req.Action == "uninstall" && (m.tun != nil || m.config.TUN.Enabled) {
			return errors.New("请先停止系统接管，并取消“随管理器启动系统接管”")
		}
		return hostnet.ChangeService(req.Action)
	case "save":
		if req.Config == nil {
			return errors.New("missing tun configuration")
		}
		m.mu.RLock()
		next := cloneConfig(m.config)
		m.mu.RUnlock()
		if m.tun != nil && next.TUN.DNS != req.Config.DNS {
			return errors.New("stop TUN before changing DNS mode")
		}
		next.TUN = *req.Config
		return m.saveConfig(next)
	default:
		return errors.New("unknown TUN action")
	}
}

// opMu serializes all adapter lifecycle operations. Do not hold mu while
// waiting for the host or a forwarding goroutine.
func (m *Manager) startTUN() error {
	return m.startTUNWith(tunPlatform{
		detect: hostnet.Detect,
		open: func() (hostnet.Device, error) {
			return hostnet.OpenManaged(m.ctx, m.config.TUN.DNS.Mode)
		},
		recovered: hostnet.Recovered,
	})
}

func (m *Manager) startTUNWith(platform tunPlatform) (err error) {
	if m.tun != nil {
		return nil
	}
	if err = m.ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	config := cloneConfig(m.config)
	m.tunView = TUNView{State: "starting"}
	m.mu.Unlock()
	var dev hostnet.Device
	var rt *tunRuntime
	defer func() {
		if err == nil {
			return
		}
		var cleanup error
		if rt != nil {
			rt.cancel()
		}
		if rt != nil && rt.stack != nil {
			cleanup = rt.stack.Close()
		} else if dev != nil {
			cleanup = dev.Close()
		}
		cleanup = errors.Join(cleanup, platform.recovered())
		m.tunResult(err, cleanup)
		err = errors.Join(err, cleanup)
	}()
	config.TUN.Enabled = true
	if err = config.Validate(); err != nil {
		return err
	}
	if err = platform.recovered(); err != nil {
		return err
	}
	mode := config.TUN.DNS.Mode
	exit, err := platform.detect(mode, true)
	if err != nil {
		return err
	}
	dev, err = platform.open()
	if err != nil {
		return fmt.Errorf("open system TUN: %w", err)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	rt = &tunRuntime{platform: platform, exit: exit, cancel: cancel, paths: make(map[dependency]int)}
	rt.dns = tundns.New(mode, m.resolveSystem)
	if err = rt.dns.LoadLeases(m.dir); err != nil {
		return err
	}
	rt.stack, err = tun.Start(ctx, dev, m.handleSystem)
	if err != nil {
		return err
	}
	// Publish the bound DIRECT dialer before any capture route becomes visible.
	m.mu.Lock()
	m.tun = rt
	m.mu.Unlock()
	if err = dev.Activate(mode != "off"); err != nil {
		return fmt.Errorf("activate system routes or DNS: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	m.tunView = TUNView{State: "running", Exit: exit.Name}
	m.mu.Unlock()
	m.logs.add(LogRecord{Source: "tun", Message: "system TUN started via " + exit.Name})
	go m.watchTUN(ctx, rt, mode)
	return nil
}

func (m *Manager) watchTUN(ctx context.Context, rt *tunRuntime, mode string) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case err := <-rt.stack.Errors():
			m.opMu.Lock()
			if m.tun == rt {
				_ = m.stopTUN(fmt.Errorf("TUN device failed: %w", err))
			}
			m.opMu.Unlock()
			return
		case <-ticker.C:
			exit, err := rt.platform.detect(mode, false)
			m.mu.Lock()
			if m.tun == rt {
				// An unavailable interface must not turn into an unbound dial.
				if err != nil && m.tunView.Error != safeError(err) {
					m.logs.add(LogRecord{Source: "tun", Message: safeError(err)})
				}
				rt.exit = exit
				m.tunView.Exit, m.tunView.Error = exit.Name, safeError(err)
			}
			m.mu.Unlock()
		}
	}
}

func (m *Manager) stopTUN(cause error) error {
	m.mu.Lock()
	rt := m.tun
	if rt == nil {
		m.mu.Unlock()
		return nil
	}
	m.tunView.State = "stopping"
	m.mu.Unlock()
	rt.cancel()
	err := rt.stack.Close()
	err = errors.Join(err, rt.platform.recovered())
	m.tunResult(cause, err)
	return err
}

func (m *Manager) tunResult(cause, cleanup error) {
	view := TUNView{State: "stopped", Recovery: "adapter released"}
	if cleanup != nil {
		view.Recovery = safeError(cleanup)
	}
	message := "system TUN stopped"
	if err := errors.Join(cause, cleanup); err != nil {
		view.State, view.Error = "failed", safeError(err)
		message = "system TUN failed: " + view.Error
	}
	m.mu.Lock()
	m.tun, m.tunView = nil, view
	m.mu.Unlock()
	m.logs.add(LogRecord{Source: "tun", Message: message})
}

func (m *Manager) DialDirect(ctx context.Context, network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	m.mu.RLock()
	rt := m.tun
	if rt != nil {
		exit := rt.exit
		m.mu.RUnlock()
		return exit.Dial(ctx, network, address)
	}
	m.mu.RUnlock()
	return (&net.Dialer{}).DialContext(ctx, strings.TrimSuffix(network, "4")+"4", address)
}
