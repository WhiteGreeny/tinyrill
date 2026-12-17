package management

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mythologyli/zju-connect/client/authchallenge"
	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/securefile"
	"github.com/mythologyli/zju-connect/internal/state"
	"go.yaml.in/yaml/v3"
)

type Endpoint struct {
	Address string `json:"address"`
	Token   string `json:"token"`
	PID     int    `json:"pid"`
}

func Serve(ctx context.Context, dir string) (err error) {
	directory, err := state.Acquire(dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	path := filepath.Join(dir, "manager.yaml")
	config, err := configs.LoadManager(path)
	if os.IsNotExist(err) {
		config = configs.DefaultManager()
		data, encodeErr := yaml.Marshal(config)
		if encodeErr != nil {
			return encodeErr
		}
		err = securefile.Write(path, data)
	}
	if err != nil {
		return err
	}
	m, err := newManager(ctx, dir, config)
	if err != nil {
		return err
	}
	defer m.close()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	endpoint := Endpoint{Address: listener.Addr().String(), Token: rand.Text(), PID: os.Getpid()}
	trayDone, err := startManagerTray(m, endpoint)
	if err != nil {
		return err
	}
	if trayDone != nil {
		defer func() {
			m.cancel()
			err = errors.Join(err, <-trayDone)
		}()
	}
	data, _ := json.Marshal(endpoint)
	endpointPath := filepath.Join(dir, "endpoint.json")
	if err := securefile.Write(endpointPath, data); err != nil {
		return err
	}
	defer os.Remove(endpointPath)
	server := &http.Server{Handler: m.handler(endpoint), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(listener) }()
	go m.startAutomatic()
	m.logs.add(LogRecord{Message: "background manager started"})
	select {
	case <-m.ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = server.Shutdown(shutdown)
		cancel()
		_ = server.Close()
		return nil
	case err := <-finished:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func decodeRequest(w http.ResponseWriter, r *http.Request, target any) error {
	if r.Header.Get("Content-Type") != "application/json" {
		return errors.New("application/json is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("invalid request body")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return errors.New("request must contain one JSON value")
	}
	return nil
}

func jsonResponse(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
func apiError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": safeError(err)})
}

func (m *Manager) handler(endpoint Endpoint) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if r.Host != endpoint.Address || r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+endpoint.Address || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "origin rejected", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodGet && servePage(w, r) {
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+endpoint.Token)) != 1 {
			http.Error(w, "manager authentication required", http.StatusUnauthorized)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/tun":
			jsonResponse(w, m.snapshot().TUN)
		case "POST /api/tun":
			var request tunRequest
			if err := decodeRequest(w, r, &request); err != nil {
				apiError(w, err)
				return
			}
			if err := m.tunAction(request); err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, m.snapshot().TUN)
		case "GET /api/status":
			jsonResponse(w, m.snapshot())
		case "GET /api/resources":
			query := r.URL.Query()
			list, err := m.connectionResources(query.Get("id"), query.Get("since"))
			if err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, list)
		case "GET /api/settings":
			view, err := m.connectionSettings(r.URL.Query().Get("id"))
			if err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, view)
		case "POST /api/settings":
			var request settingsRequest
			if err := decodeRequest(w, r, &request); err != nil {
				apiError(w, err)
				return
			}
			if err := m.saveSettings(request); err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, map[string]bool{"saved": true})
		case "GET /api/logs":
			after, _ := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
			jsonResponse(w, m.logs.list(after, r.URL.Query().Get("connection"), r.URL.Query().Get("group")))
		case "GET /api/auth":
			m.mu.RLock()
			c := m.connections[r.URL.Query().Get("id")]
			var challenge *authchallenge.Challenge
			if c != nil && !c.submitted && c.challenge != nil && time.Now().Before(c.challenge.Meta.Expires) {
				challenge = c.challenge
			}
			m.mu.RUnlock()
			jsonResponse(w, challenge)
		case "POST /api/auth":
			var reply authReply
			if err := decodeRequest(w, r, &reply); err != nil {
				apiError(w, err)
				return
			}
			if err := m.submitAuth(reply); err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, map[string]bool{"accepted": true})
		case "POST /api/connections":
			var request AddConnection
			if err := decodeRequest(w, r, &request); err != nil {
				apiError(w, err)
				return
			}
			if request.Config == "" {
				apiError(w, errors.New("configuration path is required"))
				return
			}
			id, err := m.addConnection(request)
			if err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, map[string]string{"id": id})
		case "POST /api/connection-action":
			var request struct {
				Overrides   configs.RunOverrides `json:"overrides"`
				ID          string               `json:"id"`
				Action      string               `json:"action"`
				AutoConnect *bool                `json:"auto_connect"`
			}
			if err := decodeRequest(w, r, &request); err != nil {
				apiError(w, err)
				return
			}
			if err := m.connectionWithOptions(request.ID, request.Action, request.AutoConnect, request.Overrides); err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, m.snapshot())
		case "POST /api/groups":
			var group configs.Group
			if err := decodeRequest(w, r, &group); err != nil {
				apiError(w, err)
				return
			}
			if err := m.putGroup(group); err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, m.snapshot())
		case "POST /api/group-action":
			var request struct {
				ID     string `json:"id"`
				Action string `json:"action"`
			}
			if err := decodeRequest(w, r, &request); err != nil {
				apiError(w, err)
				return
			}
			if err := m.groupAction(request.ID, request.Action); err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, m.snapshot())
		case "POST /api/stop":
			var request struct{}
			if err := decodeRequest(w, r, &request); err != nil {
				apiError(w, err)
				return
			}
			jsonResponse(w, map[string]bool{"stopping": true})
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			m.cancel()
		default:
			http.NotFound(w, r)
		}
	})
}

func (m *Manager) submitAuth(reply authReply) error {
	m.mu.Lock()
	c := m.connections[reply.Response.Meta.Customer]
	if c == nil || c.worker == nil || c.challenge == nil || c.submitted || !reply.Response.Meta.Matches(c.challenge.Meta) || !time.Now().Before(c.challenge.Meta.Expires) {
		m.mu.Unlock()
		return errors.New("authentication request expired, was already answered, or belongs to another session")
	}
	challenge := c.challenge
	if len(reply.Response.Value) > 4096 || strings.ContainsRune(reply.Response.Value, 0) || reply.Response.SkipSecondaryAuth && !challenge.CanSkipSecondaryAuth {
		m.mu.Unlock()
		return errors.New("invalid authentication response")
	}
	if reply.Refresh && challenge.Kind != "click-captcha" {
		m.mu.Unlock()
		return errors.New("refresh is only supported for click captchas")
	}
	if challenge.Kind == "click-captcha" && !reply.Refresh {
		if err := authchallenge.ValidateClickResponse(challenge.Image, reply.Response.Click); err != nil {
			m.mu.Unlock()
			return err
		}
	}
	if challenge.Kind != "click-captcha" && challenge.Kind != "secret" && strings.TrimSpace(reply.Response.Value) == "" {
		m.mu.Unlock()
		return errors.New("authentication response is empty")
	}
	c.submitted = true
	w := c.worker
	m.mu.Unlock()
	if err := w.commands.write(workerCommand{Type: "auth", Reply: &reply}); err != nil {
		return fmt.Errorf("authentication process is unavailable: %w", err)
	}
	return nil
}
