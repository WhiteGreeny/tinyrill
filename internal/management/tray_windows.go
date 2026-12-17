//go:build windows

package management

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	trayUser32      = windows.NewLazySystemDLL("user32.dll")
	trayShell32     = windows.NewLazySystemDLL("shell32.dll")
	trayKernel32    = windows.NewLazySystemDLL("kernel32.dll")
	trayPostMessage = trayUser32.NewProc("PostMessageW")
)

const (
	trayCallback = 0x8001
	trayOpen     = 0x8003
	trayNotice   = 0x8004
	// NIF_MESSAGE | NIF_ICON | NIF_TIP | NIF_SHOWTIP (version 4 needs the latter).
	trayIconFlags = 1 | 2 | 4 | 0x80
)

type trayPoint struct{ X, Y int32 }
type trayMessage struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          trayPoint
	Private        uint32
}
type trayWindowClass struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Name                         *uint16
	SmallIcon                          uintptr
}
type trayIcon struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	Title               [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	BalloonIcon         uintptr
}

func trayClassName(dir string) string {
	sum := sha256.Sum256([]byte(canonicalPath(dir)))
	return "tinyrill-tray-" + hex.EncodeToString(sum[:8])
}

func findTray(dir string) uintptr {
	name, _ := windows.UTF16PtrFromString(trayClassName(dir))
	window, _, _ := trayUser32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(name)), 0)
	return window
}

func StartTray(ctx context.Context, dir string) error {
	if window := findTray(dir); window != 0 {
		trayPostMessage.Call(window, trayOpen, 0, 0)
		return nil
	}
	client, err := EnsureRunning(ctx, dir)
	if err != nil {
		return err
	}
	client.Close()
	return nil
}

func setTrayText(destination []uint16, text string) {
	clear(destination)
	encoded, _ := windows.UTF16FromString(text)
	if len(encoded) > len(destination) {
		encoded = encoded[:len(destination)-1]
	}
	copy(destination, encoded)
}

func RunTray(ctx context.Context, dir string) error {
	return Serve(ctx, dir)
}

func startManagerTray(m *Manager, endpoint Endpoint) (<-chan error, error) {
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		err := runManagerTray(m, endpoint, ready)
		m.cancel()
		done <- err
	}()
	select {
	case <-ready:
		return done, nil
	case err := <-done:
		return nil, err
	}
}

func runManagerTray(m *Manager, endpoint Endpoint, ready chan<- struct{}) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	restoreDPI := setTrayDPIAwareness()
	defer restoreDPI()
	var mu sync.Mutex
	var actionNotice string
	var actions sync.WaitGroup
	var hwnd uintptr
	var icon trayIcon
	module, _, _ := trayKernel32.NewProc("GetModuleHandleW").Call(0)
	artwork := trayArtwork{module: module, handles: make(map[trayImageKey]uintptr)}
	defer artwork.close()
	seenAuth := map[string]bool{}
	notify := trayShell32.NewProc("Shell_NotifyIconW")
	reportAction := func(message string) {
		mu.Lock()
		actionNotice = message
		mu.Unlock()
		trayPostMessage.Call(hwnd, trayNotice, 0, 0)
	}
	runAction := func(fn func() error) {
		actions.Go(func() {
			if err := fn(); err != nil {
				reportAction(safeError(err))
			}
		})
	}
	openPage := func(connection string) {
		runAction(func() error { return OpenBrowser(endpoint.PageURL(connection)) })
	}
	appendMenu := func(menu, flags, id uintptr, label string) {
		text, _ := windows.UTF16PtrFromString(strings.ReplaceAll(label, "&", "&&"))
		trayUser32.NewProc("AppendMenuW").Call(menu, flags, id, uintptr(unsafe.Pointer(text)))
	}
	showMenu := func() {
		current := m.snapshot()
		menu, _, _ := trayUser32.NewProc("CreatePopupMenu").Call()
		if menu == 0 {
			return
		}
		defer trayUser32.NewProc("DestroyMenu").Call(menu)
		commands := map[uintptr]func(){}
		var nextID uintptr = 1
		add := func(menu uintptr, label string, fn func()) {
			id := nextID
			nextID++
			appendMenu(menu, 0, id, label)
			commands[id] = fn
		}
		add(menu, "打开管理界面", func() { openPage("") })
		addAction := func(menu uintptr, label string, fn func() error) {
			add(menu, label, func() { runAction(fn) })
		}
		if current.TUN.State == "running" {
			addAction(menu, "停止系统接管 · "+current.TUN.Exit, func() error { return m.tunAction(tunRequest{Action: "stop"}) })
		} else {
			if current.TUN.Error != "" {
				appendMenu(menu, 2, 0, "系统接管失败 · "+current.TUN.Error)
			}
			addAction(menu, "开启系统接管 · "+current.TUN.Config.DefaultGroup, func() error { return m.tunAction(tunRequest{Action: "start"}) })
		}
		for _, g := range current.Groups {
			sub, _, _ := trayUser32.NewProc("CreatePopupMenu").Call()
			appendMenu(sub, 2, 0, "SOCKS5: "+emptyAddress(g.Config.Listen.SOCKS5))
			appendMenu(sub, 2, 0, "HTTP: "+emptyAddress(g.Config.Listen.HTTP))
			appendMenu(sub, 2, 0, "成员: "+strings.Join(g.Config.Members, ", "))
			addAction(sub, "启动组入口", func() error { return m.groupAction(g.Config.ID, "start") })
			addAction(sub, "停止组入口", func() error { return m.groupAction(g.Config.ID, "stop") })
			appendMenu(menu, 0x10, sub, "组 "+g.Config.ID+" · "+trayState(g.State))
		}
		if len(current.Connections) > 0 {
			appendMenu(menu, 0x800, 0, "")
		}
		for _, c := range current.Connections {
			sub, _, _ := trayUser32.NewProc("CreatePopupMenu").Call()
			addAction(sub, "启动连接", func() error { return m.connectionAction(c.Config.ID, "start", nil) })
			addAction(sub, "停止连接", func() error { return m.connectionAction(c.Config.ID, "stop", nil) })
			addAction(sub, "重新连接", func() error { return m.connectionAction(c.Config.ID, "restart", nil) })
			add(sub, "认证与详情", func() { openPage(c.Config.ID) })
			appendMenu(menu, 0x10, sub, c.Config.ID+" · "+trayState(c.Status.State))
		}
		appendMenu(menu, 0x800, 0, "")
		if status, err := AutoStart(m.ctx, m.dir, "status"); err == nil {
			label, startupAction := "启用登录自动启动", "enable"
			if status["enabled"] == true {
				label, startupAction = "关闭登录自动启动", "disable"
			}
			addAction(menu, label, func() error {
				_, err := AutoStart(m.ctx, m.dir, startupAction)
				if err == nil {
					reportAction("已" + label + "。")
				}
				return err
			})
		}
		addAction(menu, "停止全部连接（保留组入口）", func() error { return m.connectionAction("all", "stop", nil) })
		add(menu, "退出 tinyrill（断开全部连接）", m.cancel)
		selected := trackTrayMenu(hwnd, menu, icon.ID)
		if fn := commands[selected]; fn != nil && m.ctx.Err() == nil {
			fn()
		}
		if m.ctx.Err() == nil {
			notify.Call(3, uintptr(unsafe.Pointer(&icon))) // NIM_SETFOCUS
		}
	}
	var added, version4 bool
	updateIcon := func() {
		current := m.snapshot()
		ready, waiting := 0, 0
		pending := make(map[string]bool)
		var newlyWaiting string
		for _, c := range current.Connections {
			if c.Status.State == "ready" {
				ready++
			}
			if c.PendingAuth || c.Status.State == "waiting_auth" {
				waiting++
			}
			if c.PendingAuth {
				pending[c.Config.ID] = true
				if !seenAuth[c.Config.ID] {
					newlyWaiting = c.Config.ID
				}
			}
		}
		label := trayState(current.SummaryState)
		if current.SummaryState == "stopped" {
			label = "暂无活动连接"
		}
		icon.Icon = artwork.icon(current.SummaryState)
		setTrayText(icon.Tip[:], fmt.Sprintf("tinyrill · %s · %d/%d 个连接就绪 · %d 个等待认证", label, ready, len(current.Connections), waiting))
		icon.Flags = trayIconFlags
		if !added {
			// Explorer can start after a login item or restart while the manager runs.
			result, _, _ := notify.Call(0, uintptr(unsafe.Pointer(&icon))) // NIM_ADD
			if result == 0 {
				return
			}
			added = true
			icon.Version = 4
			result, _, _ = notify.Call(4, uintptr(unsafe.Pointer(&icon))) // NIM_SETVERSION
			version4 = result != 0
		}
		if newlyWaiting != "" {
			icon.Flags |= 0x10
			setTrayText(icon.Title[:], "tinyrill 需要认证")
			setTrayText(icon.Info[:], "连接 "+newlyWaiting+" 等待认证，请打开管理界面完成操作。")
			icon.InfoFlags = 1 | 0x80
		}
		result, _, _ := notify.Call(1, uintptr(unsafe.Pointer(&icon))) // NIM_MODIFY
		added = result != 0
		if added {
			seenAuth = pending
		}
	}
	messageName, _ := windows.UTF16PtrFromString("TaskbarCreated")
	taskbarMessage, _, _ := trayUser32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(messageName)))
	proc := syscall.NewCallback(func(window uintptr, message uint32, wparam, lparam uintptr) uintptr {
		switch message {
		case trayCallback:
			switch uint16(lparam) {
			case 0x7b: // WM_CONTEXTMENU (including keyboard invocation)
				showMenu()
			case 0x400, 0x401, 0x405: // NIN_SELECT, NIN_KEYSELECT, NIN_BALLOONUSERCLICK
				openPage("")
			case 0x205: // WM_RBUTTONUP on legacy shells
				if !version4 {
					showMenu()
				}
			case 0x202: // WM_LBUTTONUP on legacy shells
				if !version4 {
					openPage("")
				}
			}
			return 0
		case 0x113: // WM_TIMER
			updateIcon()
			return 0
		case trayOpen:
			openPage("")
			return 0
		case trayNotice:
			mu.Lock()
			message := actionNotice
			mu.Unlock()
			icon.Flags = trayIconFlags | 0x10
			setTrayText(icon.Title[:], "tinyrill")
			setTrayText(icon.Info[:], message)
			icon.InfoFlags = 1
			notify.Call(1, uintptr(unsafe.Pointer(&icon)))
			return 0
		case 0x10: // WM_CLOSE
			m.cancel()
			trayUser32.NewProc("EndMenu").Call()
			return 0
		case 0x1a, 0x7e, 0x2e0, 0x31a: // Settings, display, DPI or theme changed.
			if icon.Window != 0 {
				artwork.readSettings()
				updateIcon()
			}
			return 0
		}
		if taskbarMessage != 0 && uintptr(message) == taskbarMessage {
			artwork.readSettings()
			added = false
			updateIcon()
			return 0
		}
		result, _, _ := trayUser32.NewProc("DefWindowProcW").Call(window, uintptr(message), wparam, lparam)
		return result
	})
	name, _ := windows.UTF16PtrFromString(trayClassName(m.dir))
	class := trayWindowClass{Size: uint32(unsafe.Sizeof(trayWindowClass{})), Proc: proc, Instance: module, Name: name}
	registered, _, _ := trayUser32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
	if registered == 0 {
		return errors.New("cannot register the tray window")
	}
	defer trayUser32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), module)
	const toolWindow, popup = 0x80, 0x80000000 // WS_EX_TOOLWINDOW, WS_POPUP
	hwnd, _, _ = trayUser32.NewProc("CreateWindowExW").Call(toolWindow, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), popup, 0, 0, 1, 1, 0, 0, module, 0)
	if hwnd == 0 {
		return errors.New("cannot create the tray window")
	}
	defer trayUser32.NewProc("DestroyWindow").Call(hwnd)
	timer, _, err := trayUser32.NewProc("SetTimer").Call(hwnd, 1, 2000, 0)
	if timer == 0 {
		return fmt.Errorf("cannot start the tray refresh timer: %w", err)
	}
	defer trayUser32.NewProc("KillTimer").Call(hwnd, timer)
	artwork.readSettings()
	icon = trayIcon{Size: uint32(unsafe.Sizeof(trayIcon{})), Window: hwnd, ID: 1, Callback: trayCallback}
	updateIcon()
	defer notify.Call(2, uintptr(unsafe.Pointer(&icon)))
	woken := make(chan struct{})
	stopWake := context.AfterFunc(m.ctx, func() {
		trayPostMessage.Call(hwnd, 0x1f, 0, 0) // WM_CANCELMODE dismisses an open menu.
		trayPostMessage.Call(hwnd, 0x10, 0, 0) // WM_CLOSE wakes GetMessage.
		close(woken)
	})
	defer func() {
		if !stopWake() {
			<-woken
		}
		actions.Wait()
	}()
	close(ready)
	var message trayMessage
	for m.ctx.Err() == nil {
		result, _, _ := trayUser32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(result) == -1 {
			return errors.New("tray message loop failed")
		}
		if result == 0 {
			return nil
		}
		trayUser32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&message)))
		trayUser32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&message)))
	}
	return nil
}

func emptyAddress(address string) string {
	if address == "" {
		return "关闭"
	}
	return address
}
func trayState(value string) string {
	if text := map[string]string{"ready": "已就绪", "starting": "正在启动", "connecting": "正在连接", "authenticating": "正在认证", "waiting_auth": "等待认证", "reconnecting": "正在重连", "stopping": "正在停止", "stopped": "已停止", "failed": "失败", "listening": "正在监听", "listener_error": "监听失败", "idle": "初始化"}[value]; text != "" {
		return text
	}
	return value
}
