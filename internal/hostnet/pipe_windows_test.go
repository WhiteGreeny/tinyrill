package hostnet

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Exercise real pipe ACLs, peer PID checks, overlapped I/O and cancellation
// without touching the service database, Wintun or host network settings.
func TestLocalManagerPipe(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(nonce[:])
	sid := user.User.Sid.String()
	pid := uint32(os.Getpid())
	server := make(chan *os.File, 1)
	failed := make(chan error, 1)
	go func() {
		file, err := acceptManager(ctx, sid, key, pid)
		if err != nil {
			failed <- err
			return
		}
		server <- file
	}()
	client, err := dialService(ctx, key, pid)
	if err != nil {
		select {
		case e := <-failed:
			t.Fatalf("server: %v, client: %v", e, err)
		default:
			t.Fatal(err)
		}
	}
	defer client.Close()
	select {
	case f := <-server:
		defer f.Close()
		checkBridge(t, f, client)
	case err := <-failed:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestManagerPipeRejectsWrongPID(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(nonce[:])
	pid := uint32(os.Getpid())
	done := make(chan error, 1)
	go func() {
		file, err := acceptManager(ctx, user.User.Sid.String(), key, pid+1)
		if file != nil {
			file.Close()
		}
		done <- err
	}()
	client, _ := dialService(ctx, key, pid)
	if client != nil {
		defer client.Close()
	}
	if err := <-done; err == nil || err.Error() != "unexpected TUN manager process" {
		t.Fatalf("expected manager PID rejection, got %v", err)
	}
}

func TestInvalidServiceInputs(t *testing.T) {
	if err := verifySetupCaller(windows.CurrentProcess()); err != nil {
		t.Fatalf("unexpected setup caller error: %v", err)
	}
	if _, err := pipePath("not-a-pipe"); err == nil {
		t.Fatal("untrusted pipe name accepted")
	}
	if err := verifyArchive([]byte("arbitrary DLL")); err == nil {
		t.Fatal("unverified archive accepted")
	}
	if _, err := securityAttributes("O:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)"); err != nil {
		t.Fatal(err)
	}
}
