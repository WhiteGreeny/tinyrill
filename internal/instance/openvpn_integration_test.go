package instance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/testcert"
)

type interopOutput struct {
	sync.Mutex
	bytes.Buffer
}

func (b *interopOutput) Write(p []byte) (int, error) {
	b.Lock()
	defer b.Unlock()
	return b.Buffer.Write(p)
}
func (b *interopOutput) String() string { b.Lock(); defer b.Unlock(); return b.Buffer.String() }

type interopUI struct {
	*CLIFrontend
	states chan Status
}

func (u *interopUI) Status(s Status) { u.CLIFrontend.Status(s); u.states <- s }

func interopPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	return address
}

func interopProfile(t *testing.T, lab, name string, prompt bool) configs.Profile {
	t.Helper()
	base := t.TempDir()
	files := []string{name + ".ovpn", "ca.pem", "client.pem", "client.key", "static.key", "v2-client.key", "login.txt"}
	if name == "legacytls" {
		files = append(files, "legacy-ca.pem", "legacy-client.pem", "legacy-client.key")
	}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(lab, file))
		if err != nil {
			t.Fatal(err)
		}
		if prompt && file == name+".ovpn" {
			data = bytes.ReplaceAll(data, []byte("auth-user-pass login.txt"), []byte("auth-user-pass"))
		}
		if err := os.WriteFile(filepath.Join(base, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	text := fmt.Sprintf("schema_version: 1\nid: lab-%s\nmode: openvpn\novpn_file: %s.ovpn\nlisten:\n  socks5: %s\n  http: %s\nsession:\n  setup_timeout: 20s\n  dial_timeout: 5s\n", name, name, interopPort(t), interopPort(t))
	if prompt {
		text += "auth:\n  username: labuser\n"
	}
	p, err := configs.ParseProfile([]byte(text), base)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func startInterop(t *testing.T, p configs.Profile) (*interopUI, <-chan error, *interopOutput) {
	t.Helper()
	out := &interopOutput{}
	u := &interopUI{CLIFrontend: &CLIFrontend{Profile: p, Output: out, Diagnostic: out, ResourceMode: "summary", DebugAuth: strings.HasSuffix(p.ID, "legacytls")}, states: make(chan Status, 64)}
	u.Prompt = func(context.Context, string) (string, error) { return "lab-password", nil }
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- Run(ctx, p, Material{}, u); close(result) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-result:
		case <-time.After(10 * time.Second):
			t.Error("OpenVPN instance did not stop")
		}
		u.Close()
	})
	return u, result, out
}

func awaitInteropReady(t *testing.T, u *interopUI, result <-chan error, out *interopOutput, generation uint64) {
	t.Helper()
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case s := <-u.states:
			if s.State == "ready" && s.Generation >= generation {
				return
			}
		case err := <-result:
			t.Fatalf("OpenVPN stopped: %v\n%s", err, out.String())
		case <-timer.C:
			t.Fatalf("OpenVPN did not become ready\n%s", out.String())
		}
	}
}

func interopHTTP(t *testing.T, proxy, address string) *http.Client {
	t.Helper()
	u, err := url.Parse(proxy + "://" + address)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(u), DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 6 * time.Second}
}

func interopTransfer(t *testing.T, c *http.Client, destination string) {
	t.Helper()
	payload := bytes.Repeat([]byte("OpenVPN userspace packet test\n"), 8192)
	response, err := c.Post("http://"+destination+":18080/echo", "application/octet-stream", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, int64(len(payload)+1)))
	if err != nil || response.StatusCode != 200 || !bytes.Equal(data, payload) {
		t.Fatalf("proxy transfer differs: status=%d length=%d err=%v", response.StatusCode, len(data), err)
	}
}

// scripts/test-openvpn.sh supplies official OpenVPN daemons in a separate
// network namespace. The normal unit suite does not require containers/TUN.
func TestOpenVPNInterop(t *testing.T) {
	lab := os.Getenv("TINYRILL_OPENVPN_LAB")
	if lab == "" {
		t.Skip("run scripts/test-openvpn.sh for real-server interoperability")
	}
	beforeRoutes, err := os.ReadFile("/proc/net/route")
	if err != nil {
		t.Fatal(err)
	}
	beforeDNS, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		t.Fatal(err)
	}
	beforeInterfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		routes, _ := os.ReadFile("/proc/net/route")
		dns, _ := os.ReadFile("/etc/resolv.conf")
		interfaces, _ := net.Interfaces()
		if !bytes.Equal(routes, beforeRoutes) || !bytes.Equal(dns, beforeDNS) || fmt.Sprint(interfaces) != fmt.Sprint(beforeInterfaces) {
			t.Error("host network configuration changed")
		}
	})
	for _, name := range []string{"udp", "tcp", "v2", "cbc", "lzoudp", "lzotcp", "lzopush", "legacy", "legacytls"} {
		t.Run(name, func(t *testing.T) {
			p := interopProfile(t, lab, name, name == "legacy" || name == "legacytls")
			u, result, out := startInterop(t, p)
			awaitInteropReady(t, u, result, out, 1)
			interopTransfer(t, interopHTTP(t, "http", p.Listen.HTTP), "10.77.0.1")
			interopTransfer(t, interopHTTP(t, "socks5", p.Listen.SOCKS5), "lab.test")
			if name == "legacytls" {
				for _, evidence := range []string{"TLS_DHE_RSA_WITH_AES_256_GCM_SHA384", `"sha1_accepted":true`, `"dhe_bits":2048`} {
					if !strings.Contains(out.String(), evidence) {
						t.Fatalf("legacy TLS negotiation evidence missing: %s\n%s", evidence, out.String())
					}
				}
			}
			if name == "udp" || name == "lzoudp" || name == "legacy" || name == "legacytls" {
				// Transfer across multiple server-initiated renegotiations.
				c := interopHTTP(t, "http", p.Listen.HTTP)
				deadline := time.Now().Add(20 * time.Second)
				for time.Now().Before(deadline) {
					interopTransfer(t, c, "lab.test")
					time.Sleep(500 * time.Millisecond)
				}
				log, err := os.ReadFile(filepath.Join(lab, name+".log"))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Contains(log, []byte("TLS: soft reset")) {
					t.Fatal("server did not perform a rekey")
				}
				if name == "legacy" || name == "legacytls" {
					for _, direction := range []string{"compress", "decompress"} {
						observed := false
						for _, match := range regexp.MustCompile(`LZO `+direction+` ([0-9]+) -> ([0-9]+)`).FindAllSubmatch(log, -1) {
							before, _ := strconv.Atoi(string(match[1]))
							after, _ := strconv.Atoi(string(match[2]))
							if (direction == "compress" && before > after) || (direction == "decompress" && after > before) {
								observed = true
								break
							}
						}
						if !observed {
							t.Fatalf("server did not perform actual LZO %s", direction)
						}
					}
				}
			}
		})
	}
	for _, name := range []string{"v2", "lzotcp", "legacy", "legacytls"} {
		t.Run("reconnect-"+name, func(t *testing.T) {
			p := interopProfile(t, lab, name, true)
			out := &interopOutput{}
			u := &interopUI{CLIFrontend: &CLIFrontend{Profile: p, Output: out, Diagnostic: out, ResourceMode: "none"}, states: make(chan Status, 64)}
			prompts := 0
			u.Prompt = func(context.Context, string) (string, error) { prompts++; return "lab-password", nil }
			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan error, 1)
			go func() { result <- Run(ctx, p, Material{}, u); close(result) }()
			t.Cleanup(func() {
				cancel()
				select {
				case <-result:
				case <-time.After(10 * time.Second):
					t.Error("reconnect cleanup timed out")
				}
				u.Close()
			})
			awaitInteropReady(t, u, result, out, 1)
			// Idle longer than ping-restart: keepalives must survive framing too.
			select {
			case state := <-u.states:
				t.Fatalf("idle tunnel changed state: %s\n%s", state.State, out.String())
			case err := <-result:
				t.Fatalf("idle tunnel stopped: %v\n%s", err, out.String())
			case <-time.After(7 * time.Second):
			}
			if name == "legacy" || name == "legacytls" {
				log, err := os.ReadFile(filepath.Join(lab, name+".log"))
				if err != nil {
					t.Fatal(err)
				}
				if bytes.Contains(log, []byte("Bad LZO decompression header")) || !bytes.Contains(log, []byte("RECEIVED PING PACKET")) {
					t.Fatal("server did not recognize correctly framed LZO keepalives")
				}
			}
			interopTransfer(t, interopHTTP(t, "http", p.Listen.HTTP), "lab.test")
			response, err := http.Post(os.Getenv("TINYRILL_OPENVPN_CONTROL")+"/restart/"+name, "text/plain", nil)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			if response.StatusCode != 200 {
				t.Fatal("server restart failed")
			}
			awaitInteropReady(t, u, result, out, 2)
			interopTransfer(t, interopHTTP(t, "socks5", p.Listen.SOCKS5), "lab.test")
			if prompts != 1 {
				t.Errorf("password was prompted %d times across reconnect", prompts)
			}
		})
	}
	t.Run("authentication rejected", func(t *testing.T) {
		p := interopProfile(t, lab, "tcp", true)
		out := &interopOutput{}
		u := &CLIFrontend{Profile: p, Output: out, Diagnostic: out, ResourceMode: "none", Prompt: func(context.Context, string) (string, error) { return "wrong-password", nil }}
		defer u.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		err := Run(ctx, p, Material{}, u)
		var failure *Failure
		if !errors.As(err, &failure) || failure.Code != 4 {
			t.Fatalf("auth result: %v\n%s", err, out.String())
		}
	})
	t.Run("untrusted server", func(t *testing.T) {
		p := interopProfile(t, lab, "udp", false)
		ca, _, _ := testcert.Client(t)
		if err := os.WriteFile(filepath.Join(filepath.Dir(p.OVPNFile), "ca.pem"), ca, 0600); err != nil {
			t.Fatal(err)
		}
		// Reload the changed CA through the same public configuration path.
		p, err := configs.ParseProfile([]byte(fmt.Sprintf("schema_version: 1\nid: lab-untrusted\nmode: openvpn\novpn_file: udp.ovpn\nlisten:\n  socks5: %s\n  http: %s\nsession:\n  setup_timeout: 10s\n", p.Listen.SOCKS5, p.Listen.HTTP)), filepath.Dir(p.OVPNFile))
		if err != nil {
			t.Fatal(err)
		}
		out := &interopOutput{}
		u := &CLIFrontend{Profile: p, Output: out, Diagnostic: out, ResourceMode: "none"}
		defer u.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err = Run(ctx, p, Material{}, u)
		if err == nil || strings.Contains(out.String(), `"state":"ready"`) {
			t.Fatal("untrusted OpenVPN server accepted")
		}
	})
}
