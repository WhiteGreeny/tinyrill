package management

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/instance"
	"github.com/mythologyli/zju-connect/internal/securefile"
	"github.com/mythologyli/zju-connect/service"
)

type workerProcess struct {
	settings       configs.RunOverrides
	overrides      configs.RunOverrides
	resources      resourceList
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	commands       *lockedEncoder
	done           chan struct{}
	token, address string // Accessed under Manager.mu after publication.
	exitCode       int
	exitReported   bool
	everReady      bool
	dialTimeout    time.Duration
}

func (m *Manager) saveStopped() error {
	m.mu.RLock()
	data, err := json.Marshal(m.manualStopped)
	m.mu.RUnlock()
	if err != nil {
		return err
	}
	return securefile.Write(filepath.Join(m.dir, "stopped.json"), data)
}

// Lifecycle changes are serialized by opMu. Waiting for process exit never
// holds mu, so status/exit readers and current proxy requests remain usable.
func (m *Manager) startConnection(id string, userRequest bool) error {
	return m.startWithOptions(id, userRequest, configs.RunOverrides{})
}

func (m *Manager) startWithOptions(id string, userRequest bool, overrides configs.RunOverrides) error {
	if err := m.ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	c := m.connections[id]
	if c == nil {
		m.mu.Unlock()
		return errors.New("connection does not exist")
	}
	if c.worker != nil {
		m.mu.Unlock()
		if overrides != (configs.RunOverrides{}) {
			return errors.New("connection is running; use restart to change run options")
		}
		return nil
	}
	if userRequest {
		c.view.Restarts = 0
		delete(m.manualStopped, id)
	}
	c.desired = true
	c.epoch++
	config := c.view.Config
	m.mu.Unlock()
	if userRequest {
		if err := m.saveStopped(); err != nil {
			return err
		}
	}
	p, err := configs.LoadManagedProfile(config.Config)
	if err == nil && p.ID != id {
		err = errors.New("registered profile id changed")
	}
	if err == nil {
		err = p.ValidateForRun()
	}
	if err != nil {
		m.startFailed(id, err)
		return err
	}
	// Profiles may be edited after registration; recheck state directory aliases
	// without making an unrelated invalid profile prevent this connection.
	m.mu.RLock()
	registered := append([]configs.ManagedConnection(nil), m.config.Connections...)
	m.mu.RUnlock()
	for _, other := range registered {
		if other.ID == id {
			continue
		}
		if candidate, loadErr := configs.LoadManagedProfile(other.Config); loadErr == nil && canonicalPath(candidate.Session.StateDir) == canonicalPath(p.Session.StateDir) {
			err = errors.New("another registered connection uses the same state directory")
			m.startFailed(id, err)
			return err
		}
	}
	cmd := exec.Command(m.executable, "internal-worker", "--config", config.Config)
	if m.workerCommand != nil {
		cmd = m.workerCommand(config)
	}
	backgroundProcess(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		m.startFailed(id, err)
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		m.startFailed(id, err)
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		stdin.Close()
		stdout.Close()
		m.startFailed(id, err)
		return err
	}
	dialTimeout, _ := time.ParseDuration(p.Session.DialTimeout)
	w := &workerProcess{cmd: cmd, stdin: stdin, commands: &lockedEncoder{encoder: json.NewEncoder(stdin)}, done: make(chan struct{}), token: rand.Text(), dialTimeout: dialTimeout}
	overrides.Apply(&p)
	w.settings, w.overrides = p.RunSettings(), overrides
	if err = cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		stderr.Close()
		m.startFailed(id, err)
		return err
	}
	m.mu.Lock()
	c.worker, c.challenge, c.submitted = w, nil, false
	c.setProfile(p)
	c.view.Error = ""
	c.view.Status = instance.Status{SchemaVersion: 1, Customer: id, State: "starting", PID: cmd.Process.Pid, At: time.Now().UTC()}
	m.mu.Unlock()
	var readers sync.WaitGroup
	readers.Add(2)
	go func() {
		defer readers.Done()
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 4096), 8<<20)
		for scanner.Scan() {
			var event workerEvent
			if json.Unmarshal(scanner.Bytes(), &event) != nil {
				continue
			}
			m.workerEvent(id, w, event)
		}
		if scanner.Err() != nil {
			_ = cmd.Process.Kill()
		}
	}()
	go func() {
		defer readers.Done()
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 4096), 64<<10)
		for scanner.Scan() {
			m.logs.add(LogRecord{Connection: id, Message: scanner.Text()})
		}
		if scanner.Err() != nil {
			_, _ = io.Copy(io.Discard, stderr)
		}
	}()
	go func() {
		readers.Wait()
		err := cmd.Wait()
		_ = stdin.Close()
		m.workerExited(id, w, err)
		close(w.done)
	}()
	if err = w.commands.write(workerCommand{Type: "bootstrap", Token: w.token, Overrides: w.settings}); err != nil {
		stdin.Close()
		return err
	}
	m.logs.add(LogRecord{Connection: id, Message: "connection process started"})
	return nil
}

func (m *Manager) startFailed(id string, err error) {
	m.mu.Lock()
	if c := m.connections[id]; c != nil {
		c.view.Status.State, c.view.Status.Reason, c.view.Error = "failed", "start_failed", safeError(err)
	}
	m.mu.Unlock()
	m.logs.add(LogRecord{Connection: id, Message: "start_failed: " + safeError(err)})
}

func (m *Manager) workerEvent(id string, w *workerProcess, event workerEvent) {
	m.mu.Lock()
	c := m.connections[id]
	if c == nil || c.worker != w {
		m.mu.Unlock()
		return
	}
	switch event.Type {
	case "resources":
		if c.view.Status.State == "ready" {
			w.resources.Rows = append(w.resources.Rows, event.Resources...)
		}
	case "resources_ready":
		if c.view.Status.State == "ready" {
			w.resources.Total = event.Total
			w.resources.Updated = time.Now().UTC().Format(time.RFC3339Nano)
		}
	case "endpoint":
		w.address = event.Address
	case "status":
		if event.Status != nil && event.Status.Customer == id {
			c.view.Status = *event.Status
			w.resources = resourceList{}
			if event.Status.State == "ready" {
				w.everReady = true
				c.view.Error = ""
			}
		}
	case "auth":
		if event.Challenge != nil && event.Challenge.Meta.Customer == id && event.Challenge.Meta.ID != "" && time.Now().Before(event.Challenge.Meta.Expires) {
			c.challenge, c.submitted = event.Challenge, false
		}
	case "auth_clear":
		if c.challenge != nil && c.challenge.Meta.ID == event.ChallengeID {
			c.challenge, c.submitted = nil, false
		}
	case "exit":
		w.exitCode, w.exitReported = event.Code, true
		c.view.Error = event.Error
	}
	m.mu.Unlock()
	if event.Type == "status" && event.Status != nil {
		m.logs.add(LogRecord{Connection: id, Message: event.Status.State + " " + event.Status.Reason})
	} else if event.Type == "resources_ready" {
		m.logs.add(LogRecord{Connection: id, Message: fmt.Sprintf("authorized resources updated (%d entries)", event.Total)})
	}
}

func (m *Manager) workerExited(id string, w *workerProcess, waitError error) {
	m.mu.Lock()
	c := m.connections[id]
	if c == nil || c.worker != w {
		m.mu.Unlock()
		return
	}
	code := w.exitCode
	if !w.exitReported {
		code = 5
		if waitError == nil {
			code = 0
		}
		c.view.Error = "connection process exited without a final status"
	}
	c.worker, c.challenge, c.submitted = nil, nil, false
	w.resources = resourceList{}
	c.view.Status.PID = 0
	shouldRestart := m.ctx.Err() == nil && c.desired && code == 5 && w.everReady && c.view.Status.State != "waiting_auth" && c.view.Restarts < c.view.Config.RestartAttempts
	if !c.desired || m.ctx.Err() != nil || code == 0 {
		c.view.Status.State, c.view.Status.Reason = "stopped", ""
	} else if code == 3 {
		c.view.Status.State, c.view.Status.Reason = "waiting_auth", "restart_to_authenticate"
	} else {
		c.view.Status.State, c.view.Status.Reason = "failed", "process_exited"
	}
	if shouldRestart {
		c.view.Restarts++
		c.view.Status.State, c.view.Status.Reason = "reconnecting", "process_restart"
	}
	epoch, attempt := c.epoch, c.view.Restarts
	m.mu.Unlock()
	m.logs.add(LogRecord{Connection: id, Message: fmt.Sprintf("connection process exited (code=%d)", code)})
	if shouldRestart {
		go func() {
			timer := time.NewTimer(time.Second * time.Duration(1<<min(attempt-1, 5)))
			defer timer.Stop()
			select {
			case <-m.ctx.Done():
				return
			case <-timer.C:
			}
			m.opMu.Lock()
			defer m.opMu.Unlock()
			m.mu.RLock()
			current := m.connections[id]
			valid := current != nil && current.epoch == epoch && current.desired && current.worker == nil
			m.mu.RUnlock()
			if valid {
				_ = m.startWithOptions(id, false, w.overrides)
			}
		}()
	}
}

func (m *Manager) stopConnection(id string, userRequest bool) error {
	m.mu.Lock()
	c := m.connections[id]
	if c == nil {
		m.mu.Unlock()
		return errors.New("connection does not exist")
	}
	c.desired = false
	c.epoch++
	c.challenge, c.submitted = nil, false
	if userRequest {
		m.manualStopped[id] = true
	}
	w := c.worker
	if w == nil {
		c.view.Status.State = "stopped"
	} else {
		c.view.Status.State = "stopping"
		w.resources = resourceList{}
	}
	m.mu.Unlock()
	var persistenceError error
	if userRequest {
		persistenceError = m.saveStopped()
	}
	if w == nil {
		return persistenceError
	}
	// EOF requests graceful shutdown without waiting for a blocked command
	// encoder. A hung worker is still bounded by the termination timer below.
	_ = w.stdin.Close()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-w.done:
		return persistenceError
	case <-timer.C:
		_ = w.cmd.Process.Kill()
		select {
		case <-w.done:
			return persistenceError
		case <-time.After(5 * time.Second):
			return errors.Join(persistenceError, errors.New("connection process did not stop"))
		}
	}
}

func (m *Manager) stopConnections(ids []string, userRequest bool) error {
	var result error
	if userRequest {
		m.mu.Lock()
		for _, id := range ids {
			m.manualStopped[id] = true
		}
		m.mu.Unlock()
		result = m.saveStopped()
	}
	var wg sync.WaitGroup
	var errorsMu sync.Mutex
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if err := m.stopConnection(id, false); err != nil {
				errorsMu.Lock()
				result = errors.Join(result, err)
				errorsMu.Unlock()
			}
		}(id)
	}
	wg.Wait()
	return result
}

func (m *Manager) connectionAction(id, action string, autoConnect *bool) error {
	return m.connectionWithOptions(id, action, autoConnect, configs.RunOverrides{})
}

func (m *Manager) connectionWithOptions(id, action string, autoConnect *bool, overrides configs.RunOverrides) error {
	if err := overrides.Validate(); err != nil {
		return err
	}
	if overrides != (configs.RunOverrides{}) && action != "start" && action != "restart" {
		return errors.New("run options require start or restart")
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.RLock()
	next := cloneConfig(m.config)
	m.mu.RUnlock()
	if id == "all" && (action == "start" || action == "stop" || action == "restart") {
		var result error
		if action != "start" {
			ids := make([]string, 0, len(next.Connections))
			for _, c := range next.Connections {
				ids = append(ids, c.ID)
			}
			result = m.stopConnections(ids, action == "stop")
		}
		for _, c := range next.Connections {
			if action != "stop" {
				result = errors.Join(result, m.startWithOptions(c.ID, true, overrides))
			}
		}
		return result
	}
	index := slices.IndexFunc(next.Connections, func(c configs.ManagedConnection) bool { return c.ID == id })
	if index < 0 {
		return errors.New("connection does not exist")
	}
	switch action {
	case "start":
		return m.startWithOptions(id, true, overrides)
	case "stop":
		return m.stopConnection(id, true)
	case "restart":
		if err := m.stopConnection(id, false); err != nil {
			return err
		}
		return m.startWithOptions(id, true, overrides)
	case "auto-connect":
		if autoConnect == nil {
			return errors.New("auto_connect is required")
		}
		next.Connections[index].AutoConnect = *autoConnect
		if err := m.saveConfig(next); err != nil {
			return err
		}
		if *autoConnect {
			m.mu.Lock()
			delete(m.manualStopped, id)
			m.mu.Unlock()
			return m.saveStopped()
		}
		return nil
	case "remove":
		if err := m.stopConnection(id, true); err != nil {
			return err
		}
		next.Connections = slices.Delete(next.Connections, index, index+1)
		for i := range next.Groups {
			g := &next.Groups[i]
			g.Members = slices.DeleteFunc(g.Members, func(member string) bool { return member == id })
			g.Rules = slices.DeleteFunc(g.Rules, func(rule configs.Rule) bool { return rule.Target == id })
			if g.Default == id {
				g.Default = configs.Reject
			}
		}
		if err := m.saveConfig(next); err != nil {
			return err
		}
		m.mu.Lock()
		delete(m.connections, id)
		delete(m.manualStopped, id)
		m.mu.Unlock()
		return m.saveStopped()
	default:
		return errors.New("unknown connection action")
	}
}

func (m *Manager) startAutomatic() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.RLock()
	config := m.config
	stopped := make(map[string]bool)
	for id, value := range m.manualStopped {
		stopped[id] = value
	}
	m.mu.RUnlock()
	if config.TUN.Enabled {
		if err := m.startTUN(); err != nil {
			return
		}
	}
	for _, c := range config.Connections {
		if c.AutoConnect && !stopped[c.ID] {
			_ = m.startConnection(c.ID, false)
		}
	}
}

func (m *Manager) close() {
	m.cancel()
	m.opMu.Lock()
	defer m.opMu.Unlock()
	_ = m.stopTUN(nil)
	m.mu.RLock()
	var ids []string
	var listeners []*service.Listeners
	for id := range m.connections {
		ids = append(ids, id)
	}
	for _, g := range m.groups {
		if g.listeners != nil {
			listeners = append(listeners, g.listeners)
		}
	}
	m.mu.RUnlock()
	for _, l := range listeners {
		l.Close()
	}
	_ = m.stopConnections(ids, false)
	m.logs.close()
}
