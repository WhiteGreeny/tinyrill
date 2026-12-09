package instance

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/internal/authdiag"
	"github.com/mythologyli/zju-connect/internal/securefile"
	"github.com/mythologyli/zju-connect/internal/state"
)

func TestAuthDiagnosticIsPrivateBoundedAndIndependent(t *testing.T) {
	p := testProfile(t)
	var output, diagnostic bytes.Buffer
	f := &CLIFrontend{Profile: p, Output: &output, Diagnostic: &diagnostic, Version: "test-version", Commit: "test-commit"}
	path := filepath.Join(p.Session.StateDir, "auth-debug.json")
	if f.AuthDiagnostics(1) != nil {
		t.Fatal("enabled by default")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("disabled diagnostic created a file")
	}
	dir, err := state.Acquire(p.Session.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	f.DebugAuth = true
	observer := f.AuthDiagnostics(1)
	var wg sync.WaitGroup
	for i := 0; i < maxAuthEvents+5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			observer(authdiag.Event{Endpoint: "/por/login_auth.csp", Outcome: "response"})
		}()
	}
	wg.Wait()
	f.AuthDiagnostics(2)(authdiag.Event{Endpoint: "/por/login_psw.csp", Outcome: "response"})
	if output.Len() != 0 || strings.Count(diagnostic.String(), path) != 1 {
		t.Fatal("diagnostic leaked to stdout or repeatedly announced")
	}
	f.Status(Status{State: "failed", Reason: "authentication_rejected"})
	if err := securefile.Check(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report authDiagnosticReport
	if json.Unmarshal(data, &report) != nil || len(report.Events) != maxAuthEvents || report.DroppedEvents != 6 || report.State != "failed" || report.Events[maxAuthEvents-1].Generation != 2 || report.Version != "test-version" {
		t.Fatalf("bad report: %s", data)
	}
	if bytes.Contains(output.Bytes(), []byte("events")) {
		t.Fatal("report mixed with status")
	}
	other := &CLIFrontend{Profile: p, DebugAuth: true, Diagnostic: io.Discard}
	other.AuthDiagnostics(1)
	data, _ = os.ReadFile(path)
	if json.Unmarshal(data, &report) != nil || len(report.Events) != 0 || report.DroppedEvents != 0 {
		t.Fatal("previous run retained")
	}
	// Turning the flag off does not remove evidence from an earlier run.
	disabled := &CLIFrontend{Profile: p}
	disabled.AuthDiagnostics(1)
	after, _ := os.ReadFile(path)
	if !bytes.Equal(after, data) {
		t.Fatal("disabled run changed old report")
	}
}

func TestAuthDiagnosticSurvivesFailedSetup(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`<Auth result="0"><Message>密码过期 PRIVATE_VALUE</Message><ErrorCode>9876</ErrorCode></Auth>`))
	}))
	defer server.Close()
	p := testProfile(t)
	p.Server = strings.TrimPrefix(server.URL, "https://")
	p.TLS.Mode = "insecure"
	p.Listen.HTTP, p.Listen.SOCKS5 = "127.0.0.1:0", ""
	var output, diagnostic bytes.Buffer
	f := &CLIFrontend{Profile: p, Output: &output, Diagnostic: &diagnostic, DebugAuth: true}
	defer f.Close()
	if err := Run(t.Context(), p, Material{}, f); err == nil {
		t.Fatal("bad authentication succeeded")
	}
	data, err := os.ReadFile(filepath.Join(p.Session.StateDir, "auth-debug.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report authDiagnosticReport
	if json.Unmarshal(data, &report) != nil || len(report.Events) == 0 || report.State != "failed" {
		t.Fatalf("failed authentication not retained: %s", data)
	}
	if !bytes.Contains(data, []byte("9876")) || bytes.Contains(data, []byte("PRIVATE_VALUE")) {
		t.Fatal("missing code or leaked value")
	}
}

func TestAuthDiagnosticWriteFailureDoesNotStopObserver(t *testing.T) {
	p := testProfile(t)
	dir, err := state.Acquire(p.Session.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := os.Mkdir(filepath.Join(p.Session.StateDir, "auth-debug.json"), 0700); err != nil {
		t.Fatal(err)
	}
	f := &CLIFrontend{Profile: p, DebugAuth: true, Output: io.Discard, Diagnostic: io.Discard}
	f.AuthDiagnostics(1)(authdiag.Event{Outcome: "request_failed"})
	f.Status(Status{State: "failed"})
	if len(f.authReport.Events) != 1 || !f.authWriteFailed {
		t.Fatal("writer failure disrupted capture")
	}
}

func TestOpenVPNDiagnosticWritesProgressAndPreservesGenerations(t *testing.T) {
	p := testProfile(t)
	p.Protocol = "openvpn"
	dir, err := state.Acquire(p.Session.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	var output, diagnostic bytes.Buffer
	f := &CLIFrontend{Profile: p, Output: &output, Diagnostic: &diagnostic, DebugAuth: true}
	remaining, osCode := int64(120000), uint64(10054)
	for generation := uint64(1); generation <= 2; generation++ {
		f.AuthDiagnostics(generation)(authdiag.Event{
			At: time.Now().UTC(), Endpoint: "openvpn/handshake", Outcome: "setup_failed",
			OpenVPN: &authdiag.OpenVPNEvent{
				Stage: "handshake", Message: "Transport read failed", Network: "udp",
				Remote: "192.0.2.1:1194", SetupRemainingMS: &remaining,
				Traffic: authdiag.OpenVPNTraffic{SentPackets: 4, HardResetRetries: 3},
				TLS:     &authdiag.OpenVPNTLS{Version: "TLS 1.2", CipherSuite: "TLS_DHE_RSA_WITH_AES_256_GCM_SHA384", DHEBits: 2048, CertificateVerified: true, SHA1Accepted: true},
				Failure: &authdiag.OpenVPNFailure{Stage: "server_reset", Code: "socket_error", Message: "Socket read failed", Operation: "read", OSCode: &osCode},
			},
		})
	}
	if output.Len() != 0 {
		t.Fatal("OpenVPN progress polluted the JSON status stream")
	}
	for _, value := range []string{"[OpenVPN]", "generation=1", "generation=2", "stage=handshake", "received_packets=0", "hard_reset_retries=3", "10054", "TLS_DHE_RSA_WITH_AES_256_GCM_SHA384", `"dhe_bits":2048`} {
		if !strings.Contains(diagnostic.String(), value) {
			t.Fatalf("terminal diagnostic missing %q", value)
		}
	}
	f.Status(Status{State: "failed", Reason: "connection_failed"})
	path := filepath.Join(p.Session.StateDir, "auth-debug.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report authDiagnosticReport
	if json.Unmarshal(data, &report) != nil || len(report.Events) != 2 || report.Events[0].Generation != 1 || report.Events[1].Generation != 2 || report.State != "failed" {
		t.Fatalf("failed setup or reconnect history lost: %s", data)
	}
	if report.Events[1].OpenVPN.Failure.OSCode == nil || *report.Events[1].OpenVPN.Failure.OSCode != 10054 {
		t.Fatal("persisted diagnostic lost OS error code")
	}
	if report.Events[1].OpenVPN.TLS == nil || !report.Events[1].OpenVPN.TLS.SHA1Accepted {
		t.Fatal("persisted diagnostic lost TLS compatibility metadata")
	}
	if err := securefile.Check(path); err != nil {
		t.Fatal(err)
	}
}
