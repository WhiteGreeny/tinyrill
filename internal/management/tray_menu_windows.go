//go:build windows

package management

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	trayRightAlign  = 0x0008  // TPM_RIGHTALIGN
	trayBottomAlign = 0x0020  // TPM_BOTTOMALIGN
	trayUseWorkArea = 0x10000 // TPM_WORKAREA
)

type trayRect windows.Rect

func (r trayRect) valid() bool { return r.Left < r.Right && r.Top < r.Bottom }

// The window and the native popup inherit the DPI context of this OS thread.
func setTrayDPIAwareness() func() {
	set := trayUser32.NewProc("SetThreadDpiAwarenessContext")
	if set.Find() == nil {
		for _, mode := range []uintptr{^uintptr(3), ^uintptr(2)} { // Per-monitor V2, then V1.
			if previous, _, _ := set.Call(mode); previous != 0 {
				return func() { set.Call(previous) }
			}
		}
	}
	return func() {}
}

func trayIconRect(hwnd uintptr, id uint32) trayRect {
	identifier := struct {
		Size   uint32
		Window uintptr
		ID     uint32
		GUID   windows.GUID
	}{Window: hwnd, ID: id}
	identifier.Size = uint32(unsafe.Sizeof(identifier))
	var rect trayRect
	getRect := trayShell32.NewProc("Shell_NotifyIconGetRect")
	if getRect.Find() == nil {
		hr, _, _ := getRect.Call(uintptr(unsafe.Pointer(&identifier)), uintptr(unsafe.Pointer(&rect)))
		if int32(hr) >= 0 && rect.valid() {
			return rect
		}
	}
	var cursor trayPoint
	trayUser32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&cursor)))
	return trayRect{cursor.X, cursor.Y, cursor.X + 1, cursor.Y + 1}
}

// Open toward the available space. Work-area coordinates can be negative
// on displays to the left of or above the primary monitor.
func trayMenuAnchor(icon, work trayRect) (trayPoint, uintptr) {
	x, y := icon.Left+(icon.Right-icon.Left)/2, icon.Top+(icon.Bottom-icon.Top)/2
	if !work.valid() {
		return trayPoint{x, icon.Top}, trayRightAlign | trayBottomAlign
	}
	var flags uintptr
	if x >= work.Left+(work.Right-work.Left)/2 {
		flags |= trayRightAlign
	}
	anchorY := y
	if y >= work.Top+(work.Bottom-work.Top)/2 {
		flags |= trayBottomAlign
		anchorY = icon.Top
	} else {
		anchorY = icon.Bottom
	}
	// At a side taskbar the menu opens horizontally beside the icon.
	if x < work.Left || x >= work.Right {
		anchorY = y
	}
	return trayPoint{max(work.Left, min(x, work.Right-1)), max(work.Top, min(anchorY, work.Bottom-1))}, flags
}

func trackTrayMenu(hwnd, menu uintptr, id uint32) uintptr {
	icon := trayIconRect(hwnd, id)
	monitor, _, _ := trayUser32.NewProc("MonitorFromRect").Call(uintptr(unsafe.Pointer(&icon)), 2) // MONITOR_DEFAULTTONEAREST
	info := struct {
		Size          uint32
		Monitor, Work trayRect
		Flags         uint32
	}{}
	info.Size = uint32(unsafe.Sizeof(info))
	trayUser32.NewProc("GetMonitorInfoW").Call(monitor, uintptr(unsafe.Pointer(&info)))
	anchor, flags := trayMenuAnchor(icon, info.Work)
	// A top-level popup menu uses its owner's DPI. Move the hidden owner to the
	// icon's monitor before Windows measures the text and lays out the menu.
	trayUser32.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(anchor.X), uintptr(anchor.Y), 0, 0, 0x15) // NOSIZE | NOZORDER | NOACTIVATE
	trayUser32.NewProc("SetForegroundWindow").Call(hwnd)
	params := struct {
		Size    uint32
		Exclude trayRect
	}{Exclude: icon}
	params.Size = uint32(unsafe.Sizeof(params))
	const selectCommand = 0x182 // TPM_RETURNCMD | TPM_NONOTIFY | TPM_RIGHTBUTTON
	selected, _, _ := trayUser32.NewProc("TrackPopupMenuEx").Call(menu, flags|trayUseWorkArea|selectCommand,
		uintptr(anchor.X), uintptr(anchor.Y), hwnd, uintptr(unsafe.Pointer(&params)))
	trayPostMessage.Call(hwnd, 0, 0, 0) // WM_NULL finishes dismissing a notification-area menu.
	return selected
}
