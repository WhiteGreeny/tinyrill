package tundns

import (
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"time"

	"github.com/mythologyli/zju-connect/internal/securefile"
)

// Reserve /24 blocks before issuing answers. After a restart a block cannot
// be assigned to new names while a cached answer might still be in use.
// No queried domains or customer identities are persisted.
type leases struct {
	path     string
	previous [128]int64
	current  [128]int64
}

func (s *Server) LoadLeases(dir string) error {
	l := &s.leases
	l.path = filepath.Join(dir, "tun-leases.json")
	data, err := securefile.ReadLimited(l.path, 4096)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var stamps []int64
	if json.Unmarshal(data, &stamps) != nil || len(stamps) != len(l.previous) {
		return errors.New("invalid TUN address lease file")
	}
	copy(l.previous[:], stamps)
	l.current = l.previous
	return nil
}

func (l *leases) blocked(ip netip.Addr, now time.Time) bool {
	return fake.Contains(ip) && l.previous[ip.As4()[2]-128] > now.Unix()
}

func (l *leases) reserve(ip netip.Addr, now time.Time) error {
	block := ip.As4()[2] - 128
	if l.path == "" || l.current[block] >= now.Add(retention).Unix() {
		return nil
	}
	next := l.current
	next[block] = now.Add(retention + time.Minute).Unix()
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := securefile.Write(l.path, data); err != nil {
		return err
	}
	l.current = next
	return nil
}
