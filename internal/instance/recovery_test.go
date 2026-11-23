package instance

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/client"
	"github.com/mythologyli/zju-connect/client/atrust/auth"
	"github.com/mythologyli/zju-connect/client/easyconnect"
	"github.com/mythologyli/zju-connect/internal/identity"
	"github.com/mythologyli/zju-connect/internal/state"
)

func TestECRecoveryUsesOneLoginPerInterruptionWithinBudget(t *testing.T) {
	p := testProfile(t)
	p.Auth.RememberPassword = true
	p.Session.ReconnectAttempts = 1
	var r recovery
	if !r.schedule(p, io.EOF, true, false) || r.reason != retryTransport {
		t.Fatal("a transport failure after ready should first resume the session")
	}
	if !r.schedule(p, easyconnect.ErrNoResource, false, true) || r.reason != retryLogin || r.attempts != 1 {
		t.Fatal("failed resume should get a password login within the same recovery")
	}
	for _, err := range []error{easyconnect.ErrNoResource, client.ErrAuthenticationRejected, io.EOF} {
		if r.schedule(p, err, false, false) {
			t.Fatalf("unexpected repeat after fresh login failed: %v", err)
		}
	}
	if r.schedule(p, easyconnect.ErrSangforShutdown, true, false) {
		t.Fatal("a later interruption exceeded the process recovery budget")
	}
	for _, err := range []error{easyconnect.ErrSangforShutdown, easyconnect.ErrSessionInvalid} {
		var online recovery
		if !online.schedule(p, err, true, false) || online.reason != retryLogin {
			t.Fatalf("ended online session should start a new login: %v", err)
		}
	}
	for _, tc := range []struct {
		protocol string
		remember bool
		budget   int
		err      error
		resumed  bool
	}{
		{"easyconnect", false, 3, easyconnect.ErrNoResource, true},
		{"easyconnect", true, 0, easyconnect.ErrNoResource, true},
		{"easyconnect", true, 3, easyconnect.ErrNoResource, false},
		{"easyconnect", true, 3, client.ErrAuthenticationRejected, false},
		{"easyconnect", true, 3, io.EOF, true},
		{"atrust", true, 3, auth.ErrSessionInvalid, true},
	} {
		var cold recovery
		p.Protocol, p.Auth.RememberPassword, p.Session.ReconnectAttempts = tc.protocol, tc.remember, tc.budget
		if cold.schedule(p, tc.err, false, tc.resumed) {
			t.Errorf("unexpected recovery for %+v", tc)
		}
	}
}

type stopOnReady struct {
	*CLIFrontend
	cancel context.CancelFunc
}

func (f *stopOnReady) Status(s Status) {
	f.CLIFrontend.Status(s)
	if s.State == "ready" {
		f.cancel()
	}
}

func TestRunECRecoversStaleSnapshotFromRememberedPassword(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const fresh = "2222222222222222"
	var logins atomic.Int32
	var reject atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/por/conf.csp":
			io.WriteString(w, "<Conf/>")
		case "/por/rclist.csp":
			if cookie, err := r.Cookie("TWFID"); err == nil && cookie.Value == fresh {
				io.WriteString(w, `<Resource><Rcs/><Other allocateVip="0"/></Resource>`)
			} else {
				io.WriteString(w, "<Auth><Message>login</Message></Auth>")
			}
		case "/por/login_auth.csp":
			fmt.Fprintf(w, "<Auth><TwfID>1111111111111111</TwfID><RSA_ENCRYPT_KEY>%x</RSA_ENCRYPT_KEY></Auth>", key.N)
		case "/por/login_psw.csp":
			logins.Add(1)
			body, _ := io.ReadAll(r.Body)
			form, _ := url.ParseQuery(string(body))
			ciphertext, _ := hex.DecodeString(form.Get("svpn_password"))
			plaintext, err := rsa.DecryptPKCS1v15(nil, key, ciphertext)
			if err != nil || string(plaintext) != "test-password" {
				t.Error("login did not use the stored password")
			}
			if reject.Load() {
				io.WriteString(w, "<Auth><Result>0</Result></Auth>")
			} else {
				fmt.Fprintf(w, "<Auth><Result>1</Result><TwfID>%s</TwfID></Auth>", fresh)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	p := testProfile(t)
	p.Server = strings.TrimPrefix(server.URL, "https://")
	p.Auth.RememberPassword = true
	p.TLS.Mode = "insecure" // The test gateway uses httptest's self-signed certificate.
	p.Credentials.Backend = "age-file"
	p.Credentials.VaultFile = filepath.Join(t.TempDir(), "test.age")
	p.Listen.HTTP, p.Listen.SOCKS5 = "127.0.0.1:0", ""
	var output bytes.Buffer
	prompts := 0
	f := &CLIFrontend{Profile: p, Output: &output, Diagnostic: io.Discard, ResourceMode: "none",
		Prompt: func(_ context.Context, label string) (string, error) {
			if label == "VPN password:" {
				prompts++
				return "test-password", nil
			}
			return "test-vault-passphrase", nil
		}}
	defer f.Close()
	// Model the previous successful login. Recovery must reload its password
	// from the vault after Authenticated released the in-memory value.
	if _, err := f.Password(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.Authenticated(t.Context())
	for _, shouldReject := range []bool{false, true} {
		d, err := state.Acquire(p.Session.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		binding := identity.ForProfile(p)
		err = d.SaveSession(binding, []byte(`{"session_id":"0000000000000000"}`))
		d.Close()
		if err != nil {
			t.Fatal(err)
		}
		output.Reset()
		reject.Store(shouldReject)
		logins.Store(0)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		err = Run(ctx, p, Material{}, &stopOnReady{CLIFrontend: f, cancel: cancel})
		cancel()
		if logins.Load() != 1 || prompts != 1 {
			t.Fatalf("records after recovery: login POSTs=%d, total VPN password prompts=%d, err=%v", logins.Load(), prompts, err)
		}
		if shouldReject {
			var failure *Failure
			if !errors.As(err, &failure) || failure.Code != 4 {
				t.Fatalf("rejected password: %v", err)
			}
			continue
		}
		if err != nil || !strings.Contains(output.String(), `"reason":"saved_session_unusable"`) || !strings.Contains(output.String(), `"generation":2,"state":"ready"`) {
			t.Fatalf("stale startup did not recover: %v, %s", err, &output)
		}
		d, err = state.Acquire(p.Session.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := d.LoadSession(binding)
		d.Close()
		var snapshot struct {
			SessionID string `json:"session_id"`
		}
		if err != nil || json.Unmarshal(saved, &snapshot) != nil || snapshot.SessionID != fresh {
			t.Fatalf("new session was not persisted: %v", err)
		}
	}
}
