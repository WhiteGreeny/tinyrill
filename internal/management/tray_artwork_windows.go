//go:build windows

package management

import (
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type trayImageKey struct {
	resource, pixels uintptr
}

// All handles are owned by the tray thread and stay valid until the icon is removed.
type trayArtwork struct {
	module, firstID, pixels uintptr
	handles                 map[trayImageKey]uintptr
}

func (a *trayArtwork) readSettings() {
	a.firstID = 10
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err == nil {
		light, _, err := key.GetIntegerValue("SystemUsesLightTheme")
		key.Close()
		if err == nil && light == 0 {
			a.firstID = 20
		}
	}

	// Query the taskbar's window, whose DPI can differ from our hidden window's.
	const smallIconWidth = 49 // SM_CXSMICON
	a.pixels, _, _ = trayUser32.NewProc("GetSystemMetrics").Call(smallIconWidth)
	class, _ := windows.UTF16PtrFromString("Shell_TrayWnd")
	taskbar, _, _ := trayUser32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), 0)
	getDPI := trayUser32.NewProc("GetDpiForWindow")
	getMetrics := trayUser32.NewProc("GetSystemMetricsForDpi")
	if taskbar != 0 && getDPI.Find() == nil && getMetrics.Find() == nil {
		if dpi, _, _ := getDPI.Call(taskbar); dpi != 0 {
			if pixels, _, _ := getMetrics.Call(smallIconWidth, dpi); pixels != 0 {
				a.pixels = pixels
			}
		}
	}
}

func (a *trayArtwork) icon(state string) uintptr {
	id := a.firstID
	switch summaryPriority(state) {
	case summaryReady:
		id++
	case summaryTransition, summaryWaitingAuth:
		id += 2
	case summaryFailure:
		id += 3
	}
	key := trayImageKey{id, a.pixels}
	if handle := a.handles[key]; handle != 0 {
		return handle
	}
	const imageIcon = 1
	handle, _, _ := trayUser32.NewProc("LoadImageW").Call(a.module, id, imageIcon, a.pixels, a.pixels, 0)
	if handle != 0 {
		a.handles[key] = handle
		return handle
	}
	// Other Windows architectures can still run the tray with a shared system icon.
	handle, _, _ = trayUser32.NewProc("LoadIconW").Call(0, 32512)
	return handle
}

func (a *trayArtwork) close() {
	destroy := trayUser32.NewProc("DestroyIcon")
	for _, handle := range a.handles {
		destroy.Call(handle)
	}
}
