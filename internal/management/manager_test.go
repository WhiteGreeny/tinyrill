package management

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/client/authchallenge"
	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/dial"
	"github.com/mythologyli/zju-connect/internal/instance"
	"github.com/mythologyli/zju-connect/internal/routing"
	"github.com/mythologyli/zju-connect/internal/securefile"
)

func testManager(t *testing.T) *Manager {
	t.Helper()
	config := configs.DefaultManager()
	config.Groups[0].Listen = configs.Listen{}
	m, err := newManager(context.Background(), t.TempDir(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.close)
	return m
}

func TestSnapshotSummaryState(t *testing.T) {
	for _, tc := range []struct {
		group       string
		connections []string
		pendingAuth bool // On the first connection.
		want        string
	}{
		{"listening", nil, false, "stopped"},
		{"listening", []string{"stopped", "ready"}, false, "ready"},
		{"starting", []string{"ready"}, false, "starting"},
		{"listening", []string{"reconnecting", "ready"}, false, "reconnecting"},
		{"listening", []string{"authenticating", "ready"}, true, "waiting_auth"},
		{"listening", []string{"ready", "waiting_auth"}, false, "waiting_auth"},
		{"listening", []string{"waiting_auth", "failed"}, true, "failed"},
		{"listener_error", []string{"ready"}, false, "listener_error"},
	} {
		s := Snapshot{Groups: []GroupView{{State: tc.group}}}
		for i, state := range tc.connections {
			s.Connections = append(s.Connections, ConnectionView{
				Status: instance.Status{State: state}, PendingAuth: i == 0 && tc.pendingAuth,
			})
		}
		if got := s.summaryState(); got != tc.want {
			t.Errorf("group %s, connections %v, pending auth %t: got %s, want %s", tc.group, tc.connections, tc.pendingAuth, got, tc.want)
		}
	}
}

func customerFile(t *testing.T, dir, id string) string {
	t.Helper()
	path := filepath.Join(dir, id+".yaml")
	data := "schema_version: 1\nid: " + id + "\nmode: easyconnect\nserver: example.invalid\nauth:\n  username: test\nlisten:\n  socks5: ''\n  http: ''\n"
	if err := securefile.Write(path, []byte(data)); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResourceListFollowsWorkerLifetime(t *testing.T) {
	m := testManager(t)
	w := &workerProcess{}
	m.connections["a"] = &connectionState{worker: w}
	t.Cleanup(func() { delete(m.connections, "a") })
	m.workerEvent("a", w, workerEvent{Type: "status", Status: &instance.Status{Customer: "a", State: "ready"}})
	m.workerEvent("a", w, workerEvent{Type: "resources", Resources: []instance.ResourceEntry{{Target: "private.invalid"}}})
	if list, _ := m.connectionResources("a", ""); len(list.Rows) != 0 {
		t.Fatal("published incomplete list")
	}
	m.workerEvent("a", w, workerEvent{Type: "resources_ready", Total: 1})
	list, err := m.connectionResources("a", "")
	if err != nil || len(list.Rows) != 1 || list.Total != 1 || list.Updated == "" {
		t.Fatalf("missing resource list: %v", err)
	}
	if cached, _ := m.connectionResources("a", list.Updated); len(cached.Rows) != 0 {
		t.Fatal("unchanged list sent again")
	}
	for _, record := range m.logs.list(0, "", "") {
		if strings.Contains(record.Message, "private.invalid") {
			t.Fatal("resource address leaked into management logs")
		}
	}
	m.workerEvent("a", w, workerEvent{Type: "status", Status: &instance.Status{Customer: "a", State: "reconnecting"}})
	if len(w.resources.Rows) != 0 {
		t.Fatal("old resources retained after disconnection")
	}
}

func TestManagerRegistrationAndSharedMembership(t *testing.T) {
	m := testManager(t)
	for _, id := range []string{"a", "b"} {
		if _, err := m.addConnection(AddConnection{Config: customerFile(t, m.dir, id)}); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := m.snapshot()
	if len(snapshot.Connections) != 2 || len(snapshot.Groups[0].Config.Members) != 2 || snapshot.Groups[0].Config.Default != "a" {
		t.Fatalf("default group: %#v", snapshot)
	}
	if err := m.putGroup(configs.Group{ID: "shared", Members: []string{"a"}, Default: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := m.groupAction("default", "stop"); err != nil {
		t.Fatal(err)
	}
	if m.snapshot().Connections[0].Status.State != "stopped" || m.groups["shared"].view.Config.Disabled {
		t.Fatal("group stop changed shared connection or other group")
	}
	if err := m.connectionAction("a", "remove", nil); err != nil {
		t.Fatal(err)
	}
	if m.groups["shared"].view.Config.Default != configs.Reject || len(m.groups["shared"].view.Config.Members) != 0 {
		t.Fatal("removed connection remained a routing target")
	}
	if _, err := configs.LoadManager(filepath.Join(m.dir, "manager.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestManagerImportPreservesLegacyEndpoints(t *testing.T) {
	m := testManager(t)
	m.config.Groups[0].Disabled = true
	path := customerFile(t, m.dir, "legacy")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte("socks5: ''"), []byte("socks5: '127.0.0.1:32180'"), 1)
	if err := securefile.Write(path, data); err != nil {
		t.Fatal(err)
	}
	if _, err := m.addConnection(AddConnection{Config: path, Migrate: true}); err != nil {
		t.Fatal(err)
	}
	group := m.snapshot().Groups[0].Config
	if group.Listen.SOCKS5 != "127.0.0.1:32180" || group.Listen.HTTP != "" || group.Default != "legacy" {
		t.Fatalf("legacy endpoints changed: %#v", group)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(data, after) {
		t.Fatal("import modified customer profile")
	}
}

func TestManagerRejectsSharedStateDirectory(t *testing.T) {
	m := testManager(t)
	a := customerFile(t, m.dir, "a")
	b := customerFile(t, m.dir, "b")
	for _, path := range []string{a, b} {
		data, _ := os.ReadFile(path)
		data = append(data, []byte("session:\n  state_dir: shared-state\n")...)
		if err := securefile.Write(path, data); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.addConnection(AddConnection{Config: a}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.addConnection(AddConnection{Config: b}); err == nil {
		t.Fatal("duplicate state directory accepted")
	}
}

func TestManagementAPIRejectsUnauthorizedOriginsAndReplayedAuth(t *testing.T) {
	m := testManager(t)
	var commands bytes.Buffer
	meta := authchallenge.Metadata{Customer: "a", Generation: 3, ID: rand.Text(), Expires: time.Now().Add(time.Minute)}
	m.connections["a"] = &connectionState{worker: &workerProcess{commands: &lockedEncoder{encoder: json.NewEncoder(&commands)}}, challenge: &authchallenge.Challenge{Meta: meta, Kind: "secret"}}
	t.Cleanup(func() { delete(m.connections, "a") })
	endpoint := Endpoint{Address: "127.0.0.1:12345", Token: rand.Text()}
	handler := m.handler(endpoint)
	for _, test := range []struct{ host, origin, token string }{{endpoint.Address, "", ""}, {"evil.invalid", "", endpoint.Token}, {endpoint.Address, "https://evil.invalid", endpoint.Token}} {
		r := httptest.NewRequest("GET", "http://"+test.host+"/api/status", nil)
		r.Header.Set("Origin", test.origin)
		r.Header.Set("Authorization", "Bearer "+test.token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code == http.StatusOK {
			t.Fatal("unauthorized control request accepted")
		}
	}
	serialized, _ := json.Marshal(authReply{Response: authchallenge.Response{Meta: meta, Value: "private value"}})
	var reply authReply
	_ = json.Unmarshal(serialized, &reply)
	wrong := reply
	wrong.Response.Meta.Generation--
	if err := m.submitAuth(wrong); err == nil {
		t.Fatal("another generation's response accepted")
	}
	if err := m.submitAuth(reply); err != nil {
		t.Fatal(err)
	}
	if err := m.submitAuth(reply); err == nil {
		t.Fatal("authentication replay accepted")
	}
	if records := m.logs.list(0, "", ""); len(records) != 0 {
		t.Fatal("authentication data was logged")
	}
}

// A read deadline expiring does not prove that the worker closed the stream.
func requireSessionClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Read(make([]byte, 65535)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected the retired session to close the connection, got %v", err)
	}
}

func TestPrivateDataTransportPreservesTargetAndRetiresSession(t *testing.T) {
	token := rand.Text()
	e, err := newDataEndpoint(token)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	targets := make(chan string, 1)
	e.Set(func(_ context.Context, network, address string) (net.Conn, error) {
		targets <- address
		a, b := net.Pipe()
		go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
		return a, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if c, err := dialData(ctx, e.listener.Addr().String(), "wrong-token", "tcp", "private.invalid:443"); err == nil {
		c.Close()
		t.Fatal("unauthenticated data connection accepted")
	}
	conn, err := dialData(ctx, e.listener.Addr().String(), token, "tcp", "private.invalid:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if target := <-targets; target != "private.invalid:443" {
		t.Fatalf("target changed: %s", target)
	}
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	_, _ = conn.Write([]byte("hello"))
	data := make([]byte, 5)
	if _, err := io.ReadFull(conn, data); err != nil || string(data) != "hello" {
		t.Fatalf("relay: %q %v", data, err)
	}
	e.Clear()
	requireSessionClosed(t, conn)
	if c, err := dialData(ctx, e.listener.Addr().String(), token, "tcp", "private.invalid:443"); err == nil {
		c.Close()
		t.Fatal("unavailable session accepted a stream")
	}
}

func TestAuthenticationAllowsSkippingOnlyWhenOffered(t *testing.T) {
	m := testManager(t)
	meta := authchallenge.Metadata{Customer: "a", ID: rand.Text(), Expires: time.Now().Add(time.Minute)}
	m.connections["a"] = &connectionState{
		worker:    &workerProcess{commands: &lockedEncoder{encoder: json.NewEncoder(io.Discard)}},
		challenge: &authchallenge.Challenge{Meta: meta, Kind: "sms"},
	}
	t.Cleanup(func() { delete(m.connections, "a") })
	reply := authReply{Response: authchallenge.Response{Meta: meta, Value: "123456", SkipSecondaryAuth: true}}
	if err := m.submitAuth(reply); err == nil {
		t.Fatal("skip accepted without a server offer")
	}
	m.connections["a"].challenge.CanSkipSecondaryAuth = true
	empty := reply
	empty.Response.Value = ""
	if err := m.submitAuth(empty); err == nil {
		t.Fatal("skipping secondary authentication must still provide the current code")
	}
	if err := m.submitAuth(reply); err != nil {
		t.Fatalf("offered skip rejected with a valid code: %v", err)
	}
}

func TestGroupChangesKeepExistingStreamsAndNeverFallback(t *testing.T) {
	m := testManager(t)
	targets := make(chan string, 8)
	for _, id := range []string{"a", "b"} {
		if _, err := m.addConnection(AddConnection{Config: customerFile(t, m.dir, id)}); err != nil {
			t.Fatal(err)
		}
		token := rand.Text()
		endpoint, err := newDataEndpoint(token)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(endpoint.Close)
		endpoint.Set(func(_ context.Context, network, address string) (net.Conn, error) {
			targets <- id + "/" + network + "/" + address
			a, b := net.Pipe()
			go func() { defer b.Close(); _, _ = io.Copy(b, b) }()
			return a, nil
		})
		m.connections[id].worker = &workerProcess{address: endpoint.listener.Addr().String(), token: token}
		m.connections[id].view.Status.State = "ready"
		t.Cleanup(func() { m.connections[id].worker = nil })
	}
	group := configs.Group{ID: "default", Members: []string{"a", "b"}, Default: "a"}
	if err := m.putGroup(group); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	connect := m.groupDial("default")
	first, err := connect(ctx, "tcp", "customer.invalid:443")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if got := <-targets; got != "a/tcp/customer.invalid:443" {
		t.Fatalf("first route: %s", got)
	}
	group.Default = "b"
	if err := m.putGroup(group); err != nil {
		t.Fatal(err)
	}
	second, err := connect(ctx, "tcp", "customer.invalid:443")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if got := <-targets; got != "b/tcp/customer.invalid:443" {
		t.Fatalf("updated route: %s", got)
	}
	_ = first.SetDeadline(time.Now().Add(time.Second))
	if _, err := first.Write([]byte("old")); err != nil {
		t.Fatal(err)
	}
	var payload [3]byte
	if _, err := io.ReadFull(first, payload[:]); err != nil || string(payload[:]) != "old" {
		t.Fatalf("rule change interrupted existing stream: %q %v", payload, err)
	}
	m.mu.Lock()
	m.connections["b"].view.Status.State = "waiting_auth"
	m.mu.Unlock()
	if conn, err := connect(ctx, "tcp", "customer.invalid:443"); !errors.Is(err, dial.ErrSessionUnavailable) {
		if conn != nil {
			conn.Close()
		}
		t.Fatalf("unavailable member did not fail: %v", err)
	}
	group.Default = configs.Reject
	if err := m.putGroup(group); err != nil {
		t.Fatal(err)
	}
	if conn, err := connect(ctx, "tcp", "customer.invalid:443"); !errors.Is(err, routing.ErrRejected) {
		if conn != nil {
			conn.Close()
		}
		t.Fatalf("REJECT did not fail: %v", err)
	}
	if len(targets) != 0 {
		t.Fatal("failed request was sent to another connection")
	}
}

func TestManagerWorkerHelper(t *testing.T) {
	if os.Getenv("TINYRILL_MANAGER_TEST_WORKER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		os.Exit(2)
	}
	var bootstrap workerCommand
	if json.Unmarshal(scanner.Bytes(), &bootstrap) != nil {
		os.Exit(2)
	}
	encoder := json.NewEncoder(os.Stdout)
	id := os.Getenv("TINYRILL_MANAGER_TEST_ID")
	_ = encoder.Encode(workerEvent{Type: "status", Status: &instance.Status{Customer: id, State: "ready", PID: os.Getpid(), Generation: 1}})
	for scanner.Scan() {
		var command workerCommand
		if json.Unmarshal(scanner.Bytes(), &command) != nil {
			os.Exit(2)
		}
		switch command.Type {
		case "test-crash":
			os.Exit(5)
		case "test-auth-rejection":
			_ = encoder.Encode(workerEvent{Type: "exit", Code: 4, Error: "authentication rejected"})
			os.Exit(4)
		case "stop":
			_ = encoder.Encode(workerEvent{Type: "exit", Code: 0})
			os.Exit(0)
		}
	}
	os.Exit(0)
}

func awaitCondition(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition did not complete")
}

func TestManagerRestartsExitedWorkerButHonorsManualStopAndAuthFailure(t *testing.T) {
	m := testManager(t)
	m.workerCommand = func(c configs.ManagedConnection) *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestManagerWorkerHelper$")
		cmd.Env = append(os.Environ(), "TINYRILL_MANAGER_TEST_WORKER=1", "TINYRILL_MANAGER_TEST_ID="+c.ID)
		return cmd
	}
	if _, err := m.addConnection(AddConnection{Config: customerFile(t, m.dir, "worker")}); err != nil {
		t.Fatal(err)
	}
	if err := m.connectionAction("worker", "start", nil); err != nil {
		t.Fatal(err)
	}
	awaitCondition(t, func() bool { return m.snapshot().Connections[0].Status.State == "ready" })
	m.mu.RLock()
	first := m.connections["worker"].worker
	m.mu.RUnlock()
	if err := first.commands.write(workerCommand{Type: "test-crash"}); err != nil {
		t.Fatal(err)
	}
	awaitCondition(t, func() bool {
		view := m.snapshot().Connections[0]
		return view.Status.State == "ready" && view.Status.PID != first.cmd.Process.Pid && view.Restarts == 1
	})
	if err := m.connectionAction("worker", "stop", nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(m.dir, "stopped.json"))
	if err != nil || !strings.Contains(string(data), `"worker":true`) {
		t.Fatalf("manual stop was not persisted: %s %v", data, err)
	}
	if view := m.snapshot().Connections[0]; view.Status.State != "stopped" || view.Status.PID != 0 {
		t.Fatalf("stop incomplete: %#v", view)
	}
	if err := m.connectionAction("worker", "start", nil); err != nil {
		t.Fatal(err)
	}
	awaitCondition(t, func() bool { return m.snapshot().Connections[0].Status.State == "ready" })
	m.mu.RLock()
	second := m.connections["worker"].worker
	m.mu.RUnlock()
	if err := second.commands.write(workerCommand{Type: "test-auth-rejection"}); err != nil {
		t.Fatal(err)
	}
	awaitCondition(t, func() bool { return m.snapshot().Connections[0].Status.State == "failed" })
	time.Sleep(1200 * time.Millisecond)
	if view := m.snapshot().Connections[0]; view.Status.State != "failed" || view.Restarts != 0 {
		t.Fatalf("authentication rejection was restarted: %#v", view)
	}
}
