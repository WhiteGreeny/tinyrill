package hostnet

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	serviceName    = "TinyrillTUN"
	serviceCommand = "internal-tun-service"
	setupCommand   = "internal-tun-setup"
	clientRights   = windows.SERVICE_START | windows.SERVICE_QUERY_CONFIG | windows.SERVICE_QUERY_STATUS
)

func serviceHandle(rights uint32) (*mgr.Service, error) {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString(serviceName)
	h, err := windows.OpenService(scm, name, rights)
	if err != nil {
		return nil, err
	}
	return &mgr.Service{Name: serviceName, Handle: h}, nil
}

func ServiceStatus() *ServiceView {
	view := &ServiceView{}
	s, err := serviceHandle(windows.SERVICE_QUERY_STATUS)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return view
	}
	if err != nil {
		view.Error = err.Error()
		return view
	}
	defer s.Close()
	view.Installed = true
	status, err := s.Query()
	if err != nil {
		view.Error = err.Error()
	} else {
		view.Running = status.State != svc.Stopped
	}
	return view
}

func waitService(s *mgr.Service, desired svc.State, timeout time.Duration) (uint32, error) {
	until := time.Now().Add(timeout)
	for {
		status, err := s.Query()
		if err != nil {
			return 0, err
		}
		if status.State == desired {
			return status.ProcessId, nil
		}
		if desired == svc.Running && status.State == svc.Stopped {
			return 0, fmt.Errorf("TUN service exited during startup (Windows error %d)", status.Win32ExitCode)
		}
		if time.Now().After(until) {
			return 0, errors.New("timed out waiting for TUN service")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// OpenManaged only elevates an installation helper if registration is missing.
// Subsequent starts use the minimum service access granted to the installing user.
func OpenManaged(ctx context.Context, mode string) (Device, error) {
	s, err := serviceHandle(clientRights)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		if err := ChangeService("install"); err != nil {
			return nil, err
		}
		s, err = serviceHandle(clientRights)
	}
	if err != nil {
		return nil, fmt.Errorf("access TUN service for this Windows account: %w", err)
	}
	defer s.Close()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	if err := verifyService(s, user.User.Sid.String()); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	key := hex.EncodeToString(nonce[:])
	if err := s.Start(key, strconv.Itoa(os.Getpid())); err != nil {
		return nil, fmt.Errorf("start TUN service: %w", err)
	}
	pid, err := waitService(s, svc.Running, 15*time.Second)
	if err != nil {
		return nil, err
	}
	if pid == 0 {
		return nil, errors.New("TUN service process unavailable")
	}
	connect, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := dialService(connect, key, pid)
	if err != nil {
		return nil, err
	}
	return newRemote(conn, mode, func() error {
		handle, err := serviceHandle(windows.SERVICE_QUERY_STATUS)
		if err != nil {
			return err
		}
		defer handle.Close()
		_, err = waitService(handle, svc.Stopped, 10*time.Second)
		return err
	}), nil
}

type serviceHandler struct{ sid string }

func (h serviceHandler) Execute(args []string, changes <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	if len(args) != 3 {
		return false, uint32(windows.ERROR_INVALID_PARAMETER)
	}
	pid, err := strconv.ParseUint(args[2], 10, 32)
	if err != nil || pid == 0 {
		return false, uint32(windows.ERROR_INVALID_PARAMETER)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		connect, stop := context.WithTimeout(ctx, 20*time.Second)
		conn, err := acceptManager(connect, h.sid, args[1], uint32(pid))
		stop()
		if err == nil {
			err = serveDevice(ctx, conn, func(mode string) (Device, error) {
				// Repeat preflight in the service. Never trust a client-supplied route.
				if err := Recovered(); err != nil {
					return nil, err
				}
				if _, err := Detect(mode, true); err != nil {
					return nil, err
				}
				return openAdapter()
			})
		}
		done <- err
	}()
	current := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- current
	for {
		select {
		case change := <-changes:
			switch change.Cmd {
			case svc.Interrogate:
				status <- current
			case svc.Stop, svc.Shutdown:
				current = svc.Status{State: svc.StopPending, WaitHint: 10000}
				status <- current
				cancel()
			}
		case err := <-done:
			if err != nil && ctx.Err() == nil && !errors.Is(err, windows.ERROR_BROKEN_PIPE) && !errors.Is(err, windows.ERROR_NO_DATA) {
				return true, 1
			}
			return false, 0
		}
	}
}

// ServiceCommand runs before the desktop launcher or management CLI. Neither
// internal command loads a customer profile or starts a VPN worker.
func ServiceCommand(args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case serviceCommand:
		if len(args) != 2 {
			return true, errors.New("invalid TUN service registration")
		}
		sid, err := windows.StringToSid(args[1])
		if err != nil {
			return true, err
		}
		return true, svc.Run(serviceName, serviceHandler{sid: sid.String()})
	case setupCommand:
		return true, runSetup(args[1:])
	}
	return false, nil
}
