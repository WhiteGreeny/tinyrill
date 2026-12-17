//go:build !windows

package hostnet

import (
	"errors"
	"net/netip"

	"github.com/mythologyli/zju-connect/internal/routing"
)

func Owner(string, netip.AddrPort, netip.AddrPort) (routing.Process, error) {
	return routing.Process{}, errors.New("application matching requires Windows")
}
