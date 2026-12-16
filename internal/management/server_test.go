package management

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/securefile"
	"go.yaml.in/yaml/v3"
)

func startTestManagerServer(t *testing.T) (string, *Client) {
	t.Helper()
	dir := t.TempDir()
	config := configs.DefaultManager()
	config.Groups[0].Listen = configs.Listen{}
	data, err := yaml.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := securefile.Write(filepath.Join(dir, "manager.yaml"), data); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() { finished <- Serve(ctx, dir) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-finished:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("manager did not shut down")
		}
	})
	var client *Client
	awaitCondition(t, func() bool {
		candidate, err := Connect(dir)
		if err != nil {
			return false
		}
		probe, stop := context.WithTimeout(ctx, time.Second)
		_, err = candidate.Snapshot(probe)
		stop()
		if err != nil {
			candidate.Close()
			return false
		}
		client = candidate
		return true
	})
	t.Cleanup(client.Close)
	return dir, client
}

func TestManagedSettingsAPI(t *testing.T) {
	dir, client := startTestManagerServer(t)
	ctx := t.Context()
	path := customerFile(t, dir, "local")
	if err := client.Call(ctx, http.MethodPost, "/api/connections", AddConnection{Config: path}, nil); err != nil {
		t.Fatal(err)
	}
	var view settingsView
	if err := client.Call(ctx, http.MethodGet, "/api/settings?id=local", nil, &view); err != nil {
		t.Fatal(err)
	}
	if view.Active != nil || view.Settings.Resources == nil || *view.Settings.Resources != "full" || len(view.Reports) != 3 {
		t.Fatal("unexpected settings for stopped connection")
	}
	*view.Settings.Resources = "none"
	*view.Settings.Auth = true
	req := settingsRequest{ID: "local", Revision: view.Revision, Settings: view.Settings}
	if err := client.Call(ctx, http.MethodPost, "/api/settings", req, nil); err != nil {
		t.Fatal(err)
	}
	p, err := configs.LoadManagedProfile(path)
	if err != nil || p.Resources != "none" || !p.Diagnostics.Auth {
		t.Fatalf("customer settings not saved: %v", err)
	}
}

func TestManagerServerLifecycleAndEmbeddedPage(t *testing.T) {
	dir, client := startTestManagerServer(t)
	ctx := t.Context()
	for _, path := range []string{"/", "/app.js", "/style.css", "/logo.svg", "/logo-light.svg", "/favicon.ico"} {
		response, err := client.http.Get("http://" + client.Endpoint.Address + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || len(body) == 0 {
			t.Fatalf("page %s: %s %v", path, response.Status, err)
		}
		if strings.Contains(string(body), client.Endpoint.Token) {
			t.Fatal("management token appeared in a public asset")
		}
	}
	var result map[string]string
	if err := client.Call(ctx, http.MethodPost, "/api/connections", AddConnection{Config: customerFile(t, dir, "local")}, &result); err != nil {
		t.Fatal(err)
	}
	snapshot, err := client.Snapshot(ctx)
	if err != nil || snapshot.SummaryState != "stopped" || len(snapshot.Connections) != 1 || snapshot.Connections[0].Status.State != "stopped" {
		t.Fatalf("registration: %#v %v", snapshot, err)
	}
	if err := client.Call(ctx, http.MethodPost, "/api/stop", struct{}{}, nil); err != nil {
		t.Fatal(err)
	}
	awaitCondition(t, func() bool { _, err := os.Stat(filepath.Join(dir, "endpoint.json")); return os.IsNotExist(err) })
}
