package hostnet

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"syscall"
	"unsafe"

	"github.com/mythologyli/zju-connect/internal/routing"
	"golang.org/x/sys/windows"
)

var (
	ipHelper = windows.NewLazySystemDLL("iphlpapi.dll")
	tcpTable = ipHelper.NewProc("GetExtendedTcpTable")
	udpTable = ipHelper.NewProc("GetExtendedUdpTable")
)

// TCP owner rows have state and a four-tuple. UDP rows only have a local
// endpoint, so a shared port with multiple owners has no reliable identity.
func Owner(network string, src, dst netip.AddrPort) (routing.Process, error) {
	var result routing.Process
	proc, class, stride, offset := tcpTable, uintptr(5), 24, 4
	if network == "udp" {
		proc, class, stride, offset = udpTable, 1, 12, 0
	}
	var size uint32 = 4096
	for range 3 {
		if size < 4 || size > 16<<20 {
			break
		}
		buf := make([]byte, size)
		code, _, _ := proc.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, class, 0)
		if code == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if code != 0 {
			return result, syscall.Errno(code)
		}
		count := int(binary.LittleEndian.Uint32(buf))
		for pos := 4; count > 0 && pos+stride <= len(buf); pos += stride {
			count--
			row := buf[pos+offset : pos+stride]
			if binary.BigEndian.Uint16(row[4:]) != src.Port() {
				continue
			}
			ip := netip.AddrFrom4([4]byte(row[:4]))
			if ip != src.Addr() && !(network == "udp" && ip.IsUnspecified()) {
				continue
			}
			if network == "tcp" && (netip.AddrFrom4([4]byte(row[8:12])) != dst.Addr() ||
				binary.BigEndian.Uint16(row[12:]) != dst.Port()) {
				continue
			}
			pid := int(binary.LittleEndian.Uint32(row[len(row)-4:]))
			if result.PID != 0 && result.PID != pid {
				return routing.Process{}, errors.New("ambiguous socket owner")
			}
			result.PID = pid
		}
		break
	}
	if result.PID == 0 {
		return result, errors.New("socket owner unavailable")
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(result.PID))
	if err != nil {
		return result, err
	}
	defer windows.CloseHandle(handle)
	path := make([]uint16, 32768)
	size = uint32(len(path))
	if err := windows.QueryFullProcessImageName(handle, 0, &path[0], &size); err != nil {
		return result, err
	}
	result.Path = windows.UTF16ToString(path[:size])
	return result, nil
}
