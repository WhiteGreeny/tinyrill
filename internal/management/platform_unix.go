//go:build !windows

package management

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/mythologyli/zju-connect/internal/securefile"
)

func OpenBrowser(address string) error {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "open"
	}
	cmd := exec.Command(program, address)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func LaunchDesktop(context.Context, []string) (bool, int) { return false, 0 }

func startManagerTray(*Manager, Endpoint) (<-chan error, error) { return nil, nil }

func systemdArgument(value string) string {
	value = strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "%", "%%", "$", "$$").Replace(value)
	return "\"" + value + "\""
}

func AutoStart(ctx context.Context, dir, action string) (map[string]any, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("automatic startup integration is available on Windows and Linux")
	}
	if action != "enable" && action != "disable" && action != "status" {
		return nil, errors.New("autostart expects enable, disable or status")
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	unitDir := filepath.Join(base, "systemd", "user")
	path := filepath.Join(unitDir, "tinyrill-manager.service")
	systemctl := func(args ...string) error {
		command := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
		output, err := command.CombinedOutput()
		if err != nil {
			return fmt.Errorf("systemctl --user: %s: %w", strings.TrimSpace(string(output)), err)
		}
		return nil
	}
	if action == "enable" {
		executable, err := os.Executable()
		if err != nil {
			return nil, err
		}
		if strings.ContainsAny(executable+dir, "\r\n\x00") {
			return nil, errors.New("startup paths contain unsupported characters")
		}
		if err := securefile.MakeDir(unitDir); err != nil {
			return nil, err
		}
		unit := "[Unit]\nDescription=tinyrill connection manager\nAfter=network-online.target\n\n[Service]\nType=simple\nExecStart=" + systemdArgument(executable) + " manager serve --manager-dir " + systemdArgument(dir) + "\nRestart=no\nTimeoutStopSec=30\nUMask=0077\n\n[Install]\nWantedBy=default.target\n"
		if err := securefile.Write(path, []byte(unit)); err != nil {
			return nil, err
		}
		if err := systemctl("daemon-reload"); err != nil {
			return nil, err
		}
		if err := systemctl("enable", "tinyrill-manager.service"); err != nil {
			return nil, err
		}
	} else if action == "disable" {
		if err := systemctl("disable", "tinyrill-manager.service"); err != nil {
			return nil, err
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		if err := systemctl("daemon-reload"); err != nil {
			return nil, err
		}
	}
	command := exec.CommandContext(ctx, "systemctl", "--user", "is-enabled", "tinyrill-manager.service")
	output, statusErr := command.CombinedOutput()
	if statusErr != nil {
		var exit *exec.ExitError
		if !errors.As(statusErr, &exit) {
			return nil, statusErr
		}
	}
	return map[string]any{"enabled": statusErr == nil && strings.TrimSpace(string(output)) == "enabled", "scope": "current-user", "unit": path}, nil
}

func StartTray(context.Context, string) error {
	return errors.New("the tray is available on Windows; use manager ui or management commands on this platform")
}
func RunTray(context.Context, string) error {
	return errors.New("the tray is available on Windows; use manager ui or management commands on this platform")
}
