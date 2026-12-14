//go:build windows

package management

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestTrayMenuAnchor(t *testing.T) {
	for _, test := range []struct {
		name       string
		icon, work trayRect
		want       trayPoint
		flags      uintptr
	}{
		{"bottom taskbar", trayRect{1712, 1040, 1744, 1072}, trayRect{0, 0, 1920, 1040}, trayPoint{1728, 1039}, trayRightAlign | trayBottomAlign},
		{"top taskbar", trayRect{16, 0, 48, 32}, trayRect{0, 40, 1920, 1080}, trayPoint{32, 40}, 0},
		{"left taskbar on secondary display", trayRect{-1920, 900, -1888, 932}, trayRect{-1872, 0, 0, 1080}, trayPoint{-1872, 916}, trayBottomAlign},
		{"right taskbar", trayRect{1888, 150, 1920, 182}, trayRect{0, 0, 1872, 1080}, trayPoint{1871, 166}, trayRightAlign},
		{"overflow above primary display", trayRect{1000, -180, 1032, -148}, trayRect{0, -1080, 1920, -40}, trayPoint{1016, -180}, trayRightAlign | trayBottomAlign},
		{"auto-hidden taskbar", trayRect{1700, 1048, 1732, 1080}, trayRect{0, 0, 1920, 1080}, trayPoint{1716, 1048}, trayRightAlign | trayBottomAlign},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, flags := trayMenuAnchor(test.icon, test.work)
			if got != test.want || flags != test.flags {
				t.Fatalf("anchor = %+v, flags = %#x; want %+v, %#x", got, flags, test.want, test.flags)
			}
		})
	}
}

func TestWindowsManagerOwnsTrayAndStopsTogether(t *testing.T) {
	for _, stopFrom := range []string{"tray", "manager API"} {
		t.Run(stopFrom, func(t *testing.T) {
			dir, client := startTestManagerServer(t)
			window := findTray(dir)
			var pid uint32
			_, err := windows.GetWindowThreadProcessId(windows.HWND(window), &pid)
			if err != nil || int(pid) != client.Endpoint.PID {
				t.Fatalf("tray window %#x belongs to PID %d, manager PID is %d: %v", window, pid, client.Endpoint.PID, err)
			}
			windowDPI := trayUser32.NewProc("GetWindowDpiAwarenessContext")
			awareness := trayUser32.NewProc("GetAwarenessFromDpiAwarenessContext")
			if windowDPI.Find() == nil && awareness.Find() == nil {
				dpiContext, _, _ := windowDPI.Call(window)
				if level, _, _ := awareness.Call(dpiContext); level != 2 { // DPI_AWARENESS_PER_MONITOR_AWARE
					t.Fatalf("tray window DPI awareness = %d, want per-monitor awareness", int32(level))
				}
			}
			// A second launcher must reuse both the endpoint and the tray.
			second, err := EnsureRunning(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			second.Close()
			if second.Endpoint != client.Endpoint || findTray(dir) != window {
				t.Fatal("second launch did not reuse the manager and tray")
			}
			if stopFrom == "tray" {
				if sent, _, err := trayPostMessage.Call(window, 0x10, 0, 0); sent == 0 { // WM_CLOSE
					t.Fatal(err)
				}
			} else if err := client.Call(t.Context(), http.MethodPost, "/api/stop", struct{}{}, nil); err != nil {
				t.Fatal(err)
			}
			awaitCondition(t, func() bool {
				_, err := os.Stat(filepath.Join(dir, "endpoint.json"))
				return os.IsNotExist(err) && findTray(dir) == 0
			})
		})
	}
}
