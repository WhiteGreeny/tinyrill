package management

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/mythologyli/zju-connect/internal/securefile"
)

type Client struct {
	Endpoint Endpoint
	http     *http.Client
}

func Connect(dir string) (*Client, error) {
	path := filepath.Join(dir, "endpoint.json")
	if err := securefile.Check(path); err != nil {
		return nil, fmt.Errorf("background manager is unavailable: %w", err)
	}
	data, err := securefile.ReadLimited(path, 4096)
	if err != nil {
		return nil, err
	}
	var endpoint Endpoint
	if json.Unmarshal(data, &endpoint) != nil || len(endpoint.Token) < 26 {
		return nil, errors.New("invalid manager endpoint file")
	}
	host, port, err := net.SplitHostPort(endpoint.Address)
	if err != nil || host != "127.0.0.1" || port == "" {
		return nil, errors.New("manager endpoint must be loopback")
	}
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext, ResponseHeaderTimeout: time.Minute, IdleConnTimeout: 15 * time.Second}
	return &Client{Endpoint: endpoint, http: &http.Client{Transport: transport, Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (c *Client) Close() { c.http.CloseIdleConnections() }

func (c *Client) Call(ctx context.Context, method, path string, body, result any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://"+c.Endpoint.Address+path, reader)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.Endpoint.Token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		return errors.New("cannot reach the background manager; use manager start")
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &failure) == nil && failure.Error != "" {
			return errors.New(failure.Error)
		}
		return fmt.Errorf("manager request failed (%s)", response.Status)
	}
	if result != nil {
		return json.Unmarshal(data, result)
	}
	return nil
}

func (c *Client) Snapshot(ctx context.Context) (Snapshot, error) {
	var snapshot Snapshot
	err := c.Call(ctx, http.MethodGet, "/api/status", nil, &snapshot)
	if err == nil && (snapshot.SchemaVersion != 1 || snapshot.PID != c.Endpoint.PID) {
		err = errors.New("manager endpoint no longer matches the recorded process")
	}
	return snapshot, err
}

func EnsureRunning(ctx context.Context, dir string) (*Client, error) {
	if client, err := Connect(dir); err == nil {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err = client.Snapshot(probe)
		cancel()
		if err == nil {
			return client, nil
		}
		client.Close()
	}
	if err := securefile.MakeDir(dir); err != nil {
		return nil, err
	}
	if err := launchDetached(dir, "manager", "serve", "--manager-dir", dir); err != nil {
		return nil, err
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, fmt.Errorf("manager did not become ready; inspect %s", filepath.Join(dir, "manager-start.log"))
		case <-ticker.C:
			if client, err := Connect(dir); err == nil {
				probe, cancel := context.WithTimeout(ctx, time.Second)
				_, err = client.Snapshot(probe)
				cancel()
				if err == nil {
					return client, nil
				}
				client.Close()
			}
		}
	}
}

func launchDetached(dir string, args ...string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if err := securefile.MakeDir(dir); err != nil {
		return err
	}
	name := "manager-start.log"
	if len(args) > 0 && args[0] == "tray" {
		name = "tray-start.log"
	}
	file, err := securefile.Create(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer file.Close()
	cmd := exec.Command(executable, args...)
	backgroundProcess(cmd)
	cmd.Stdout, cmd.Stderr = file, file
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (c *Client) PageURL(connection string) string {
	fragment := url.Values{"token": {c.Endpoint.Token}}
	if connection != "" {
		fragment.Set("connection", connection)
	}
	return "http://" + c.Endpoint.Address + "/#" + fragment.Encode()
}
