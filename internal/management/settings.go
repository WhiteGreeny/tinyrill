package management

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/instance"
)

type resourceList struct {
	Updated string                   `json:"updated"`
	Total   int                      `json:"total"`
	Rows    []instance.ResourceEntry `json:"rows,omitempty"`
}

func (m *Manager) connectionResources(id, since string) (resourceList, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := m.connections[id]
	if c == nil {
		return resourceList{}, errors.New("connection does not exist")
	}
	if c.worker == nil || c.view.Status.State != "ready" {
		return resourceList{}, nil
	}
	// The slice is immutable once the worker sends resources_ready.
	list := c.worker.resources
	if list.Updated == "" || list.Updated == since {
		list.Rows = nil
	}
	return list, nil
}

type settingsRequest struct {
	ID       string               `json:"id"`
	Revision string               `json:"revision"`
	Settings configs.RunOverrides `json:"settings"`
	Restart  bool                 `json:"restart"`
}

type reportInfo struct {
	Path     string `json:"path"`
	Modified string `json:"modified,omitempty"`
	Error    bool   `json:"error,omitempty"`
}

type settingsView struct {
	Protocol string                `json:"protocol"`
	Revision string                `json:"revision"`
	Settings configs.RunOverrides  `json:"settings"`
	Active   *configs.RunOverrides `json:"active,omitempty"`
	Reports  []reportInfo          `json:"reports"`
}

func (m *Manager) connectionSettings(id string) (settingsView, error) {
	var view settingsView
	m.mu.RLock()
	c := m.connections[id]
	if c == nil {
		m.mu.RUnlock()
		return view, errors.New("connection does not exist")
	}
	path := c.view.Config.Config
	if c.worker != nil {
		active := c.worker.settings
		view.Active = &active
	}
	m.mu.RUnlock()
	p, revision, err := configs.ReadManagedSettings(path, id)
	if err != nil {
		return view, err
	}
	view.Settings, view.Revision, view.Protocol = p.RunSettings(), revision, p.Protocol
	names := []string{"auth-debug.json"}
	if p.Protocol != "openvpn" {
		ext := "json"
		if p.Protocol == "easyconnect" {
			ext = "xml"
		}
		names = append(names, "resource-fields.json", "resource-values."+ext)
	}
	for _, name := range names {
		report := reportInfo{Path: filepath.Join(p.Session.StateDir, name)}
		info, err := os.Lstat(report.Path)
		if err == nil && info.Mode().IsRegular() {
			report.Modified = info.ModTime().UTC().Format(time.RFC3339)
		} else if !errors.Is(err, os.ErrNotExist) {
			report.Error = true
		}
		view.Reports = append(view.Reports, report)
	}
	return view, nil
}

func (m *Manager) saveSettings(req settingsRequest) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.mu.RLock()
	c := m.connections[req.ID]
	if c == nil {
		m.mu.RUnlock()
		return errors.New("connection does not exist")
	}
	path := c.view.Config.Config
	m.mu.RUnlock()
	if err := configs.SaveManagedSettings(path, req.ID, req.Revision, req.Settings); err != nil {
		return err
	}
	if req.Restart {
		if err := m.stopConnection(req.ID, false); err != nil {
			return fmt.Errorf("设置已保存，停止连接失败（%w）", err)
		}
		if err := m.startConnection(req.ID, true); err != nil {
			return fmt.Errorf("设置已保存，启动连接失败（%w）", err)
		}
	}
	return nil
}
