package hostnet

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/mythologyli/zju-connect/internal/securefile"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// Pin the complete signed distribution, including its license, to the digest
// published on https://www.wintun.net/. Never load a loose DLL from the caller.
const (
	wintunZip    = "wintun-0.14.1.zip"
	wintunDigest = "07c256185d6ee3652e09fa55c0b673e2624b565e02c4b9091c79ca7d2f24ef51"
	archiveLimit = 8 << 20
)

func verifyArchive(data []byte) error {
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != wintunDigest {
		return errors.New("Wintun 0.14.1 archive SHA-256 mismatch")
	}
	return nil
}

// Network I/O is confined to the unprivileged caller. The installer verifies
// the bytes again before reading any ZIP entries.
func prepareArchive() (string, func(), error) {
	exe, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(filepath.Dir(exe), wintunZip)
	data, err := securefile.ReadLimited(path, archiveLimit)
	if err == nil {
		return path, func() {}, verifyArchive(data)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", nil, err
	}
	client := http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get("https://www.wintun.net/builds/" + wintunZip)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("Wintun download: %s", resp.Status)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, archiveLimit+1))
	if err != nil {
		return "", nil, err
	}
	if err := verifyArchive(data); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp("", "tinyrill-wintun-")
	if err != nil {
		return "", nil, err
	}
	path = filepath.Join(dir, wintunZip)
	cleanup := func() { _ = os.Remove(path); _ = os.Remove(dir) }
	if err := os.WriteFile(path, data, 0600); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}

func serviceDir() (string, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "tinyrill TUN"), nil
}

func verifyService(s *mgr.Service, sid string) error {
	cfg, err := s.Config()
	if err != nil {
		return err
	}
	dir, err := serviceDir()
	if err != nil {
		return err
	}
	args, err := windows.DecomposeCommandLine(cfg.BinaryPathName)
	if err != nil || len(args) != 3 || !strings.EqualFold(args[0], filepath.Join(dir, "tinyrill.exe")) ||
		args[1] != serviceCommand || args[2] != sid || cfg.ServiceType != windows.SERVICE_WIN32_OWN_PROCESS {
		return errors.New("TUN service registration belongs to another installation or Windows account")
	}
	return nil
}

func copyNew(path string, r io.Reader) error {
	// Explicit ownership prevents the initiating user from changing the
	// DACL through implicit owner rights on the service executable or DLL.
	sa, err := securityAttributes("O:BAD:P(A;;FA;;;BA)(A;;FA;;;SY)")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), path)
	_, err = io.Copy(f, r)
	return errors.Join(err, f.Close())
}

func installFiles(dir, archive string) (err error) {
	if !filepath.IsAbs(archive) || len(filepath.VolumeName(archive)) != 2 || filepath.Base(archive) != wintunZip {
		return errors.New("expected a local Wintun archive")
	}
	data, err := securefile.ReadLimited(archive, archiveLimit)
	if err != nil {
		return err
	}
	if err = verifyArchive(data); err != nil {
		return err
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	arch := runtime.GOARCH
	if arch == "386" {
		arch = "x86"
	}
	dll, err := z.Open("wintun/bin/" + arch + "/wintun.dll")
	if err != nil {
		return err
	}
	defer dll.Close()
	license, err := z.Open("wintun/LICENSE.txt")
	if err != nil {
		return err
	}
	defer license.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	source, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer source.Close()
	// The folder must be newly created. Do not follow pre-existing junctions
	// or promote a user-writable portable installation to a service image.
	sa, err := securityAttributes("O:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	if err = windows.CreateDirectory(name, sa); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, removeFiles(dir))
		}
	}()
	if err = copyNew(filepath.Join(dir, "tinyrill.exe"), source); err != nil {
		return err
	}
	if err = copyNew(filepath.Join(dir, "wintun.dll"), dll); err != nil {
		return err
	}
	return copyNew(filepath.Join(dir, "WINTUN-LICENSE.txt"), license)
}

func removeFiles(dir string) error {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	attr, err := windows.GetFileAttributes(name)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	if attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attr&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return errors.New("unexpected TUN service directory")
	}
	for _, filename := range []string{"tinyrill.exe", "wintun.dll", "WINTUN-LICENSE.txt"} {
		path := filepath.Join(dir, filename)
		// The SCM can report Stopped before Windows unmaps the service image.
		for attempt := 0; ; attempt++ {
			err := os.Remove(path)
			if err == nil || errors.Is(err, os.ErrNotExist) {
				break
			}
			if attempt >= 20 || (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
				return err
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return os.Remove(dir)
}

func installService(sid, archive string) (err error) {
	dir, err := serviceDir()
	if err != nil {
		return err
	}
	scm, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer scm.Disconnect()
	if err = installFiles(dir, archive); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, removeFiles(dir))
		}
	}()
	s, err := scm.CreateService(serviceName, filepath.Join(dir, "tinyrill.exe"), mgr.Config{
		StartType: mgr.StartManual, DisplayName: "tinyrill TUN", ErrorControl: mgr.ErrorNormal,
	}, serviceCommand, sid)
	if err != nil {
		return err
	}
	defer s.Close()
	defer func() {
		if err != nil {
			err = errors.Join(err, s.Delete())
		}
	}()
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("O:BAD:P(A;;0xf01ff;;;SY)(A;;0xf01ff;;;BA)(A;;0x%x;;;%s)", clientRights, sid))
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(s.Handle, windows.SE_SERVICE, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION, owner, nil, acl, nil)
}

func uninstallService(sid string) error {
	dir, err := serviceDir()
	if err != nil {
		return err
	}
	s, err := serviceHandle(windows.DELETE | windows.SERVICE_QUERY_CONFIG | windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return err
	}
	defer s.Close()
	if err := verifyService(s, sid); err != nil {
		return err
	}
	status, err := s.Query()
	if err != nil {
		return err
	}
	if status.State != svc.Stopped {
		return errors.New("stop TUN before uninstalling its service")
	}
	if err := s.Delete(); err != nil {
		return err
	}
	return removeFiles(dir)
}

func verifySetupCaller(process windows.Handle) error {
	var path [32768]uint16
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(process, 0, &path[0], &size); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if !strings.EqualFold(windows.UTF16ToString(path[:size]), exe) {
		return windows.ERROR_ACCESS_DENIED
	}
	return nil
}

// Obtain the requesting user's SID from the original process, including
// when a different administrator supplies credentials at the UAC prompt.
func runSetup(args []string) error {
	if !windows.GetCurrentProcessToken().IsElevated() || len(args) < 2 {
		return windows.ERROR_ACCESS_DENIED
	}
	pid, err := strconv.ParseUint(args[1], 10, 32)
	if err != nil {
		return err
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	if err := verifySetupCaller(process); err != nil {
		return err
	}
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sid := user.User.Sid.String()
	switch {
	case args[0] == "install" && len(args) == 3:
		return installService(sid, args[2])
	case args[0] == "uninstall" && len(args) == 2:
		return uninstallService(sid)
	default:
		return windows.ERROR_INVALID_PARAMETER
	}
}

// SHELLEXECUTEINFOW, with the union represented by a pointer-sized field.
type shellExecuteInfo struct {
	size, mask                        uint32
	window                            windows.Handle
	verb, file, parameters, directory *uint16
	show                              int32
	instance                          windows.Handle
	idList                            uintptr
	class                             *uint16
	classKey                          windows.Handle
	hotKey                            uint32
	icon, process                     windows.Handle
}

func elevate(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	info := shellExecuteInfo{mask: 0x40 | 0x100 | 0x400} // NOCLOSEPROCESS, NOASYNC, FLAG_NO_UI
	info.size = uint32(unsafe.Sizeof(info))
	info.verb, _ = windows.UTF16PtrFromString("runas")
	info.file, err = windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	info.parameters, err = windows.UTF16PtrFromString(windows.ComposeCommandLine(args))
	if err != nil {
		return err
	}
	result, _, callErr := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&info)))
	if result == 0 {
		return fmt.Errorf("Windows elevation: %w", callErr)
	}
	if info.process == 0 {
		return errors.New("no TUN setup process handle")
	}
	defer windows.CloseHandle(info.process)
	status, err := windows.WaitForSingleObject(info.process, 60000)
	if err != nil {
		return err
	}
	if status != windows.WAIT_OBJECT_0 {
		return errors.New("TUN setup timed out; check the service state")
	}
	var code uint32
	if err = windows.GetExitCodeProcess(info.process, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("TUN service setup: %w", syscall.Errno(code))
	}
	return nil
}

func ChangeService(action string) error {
	if action != "install" && action != "uninstall" {
		return errors.New("unknown service action")
	}
	s, err := serviceHandle(clientRights)
	if err == nil {
		user, userErr := windows.GetCurrentProcessToken().GetTokenUser()
		if userErr == nil {
			userErr = verifyService(s, user.User.Sid.String())
		}
		status, queryErr := s.Query()
		s.Close()
		if userErr != nil || queryErr != nil {
			return errors.Join(userErr, queryErr)
		}
		if action == "install" {
			return nil
		}
		if status.State != svc.Stopped {
			return errors.New("stop TUN before uninstalling its service")
		}
	} else if !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return err
	} else if action == "uninstall" {
		return nil
	}
	args := []string{setupCommand, action, strconv.Itoa(os.Getpid())}
	if action == "install" {
		path, cleanup, err := prepareArchive()
		if err != nil {
			return fmt.Errorf("place the official %s next to tinyrill.exe for offline installation: %w", wintunZip, err)
		}
		defer cleanup()
		args = append(args, path)
	}
	return elevate(args)
}
