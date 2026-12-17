package hostnet

import (
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"

	"github.com/mythologyli/zju-connect/configs"
	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wintun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

func Detect(mode string, preflight bool) (Exit, error) {
	table, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return Exit{}, err
	}
	var best Exit
	var captured uint8
	var metric uint64
	for _, route := range table {
		prefix := route.DestinationPrefix.Prefix()
		if !preflight && prefix.Bits() == 1 {
			iface, err := net.InterfaceByIndex(int(route.InterfaceIndex))
			if err == nil && iface.Name == Name && iface.Flags&net.FlagUp != 0 {
				captured |= 1 << (prefix.Addr().As4()[0] >> 7)
			}
		}
		if preflight {
			if err := checkRoute(prefix, mode); err != nil {
				return Exit{}, err
			}
		}
		if prefix.Bits() != 0 {
			continue
		}
		row, err := route.InterfaceLUID.IPInterface(windows.AF_INET)
		if err != nil || !row.Connected {
			continue
		}
		cost := uint64(route.Metric) + uint64(row.Metric)
		if best.Name != "" && cost >= metric {
			continue
		}
		iface, err := net.InterfaceByIndex(int(route.InterfaceIndex))
		if err != nil || iface.Name == Name || iface.Flags&net.FlagUp == 0 {
			continue
		}
		servers, err := route.InterfaceLUID.DNS()
		if err != nil {
			return Exit{}, err
		}
		best, metric = Exit{Name: iface.Name, DNS: servers}, cost
	}
	if !preflight && captured != 3 {
		return best, errors.New("one or both TUN capture routes are missing")
	}
	if best.Name == "" {
		return Exit{}, errors.New("no active IPv4 default route")
	}
	return best, nil
}

type device struct {
	adapter *wintun.Adapter
	session wintun.Session
	luid    winipcfg.LUID
	mu      sync.RWMutex
	closed  atomic.Bool
}

func openAdapter() (Device, error) {
	adapter, err := wintun.CreateAdapter(Name, "Wintun", nil)
	if err != nil {
		return nil, err
	}
	session, err := adapter.StartSession(4 << 20)
	if err != nil {
		return nil, errors.Join(err, adapter.Close())
	}
	d := &device{adapter: adapter, session: session, luid: winipcfg.LUID(adapter.LUID())}
	row, err := d.luid.IPInterface(windows.AF_INET)
	if err == nil {
		row.UseAutomaticMetric, row.Metric, row.NLMTU = false, 1, MTU
		err = row.Set()
	}
	if err == nil {
		err = d.luid.AddIPAddress(netip.MustParsePrefix(configs.TUNAddress))
	}
	if err != nil {
		return nil, errors.Join(err, d.Close())
	}
	return d, nil
}

func (d *device) Activate(dns bool) error {
	for _, prefix := range routes {
		if err := d.luid.AddRoute(netip.MustParsePrefix(prefix), netip.IPv4Unspecified(), 0); err != nil {
			return err
		}
	}
	if dns {
		return d.luid.SetDNS(windows.AF_INET, []netip.Addr{netip.MustParseAddr(configs.TUNServer)}, nil)
	}
	return nil
}

func (d *device) Read(p []byte) (int, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for !d.closed.Load() {
		packet, err := d.session.ReceivePacket()
		if err == windows.ERROR_NO_MORE_ITEMS {
			if _, err := windows.WaitForSingleObject(d.session.ReadWaitEvent(), 200); err != nil {
				return 0, err
			}
			continue
		}
		if err != nil {
			return 0, err
		}
		n := copy(p, packet)
		d.session.ReleaseReceivePacket(packet)
		return n, nil
	}
	return 0, net.ErrClosed
}

func (d *device) Write(p []byte) (int, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed.Load() {
		return 0, net.ErrClosed
	}
	if len(p) == 0 || len(p) > wintun.PacketSizeMax {
		return 0, io.ErrShortWrite
	}
	packet, err := d.session.AllocateSendPacket(len(p))
	if err == windows.ERROR_BUFFER_OVERFLOW {
		// Treat transient ring saturation as packet loss.
		return len(p), nil
	}
	if err != nil {
		return 0, err
	}
	copy(packet, p)
	d.session.SendPacket(packet)
	return len(p), nil
}

func (d *device) Close() error {
	if d.closed.Swap(true) {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.session.End()
	return d.adapter.Close()
}
