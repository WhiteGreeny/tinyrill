package hostnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mythologyli/zju-connect/configs"
	"golang.org/x/sys/unix"
)

type device struct{ *os.File }

func run(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w: %s", name, args[0], err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func Detect(mode string, preflight bool) (Exit, error) {
	data, err := run("ip", "-j", "-4", "route", "show")
	if err != nil {
		return Exit{}, err
	}
	var table []struct {
		Dst, Dev string
		Metric   int
		Flags    []string
	}
	if err := json.Unmarshal(data, &table); err != nil {
		return Exit{}, err
	}
	var best Exit
	captured := make(map[string]bool)
	var metric int
	for _, r := range table {
		if r.Dst == "default" || r.Dst == "0.0.0.0/0" {
			if r.Dev != "" && r.Dev != Name && !strings.Contains(strings.Join(r.Flags, ","), "linkdown") &&
				(best.Name == "" || r.Metric < metric) {
				best.Name, metric = r.Dev, r.Metric
			}
			continue
		}
		if r.Dev == Name {
			captured[r.Dst] = true
		}
		if preflight {
			prefix, err := netip.ParsePrefix(r.Dst)
			if err != nil {
				if addr, err := netip.ParseAddr(r.Dst); err == nil {
					prefix = netip.PrefixFrom(addr, 32)
				} else {
					continue
				}
			}
			if err := checkRoute(prefix, mode); err != nil {
				return Exit{}, err
			}
		}
	}
	if best.Name == "" {
		return Exit{}, errors.New("no active IPv4 default route")
	}
	if data, err := run("resolvectl", "dns", best.Name); err == nil {
		for _, word := range strings.Fields(string(data)) {
			if ip, err := netip.ParseAddr(word); err == nil && ip.Is4() {
				best.DNS = append(best.DNS, ip)
			}
		}
	}
	if len(best.DNS) == 0 {
		data, _ := os.ReadFile("/etc/resolv.conf")
		for _, line := range strings.Split(string(data), "\n") {
			words := strings.Fields(line)
			if len(words) >= 2 && words[0] == "nameserver" {
				if ip, err := netip.ParseAddr(words[1]); err == nil && ip.Is4() && !ip.IsLoopback() {
					best.DNS = append(best.DNS, ip)
				}
			}
		}
	}
	if !preflight {
		for _, prefix := range routes {
			if !captured[prefix] {
				return best, fmt.Errorf("TUN capture route %s is missing", prefix)
			}
		}
	}
	return best, nil
}

func Open() (Device, error) {
	req, err := unix.NewIfreq(Name)
	if err != nil {
		return nil, err
	}
	req.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI | unix.IFF_TUN_EXCL)
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, req); err != nil {
		unix.Close(fd)
		return nil, err
	}
	d := &device{os.NewFile(uintptr(fd), Name)}
	if _, err = run("ip", "addr", "add", configs.TUNAddress, "dev", Name); err == nil {
		_, err = run("ip", "link", "set", "dev", Name, "mtu", fmt.Sprint(MTU), "up")
	}
	if err != nil {
		return nil, errors.Join(err, d.Close())
	}
	return d, nil
}

func (d *device) Activate(dns bool) error {
	for _, prefix := range routes {
		if _, err := run("ip", "route", "add", prefix, "dev", Name); err != nil {
			return err
		}
	}
	if dns {
		if _, err := run("resolvectl", "dns", Name, configs.TUNServer); err != nil {
			return err
		}
		_, err := run("resolvectl", "domain", Name, "~.")
		return err
	}
	return nil
}
