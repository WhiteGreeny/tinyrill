// Package management owns per-user background connections and group listeners.
package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mythologyli/zju-connect/client/authchallenge"
	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/dial"
	"github.com/mythologyli/zju-connect/internal/hostnet"
	"github.com/mythologyli/zju-connect/internal/instance"
	"github.com/mythologyli/zju-connect/internal/routing"
	"github.com/mythologyli/zju-connect/internal/securefile"
	"github.com/mythologyli/zju-connect/service"
	"go.yaml.in/yaml/v3"
)

type ConnectionView struct {
	ResourceMode    string                    `json:"resource_mode,omitempty"`
	Config          configs.ManagedConnection `json:"config"`
	Protocol        string                    `json:"protocol"`
	Status          instance.Status           `json:"status"`
	Error           string                    `json:"error,omitempty"`
	PendingAuth     bool                      `json:"pending_auth"`
	Restarts        int                       `json:"restarts"`
	ManuallyStopped bool                      `json:"manually_stopped"`
}

type GroupView struct {
	Enabled bool          `json:"enabled"`
	TUN     bool          `json:"tun"`
	Config  configs.Group `json:"config"`
	State   string        `json:"state"`
	Error   string        `json:"error,omitempty"`
}

type Snapshot struct {
	TUN           TUNView          `json:"tun"`
	SchemaVersion int              `json:"schema_version"`
	PID           int              `json:"pid"`
	SummaryState  string           `json:"summary_state"`
	Connections   []ConnectionView `json:"connections"`
	Groups        []GroupView      `json:"groups"`
}

// A listening group can accept clients even when none of its VPN connections is ready.
// Only a ready connection should turn the overall indicator green.
func (s Snapshot) summaryState() string {
	state := "stopped"
	consider := func(candidate string) {
		if summaryPriority(candidate) > summaryPriority(state) {
			state = candidate
		}
	}
	if s.TUN.State == "failed" || s.TUN.Error != "" {
		consider("failed")
	}
	for _, g := range s.Groups {
		consider(g.State)
	}
	for _, c := range s.Connections {
		consider(c.Status.State)
		if c.PendingAuth {
			consider("waiting_auth")
		}
	}
	return state
}

const (
	summaryInactive = iota
	summaryReady
	summaryTransition
	summaryWaitingAuth
	summaryFailure
)

func summaryPriority(state string) int {
	switch state {
	case "failed", "listener_error":
		return summaryFailure
	case "waiting_auth":
		return summaryWaitingAuth
	case "starting", "idle", "connecting", "authenticating", "reconnecting", "stopping":
		return summaryTransition
	case "ready":
		return summaryReady
	default:
		return summaryInactive
	}
}

type connectionState struct {
	gateway   gatewayPreview
	view      ConnectionView
	worker    *workerProcess
	desired   bool
	epoch     uint64
	challenge *authchallenge.Challenge
	submitted bool
}

type groupState struct {
	view      GroupView
	listeners *service.Listeners
}

type Manager struct {
	tun             *tunRuntime
	tunView         TUNView
	opMu            sync.Mutex
	mu              sync.RWMutex
	ctx             context.Context
	cancel          context.CancelFunc
	dir, executable string
	config          configs.Manager
	connections     map[string]*connectionState
	groups          map[string]*groupState
	manualStopped   map[string]bool
	logs            *journal
	workerCommand   func(configs.ManagedConnection) *exec.Cmd
}

func DefaultDirectory() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "tinyrill", "manager"), nil
}

func newManager(ctx context.Context, dir string, config configs.Manager) (*Manager, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	logs, err := openJournal(filepath.Join(dir, "logs"), config.Logs)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	m := &Manager{tunView: TUNView{State: "stopped"}, ctx: ctx, cancel: cancel, dir: dir, executable: executable, config: config, logs: logs,
		connections: make(map[string]*connectionState), groups: make(map[string]*groupState), manualStopped: make(map[string]bool)}
	if data, err := securefile.ReadLimited(filepath.Join(dir, "stopped.json"), 64<<10); err == nil {
		if json.Unmarshal(data, &m.manualStopped) != nil {
			logs.close()
			cancel()
			return nil, errors.New("invalid stopped connection state")
		}
	} else if !os.IsNotExist(err) {
		logs.close()
		cancel()
		return nil, err
	}
	if m.manualStopped == nil {
		m.manualStopped = make(map[string]bool)
	}
	for _, c := range config.Connections {
		m.connections[c.ID] = &connectionState{view: ConnectionView{Config: c, Status: instance.Status{SchemaVersion: 1, Customer: c.ID, State: "stopped"}}}
		if p, err := configs.LoadManagedProfile(c.Config); err == nil {
			m.connections[c.ID].setProfile(p)
		}
	}
	m.syncGroups()
	return m, nil
}

func (m *Manager) snapshot() Snapshot {
	serviceStatus := hostnet.ServiceStatus()
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := Snapshot{TUN: m.tunView, SchemaVersion: 1, PID: os.Getpid(), Connections: []ConnectionView{}, Groups: []GroupView{}}
	result.TUN.Service = serviceStatus
	result.TUN.Config = m.config.TUN
	result.TUN.Defaults = make(map[string]string)
	for _, c := range m.config.Connections {
		view := m.connections[c.ID].view
		if gateway := m.connections[c.ID].gateway; gateway.Address != "" {
			result.TUN.Gateways = append(result.TUN.Gateways, m.previewGateway(gateway))
		}
		if w := m.connections[c.ID].worker; w != nil && w.settings.Resources != nil {
			view.ResourceMode = *w.settings.Resources
		}
		view.ManuallyStopped = m.manualStopped[c.ID]
		view.PendingAuth = m.connections[c.ID].challenge != nil && !time.Now().After(m.connections[c.ID].challenge.Meta.Expires) && !m.connections[c.ID].submitted
		result.Connections = append(result.Connections, view)
	}
	for _, g := range m.config.Groups {
		if m.config.TUN.Uses(g.ID) {
			result.TUN.Defaults[g.ID] = g.Default
		}
		if state := m.groups[g.ID]; state != nil {
			view := state.view
			view.Enabled = !g.Disabled
			view.TUN = m.tunView.State == "running" && m.config.TUN.Uses(g.ID)
			result.Groups = append(result.Groups, view)
		} else {
			result.Groups = append(result.Groups, GroupView{Config: g, State: "starting"})
		}
	}
	result.SummaryState = result.summaryState()
	return result
}

func (m *Manager) groupDial(id string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		m.mu.RLock()
		state := m.groups[id]
		if state == nil || state.view.Config.Disabled {
			m.mu.RUnlock()
			return nil, errors.New("group is stopped")
		}
		group, rt := state.view.Config, m.tun
		m.mu.RUnlock()
		// Some SOCKS clients resolve locally and send a synthetic address.
		if dst, err := netip.ParseAddrPort(address); err == nil && rt != nil && netip.MustParsePrefix(configs.FakePrefix).Contains(dst.Addr()) {
			name, release, err := rt.dns.Acquire(dst.Addr())
			if err != nil {
				return nil, err
			}
			defer release()
			address = net.JoinHostPort(name, fmt.Sprint(dst.Port()))
		}
		conn, decision, err := routing.Dial(ctx, group, m, network, address)
		message := "connection opened"
		if err != nil {
			message = safeError(err)
		}
		m.logs.add(LogRecord{Source: "proxy", Protocol: network, Group: id, Connection: decision.Target, Rule: decision.Rule, Target: address, Message: message})
		return conn, err
	}
}

func (m *Manager) DialConnection(ctx context.Context, id, network, address string) (net.Conn, error) {
	m.mu.RLock()
	c := m.connections[id]
	if c == nil || c.worker == nil || c.view.Status.State != "ready" || c.worker.address == "" {
		m.mu.RUnlock()
		return nil, fmt.Errorf("connection %s: %w", id, dial.ErrSessionUnavailable)
	}
	if (network == "udp" || network == "udp4") && !c.view.Status.UDP {
		m.mu.RUnlock()
		return nil, fmt.Errorf("connection %s does not support UDP on this tunnel", id)
	}
	generation := c.view.Status.Generation
	w := c.worker
	endpoint, token, timeout := w.address, w.token, w.dialTimeout
	m.mu.RUnlock()
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return dialSession(ctx, endpoint, dataRequest{Token: token, Generation: generation, Network: network, Address: address})
}

// Called with opMu held (or during construction). Rule changes keep listeners
// and existing streams; endpoint changes/explicit stops retire group streams.
func (m *Manager) syncGroups() {
	m.mu.RLock()
	config := m.config
	m.mu.RUnlock()
	wanted := map[string]bool{}
	for _, group := range config.Groups {
		wanted[group.ID] = true
		m.mu.Lock()
		state := m.groups[group.ID]
		if state == nil {
			state = &groupState{}
			m.groups[group.ID] = state
		}
		previous := state.listeners
		keep := previous != nil && state.view.Config.Listen == group.Listen && !group.Disabled
		state.view.Config = group
		if keep {
			m.mu.Unlock()
			continue
		}
		state.listeners = nil
		state.view.State, state.view.Error = "stopped", ""
		m.mu.Unlock()
		if previous != nil {
			previous.Close()
		}
		if group.Disabled || group.Listen == (configs.Listen{}) {
			continue
		}
		listeners, err := service.Reserve(group.Listen.HTTP, group.Listen.SOCKS5)
		m.mu.Lock()
		if err != nil {
			state.view.State, state.view.Error = "listener_error", safeError(err)
		} else {
			state.listeners, state.view.State = listeners, "listening"
		}
		m.mu.Unlock()
		if err != nil {
			m.logs.add(LogRecord{Group: group.ID, Message: "listener_error: " + safeError(err)})
			continue
		}
		// The selected connection supplies its own dial timeout (up to 24h in
		// customer profiles). DIRECT has its separate bounded system dial.
		listeners.StartWithDial(m.groupDial(group.ID), 24*time.Hour)
		go func(id string, listeners *service.Listeners) {
			select {
			case <-m.ctx.Done():
			case <-listeners.Done():
			case err := <-listeners.Errors():
				m.mu.Lock()
				if state := m.groups[id]; state != nil && state.listeners == listeners {
					state.view.State, state.view.Error = "listener_error", safeError(err)
					state.listeners = nil
				}
				m.mu.Unlock()
				listeners.Close()
			}
		}(group.ID, listeners)
	}
	m.mu.Lock()
	var retired []*service.Listeners
	for id, state := range m.groups {
		if !wanted[id] {
			if state.listeners != nil {
				retired = append(retired, state.listeners)
			}
			delete(m.groups, id)
		}
	}
	m.mu.Unlock()
	for _, listeners := range retired {
		listeners.Close()
	}
}

func cloneConfig(config configs.Manager) configs.Manager {
	data, _ := json.Marshal(config)
	var copy configs.Manager
	_ = json.Unmarshal(data, &copy)
	return copy
}

func canonicalPath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
		absolute = resolved
	}
	if runtime.GOOS == "windows" {
		absolute = strings.ToLower(absolute)
	}
	return filepath.Clean(absolute)
}

func validateProfiles(config configs.Manager) error {
	paths, states := map[string]bool{}, map[string]bool{}
	for _, c := range config.Connections {
		p, err := configs.LoadManagedProfile(c.Config)
		if err != nil {
			return fmt.Errorf("connection %s: %w", c.ID, err)
		}
		if p.ID != c.ID {
			return fmt.Errorf("connection %s does not match the profile id", c.ID)
		}
		if err := p.ValidateForRun(); err != nil {
			return fmt.Errorf("connection %s: %w", c.ID, err)
		}
		path, state := canonicalPath(c.Config), canonicalPath(p.Session.StateDir)
		if paths[path] || states[state] {
			return errors.New("connections must use distinct configuration files and state directories")
		}
		paths[path], states[state] = true, true
	}
	return nil
}

func (m *Manager) saveConfig(next configs.Manager) error {
	if err := next.Validate(); err != nil {
		return err
	}
	if m.tun != nil && !next.TUN.Enabled {
		active := next
		active.TUN.Enabled = true
		if err := active.Validate(); err != nil {
			return err
		}
	}
	if err := validateProfiles(next); err != nil {
		return err
	}
	data, err := yaml.Marshal(next)
	if err != nil {
		return err
	}
	if len(data) > configs.MaxConfigBytes {
		return errors.New("manager configuration exceeds 64 KiB")
	}
	// The strict reader also limits nesting and total YAML nodes.
	if _, err := configs.ParseManager(data, m.dir); err != nil {
		return err
	}
	if err = securefile.Write(filepath.Join(m.dir, "manager.yaml"), data); err != nil {
		return err
	}
	m.mu.Lock()
	m.config = next
	for _, c := range next.Connections {
		state := m.connections[c.ID]
		if state == nil {
			state = &connectionState{view: ConnectionView{Status: instance.Status{SchemaVersion: 1, Customer: c.ID, State: "stopped"}}}
			m.connections[c.ID] = state
		}
		state.view.Config = c
	}
	m.mu.Unlock()
	m.syncGroups()
	return nil
}

type AddConnection struct {
	Config      string `json:"config"`
	Group       string `json:"group"`
	Migrate     bool   `json:"migrate"`
	AutoConnect bool   `json:"auto_connect"`
}

func (m *Manager) addConnection(request AddConnection) (string, error) {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	path, err := filepath.Abs(request.Config)
	if err != nil {
		return "", err
	}
	p, err := configs.LoadManagedProfile(path)
	if err != nil {
		return "", err
	}
	if !configs.ValidID(p.ID) {
		return "", errors.New("profile id is reserved by routing")
	}
	m.mu.RLock()
	next := cloneConfig(m.config)
	m.mu.RUnlock()
	for _, c := range next.Connections {
		if c.ID == p.ID {
			return "", errors.New("connection is already registered")
		}
	}
	next.Connections = append(next.Connections, configs.ManagedConnection{ID: p.ID, Config: path, AutoConnect: request.AutoConnect, RestartAttempts: 2})
	groupID := request.Group
	if groupID == "" {
		groupID = "default"
	}
	if request.Migrate {
		groupID = "legacy-" + p.ID
		if len(groupID) > 64 {
			groupID = p.ID
		}
		// Reuse the untouched default group for the first import, avoiding an
		// otherwise conflicting reservation of the legacy default ports.
		for i, group := range next.Groups {
			if group.ID == "default" && len(group.Members) == 0 && len(group.Rules) == 0 && group.Default == configs.Reject {
				groupID = "default"
				next.Groups[i].Listen = p.Listen
				break
			}
		}
		if groupID != "default" {
			next.Groups = append(next.Groups, configs.Group{ID: groupID, Listen: p.Listen, Default: p.ID})
		}
	}
	index := slices.IndexFunc(next.Groups, func(g configs.Group) bool { return g.ID == groupID })
	if index < 0 {
		return "", errors.New("destination group does not exist")
	}
	group := &next.Groups[index]
	usedByTUN := (m.tun != nil || next.TUN.Enabled) && next.TUN.Uses(groupID)
	if !usedByTUN && len(group.Members) == 0 && len(group.Rules) == 0 && (group.Default == "" || group.Default == configs.Reject) {
		group.Default = p.ID
	}
	group.Members = append(group.Members, p.ID)
	if err := m.saveConfig(next); err != nil {
		return "", err
	}
	m.mu.Lock()
	m.connections[p.ID].setProfile(p)
	m.mu.Unlock()
	m.logs.add(LogRecord{Connection: p.ID, Group: groupID, Message: "connection registered"})
	if request.AutoConnect {
		return p.ID, m.startConnection(p.ID, true)
	}
	return p.ID, nil
}

func (m *Manager) putGroup(group configs.Group) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.RLock()
	next := cloneConfig(m.config)
	m.mu.RUnlock()
	index := slices.IndexFunc(next.Groups, func(g configs.Group) bool { return g.ID == group.ID })
	if index < 0 {
		next.Groups = append(next.Groups, group)
	} else {
		next.Groups[index] = group
	}
	return m.saveConfig(next)
}

func (m *Manager) groupAction(id, action string) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.RLock()
	next := cloneConfig(m.config)
	m.mu.RUnlock()
	index := slices.IndexFunc(next.Groups, func(g configs.Group) bool { return g.ID == id })
	if index < 0 {
		return errors.New("group does not exist")
	}
	switch action {
	case "start":
		next.Groups[index].Disabled = false
	case "stop":
		next.Groups[index].Disabled = true
	case "remove":
		if id == "default" {
			return errors.New("the default group cannot be removed")
		}
		next.Groups = slices.Delete(next.Groups, index, index+1)
	default:
		return errors.New("unknown group action")
	}
	return m.saveConfig(next)
}
