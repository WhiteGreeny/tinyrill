package hostnet

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func securityAttributes(sddl string) (*windows.SecurityAttributes, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

func pipePath(nonce string) (*uint16, error) {
	if len(nonce) != 32 {
		return nil, errors.New("invalid TUN pipe identifier")
	}
	if _, err := hex.DecodeString(nonce); err != nil {
		return nil, err
	}
	return windows.UTF16PtrFromString(`\\.\pipe\tinyrill-tun-` + nonce)
}

const pipeRights = windows.FILE_READ_DATA | windows.FILE_WRITE_DATA | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE

func acceptManager(ctx context.Context, sid, nonce string, managerPID uint32) (*os.File, error) {
	name, err := pipePath(nonce)
	if err != nil {
		return nil, err
	}
	// Grant data access only. FILE_GENERIC_WRITE also grants create-instance.
	sa, err := securityAttributes(fmt.Sprintf("D:P(A;;GA;;;SY)(A;;0x%x;;;%s)", pipeRights, sid))
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 256<<10, 256<<10, 0, sa)
	if err != nil {
		return nil, err
	}
	if err := connectManager(ctx, h, managerPID); err != nil {
		windows.CloseHandle(h)
		return nil, err
	}
	return os.NewFile(uintptr(h), "tinyrill-manager"), nil
}

func connectManager(ctx context.Context, h windows.Handle, pid uint32) error {
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(event)
	op := &windows.Overlapped{HEvent: event}
	err = windows.ConnectNamedPipe(h, op)
	if err == windows.ERROR_IO_PENDING {
		var n uint32
		for {
			status, waitErr := windows.WaitForSingleObject(event, 100)
			if waitErr != nil || ctx.Err() != nil {
				_ = windows.CancelIoEx(h, op)
				_ = windows.GetOverlappedResult(h, op, &n, true)
				return errors.Join(waitErr, ctx.Err())
			}
			if status == windows.WAIT_OBJECT_0 {
				err = windows.GetOverlappedResult(h, op, &n, true)
				break
			}
		}
	}
	if err != nil && err != windows.ERROR_PIPE_CONNECTED {
		return err
	}
	var peer uint32
	if err := windows.GetNamedPipeClientProcessId(h, &peer); err != nil {
		return err
	}
	if peer != pid {
		return errors.New("unexpected TUN manager process")
	}
	return nil
}

func dialService(ctx context.Context, nonce string, pid uint32) (*os.File, error) {
	name, err := pipePath(nonce)
	if err != nil {
		return nil, err
	}
	// The peer never needs to impersonate the manager.
	flags := uint32(windows.FILE_FLAG_OVERLAPPED | windows.SECURITY_SQOS_PRESENT | windows.SECURITY_IDENTIFICATION)
	for {
		h, err := windows.CreateFile(name, pipeRights, 0, nil, windows.OPEN_EXISTING, flags, 0)
		if err == nil {
			var server uint32
			if err := windows.GetNamedPipeServerProcessId(h, &server); err != nil || server != pid {
				windows.CloseHandle(h)
				return nil, errors.New("TUN pipe does not belong to the registered service")
			}
			return os.NewFile(uintptr(h), "tinyrill-service"), nil
		}
		if err != windows.ERROR_FILE_NOT_FOUND && err != windows.ERROR_PIPE_BUSY {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
