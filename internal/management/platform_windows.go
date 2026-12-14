//go:build windows

package management

import (
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func OpenBrowser(address string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	target, err := windows.UTF16PtrFromString(address)
	if err != nil {
		return err
	}
	result, _, _ := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, 1)
	if result <= 32 {
		return errors.New("cannot open the management page in the default browser")
	}
	return nil
}

// A console executable opened by Explorer owns a console with no shell in it.
// Detach that console and present startup errors to the desktop user.
func LaunchDesktop(ctx context.Context, args []string) (bool, int) {
	if len(args) != 0 {
		return false, 0
	}
	var processes [2]uint32
	count, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&processes[0])), uintptr(len(processes)))
	if count != 1 {
		return false, 0
	}
	windows.NewLazySystemDLL("kernel32.dll").NewProc("FreeConsole").Call()
	dir, err := DefaultDirectory()
	if err == nil {
		err = openManagerPage(ctx, dir)
	}
	if err != nil {
		message, _ := windows.UTF16PtrFromString(safeError(err))
		title, _ := windows.UTF16PtrFromString("tinyrill 启动失败")
		windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(message)), uintptr(unsafe.Pointer(title)), 0x10)
		return true, 2
	}
	return true, 0
}

func AutoStart(_ context.Context, dir, action string) (map[string]any, error) {
	const path = `Software\Microsoft\Windows\CurrentVersion\Run`
	const name = "tinyrill"
	if action != "enable" && action != "disable" && action != "status" {
		return nil, errors.New("autostart expects enable, disable or status")
	}
	access := uint32(registry.QUERY_VALUE)
	if action != "status" {
		access |= registry.SET_VALUE
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, path, access)
	if errors.Is(err, registry.ErrNotExist) && action == "enable" {
		key, _, err = registry.CreateKey(registry.CURRENT_USER, path, access)
	}
	if errors.Is(err, registry.ErrNotExist) {
		return map[string]any{"enabled": false, "scope": "current-user"}, nil
	}
	if err != nil {
		return nil, err
	}
	defer key.Close()
	if action == "enable" {
		executable, err := os.Executable()
		if err != nil {
			return nil, err
		}
		args := []string{executable, "manager", "start", "--manager-dir", dir}
		for i := range args {
			args[i] = syscall.EscapeArg(args[i])
		}
		command := strings.Join(args, " ")
		if len(command) > 260 {
			return nil, errors.New("Windows login command exceeds 260 characters; use a shorter installation/state path")
		}
		if err := key.SetStringValue(name, command); err != nil {
			return nil, err
		}
	} else if action == "disable" {
		if err := key.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return nil, err
		}
	}
	value, _, err := key.GetStringValue(name)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return nil, err
	}
	return map[string]any{"enabled": err == nil && value != "", "scope": "current-user"}, nil
}
