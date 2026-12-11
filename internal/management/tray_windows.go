//go:build windows

package management

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/mythologyli/zju-connect/internal/state"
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
	trayUpdate   = 0x8002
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
	if err := launchDetached(dir, "tray", "run", "--manager-dir", dir); err != nil {
		return err
	}
	timer, ticker := time.NewTimer(10*time.Second), time.NewTicker(150*time.Millisecond)
	defer timer.Stop()
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("tray did not become ready; inspect %s", filepath.Join(dir, "tray-start.log"))
		case <-ticker.C:
			if findTray(dir) != 0 {
				return nil
			}
		}
	}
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
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	trayKernel32.NewProc("FreeConsole").Call()
	lock, err := state.Acquire(filepath.Join(dir, "tray"))
	if err != nil {
		return err
	}
	defer lock.Close()
	client, err := EnsureRunning(ctx, dir)
	if err != nil {
		return err
	}
	client.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var snapshot Snapshot
	var latestError string
	var actionNotice string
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
	openPage := func(connection string) {
		go func() {
			client, err := EnsureRunning(ctx, dir)
			if err != nil {
				reportAction(safeError(err))
				return
			}
			defer client.Close()
			if err := OpenBrowser(client.PageURL(connection)); err != nil {
				reportAction(safeError(err))
			}
		}()
	}
	action := func(path string, body any) {
		go func() {
			client, err := Connect(dir)
			if err != nil {
				reportAction(safeError(err))
				return
			}
			defer client.Close()
			if err := client.Call(ctx, http.MethodPost, path, body, nil); err != nil {
				reportAction(safeError(err))
			}
		}()
	}
	appendMenu := func(menu, flags, id uintptr, label string) {
		text, _ := windows.UTF16PtrFromString(strings.ReplaceAll(label, "&", "&&"))
		trayUser32.NewProc("AppendMenuW").Call(menu, flags, id, uintptr(unsafe.Pointer(text)))
	}
	showMenu := func() {
		mu.Lock()
		current, statusError := snapshot, latestError
		mu.Unlock()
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
		if statusError != "" {
			appendMenu(menu, 2, 0, "管理器暂时不可用")
		}
		for _, group := range current.Groups {
			g := group
			sub, _, _ := trayUser32.NewProc("CreatePopupMenu").Call()
			appendMenu(sub, 2, 0, "SOCKS5: "+emptyAddress(g.Config.Listen.SOCKS5))
			appendMenu(sub, 2, 0, "HTTP: "+emptyAddress(g.Config.Listen.HTTP))
			appendMenu(sub, 2, 0, "成员: "+strings.Join(g.Config.Members, ", "))
			add(sub, "启动组入口", func() { action("/api/group-action", map[string]string{"id": g.Config.ID, "action": "start"}) })
			add(sub, "停止组入口", func() { action("/api/group-action", map[string]string{"id": g.Config.ID, "action": "stop"}) })
			appendMenu(menu, 0x10, sub, "组 "+g.Config.ID+" · "+trayState(g.State))
		}
		appendMenu(menu, 0x800, 0, "")
		for _, connection := range current.Connections {
			c := connection
			sub, _, _ := trayUser32.NewProc("CreatePopupMenu").Call()
			add(sub, "启动连接", func() { action("/api/connection-action", map[string]string{"id": c.Config.ID, "action": "start"}) })
			add(sub, "停止连接", func() { action("/api/connection-action", map[string]string{"id": c.Config.ID, "action": "stop"}) })
			add(sub, "重新连接", func() { action("/api/connection-action", map[string]string{"id": c.Config.ID, "action": "restart"}) })
			add(sub, "认证与详情", func() { openPage(c.Config.ID) })
			appendMenu(menu, 0x10, sub, c.Config.ID+" · "+trayState(c.Status.State))
		}
		appendMenu(menu, 0x800, 0, "")
		if status, err := AutoStart(ctx, dir, "status"); err == nil {
			label, startupAction := "启用登录自动启动", "enable"
			if status["enabled"] == true {
				label, startupAction = "关闭登录自动启动", "disable"
			}
			add(menu, label, func() {
				go func() {
					if _, err := AutoStart(ctx, dir, startupAction); err != nil {
						reportAction(safeError(err))
					} else {
						reportAction("已" + label + "。")
					}
				}()
			})
		}
		add(menu, "停止全部连接（保留组入口）", func() { action("/api/connection-action", map[string]string{"id": "all", "action": "stop"}) })
		add(menu, "停止后台管理（断开全部连接）", func() { action("/api/stop", struct{}{}) })
		add(menu, "退出托盘（保持后台连接）", func() { trayPostMessage.Call(hwnd, 0x10, 0, 0) })
		var point trayPoint
		trayUser32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&point)))
		trayUser32.NewProc("SetForegroundWindow").Call(hwnd)
		selected, _, _ := trayUser32.NewProc("TrackPopupMenu").Call(menu, 0x182, uintptr(point.X), uintptr(point.Y), 0, hwnd, 0)
		trayPostMessage.Call(hwnd, 0, 0, 0)
		if fn := commands[selected]; fn != nil {
			fn()
		}
		notify.Call(3, uintptr(unsafe.Pointer(&icon)))
	}
	updateIcon := func() {
		mu.Lock()
		current, statusError := snapshot, latestError
		mu.Unlock()
		summary := "stopped"
		tip := "tinyrill · 管理器暂时不可用"
		var newlyWaiting string
		if statusError == "" {
			ready, waiting := 0, 0
			pending := make(map[string]bool)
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
			seenAuth = pending
			summary = current.SummaryState
			if summary == "" {
				summary = current.summaryState() // An already running manager can predate summary_state.
			}
			label := trayState(summary)
			if summary == "stopped" {
				label = "暂无活动连接"
			}
			tip = fmt.Sprintf("tinyrill · %s · %d/%d 个连接就绪 · %d 个等待认证", label, ready, len(current.Connections), waiting)
		}
		icon.Icon = artwork.icon(summary)
		setTrayText(icon.Tip[:], tip)
		icon.Flags = trayIconFlags
		if newlyWaiting != "" {
			icon.Flags |= 0x10
			setTrayText(icon.Title[:], "tinyrill 需要认证")
			setTrayText(icon.Info[:], "连接 "+newlyWaiting+" 等待认证，请打开管理界面完成操作。")
			icon.InfoFlags = 1 | 0x80
		}
		notify.Call(1, uintptr(unsafe.Pointer(&icon)))
	}
	messageName, _ := windows.UTF16PtrFromString("TaskbarCreated")
	taskbarMessage, _, _ := trayUser32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(messageName)))
	addIcon := func() bool {
		icon.Flags = trayIconFlags
		result, _, _ := notify.Call(0, uintptr(unsafe.Pointer(&icon)))
		icon.Version = 4
		notify.Call(4, uintptr(unsafe.Pointer(&icon)))
		return result != 0
	}
	proc := syscall.NewCallback(func(window uintptr, message uint32, wparam, lparam uintptr) uintptr {
		switch message {
		case trayCallback:
			switch uint16(lparam) {
			case 0x7b, 0x205:
				showMenu()
			case 0x400, 0x401, 0x405, 0x202:
				openPage("")
			}
			return 0
		case trayUpdate:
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
		case 0x10:
			trayUser32.NewProc("DestroyWindow").Call(window)
			return 0
		case 0x2:
			cancel()
			trayUser32.NewProc("PostQuitMessage").Call(0)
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
			addIcon()
			updateIcon()
			return 0
		}
		result, _, _ := trayUser32.NewProc("DefWindowProcW").Call(window, uintptr(message), wparam, lparam)
		return result
	})
	name, _ := windows.UTF16PtrFromString(trayClassName(dir))
	class := trayWindowClass{Size: uint32(unsafe.Sizeof(trayWindowClass{})), Proc: proc, Instance: module, Name: name}
	registered, _, _ := trayUser32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
	if registered == 0 {
		return errors.New("cannot register the tray window")
	}
	defer trayUser32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), module)
	hwnd, _, _ = trayUser32.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, 0, module, 0)
	if hwnd == 0 {
		return errors.New("cannot create the tray window")
	}
	artwork.readSettings()
	icon = trayIcon{Size: uint32(unsafe.Sizeof(trayIcon{})), Window: hwnd, ID: 1, Callback: trayCallback, Icon: artwork.icon("stopped")}
	setTrayText(icon.Tip[:], "tinyrill · 后台连接管理")
	if !addIcon() {
		trayUser32.NewProc("DestroyWindow").Call(hwnd)
		return errors.New("cannot add the notification icon")
	}
	defer notify.Call(2, uintptr(unsafe.Pointer(&icon)))
	go func() { <-ctx.Done(); trayPostMessage.Call(hwnd, 0x10, 0, 0) }()
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			client, err := Connect(dir)
			var current Snapshot
			if err == nil {
				probe, stop := context.WithTimeout(ctx, 2*time.Second)
				current, err = client.Snapshot(probe)
				stop()
				client.Close()
			}
			mu.Lock()
			latestError = safeError(err)
			if err == nil {
				snapshot = current
			}
			mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			trayPostMessage.Call(hwnd, trayUpdate, 0, 0)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	var message trayMessage
	for {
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
