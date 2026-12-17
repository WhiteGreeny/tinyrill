package management

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mythologyli/zju-connect/client/authchallenge"
	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/instance"
	"github.com/mythologyli/zju-connect/internal/terminal"
	"github.com/mythologyli/zju-connect/log"
)

type workerEvent struct {
	Resources   []instance.ResourceEntry `json:"resources,omitempty"`
	Total       int                      `json:"total,omitempty"`
	Type        string                   `json:"type"`
	Address     string                   `json:"address,omitempty"`
	Status      *instance.Status         `json:"status,omitempty"`
	Challenge   *authchallenge.Challenge `json:"challenge,omitempty"`
	ChallengeID string                   `json:"challenge_id,omitempty"`
	Code        int                      `json:"code,omitempty"`
	Error       string                   `json:"error,omitempty"`
}

type authReply struct {
	Response authchallenge.Response `json:"response"`
	Refresh  bool                   `json:"refresh,omitempty"`
}

type workerCommand struct {
	Overrides configs.RunOverrides `json:"overrides,omitempty"`
	Type      string               `json:"type"`
	Token     string               `json:"token,omitempty"`
	Reply     *authReply           `json:"reply,omitempty"`
}

type lockedEncoder struct {
	mu      sync.Mutex
	encoder *json.Encoder
}

func (e *lockedEncoder) write(value any) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.encoder.Encode(value)
}

type pendingReply struct {
	meta   authchallenge.Metadata
	result chan authReply
}

type workerFrontend struct {
	*instance.CLIFrontend
	events     *lockedEncoder
	generation atomic.Uint64
	mu         sync.Mutex
	pending    *pendingReply
}

func (f *workerFrontend) Status(status instance.Status) {
	f.generation.Store(status.Generation)
	f.CLIFrontend.Status(status)
	_ = f.events.write(workerEvent{Type: "status", Status: &status})
}

func (f *workerFrontend) Respond(ctx context.Context, challenge authchallenge.Challenge) (authchallenge.Response, error) {
	if f.Profile.Auth.Interactive == "never" {
		return authchallenge.Response{}, terminal.ErrInteractionRequired
	}
	if len(challenge.Image) > 4<<20 {
		return authchallenge.Response{}, errors.New("authentication image exceeds limit")
	}
	if len(challenge.Image) > 0 {
		if err := authchallenge.ValidateImage(challenge.Image); err != nil {
			return authchallenge.Response{}, err
		}
	}
	pending := &pendingReply{meta: challenge.Meta, result: make(chan authReply, 1)}
	f.mu.Lock()
	if f.pending != nil {
		f.mu.Unlock()
		return authchallenge.Response{}, errors.New("another authentication request is pending")
	}
	f.pending = pending
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.pending = nil
		f.mu.Unlock()
		_ = f.events.write(workerEvent{Type: "auth_clear", ChallengeID: challenge.Meta.ID})
	}()
	if err := f.events.write(workerEvent{Type: "auth", Challenge: &challenge}); err != nil {
		return authchallenge.Response{}, err
	}
	select {
	case <-ctx.Done():
		return authchallenge.Response{}, ctx.Err()
	case reply := <-pending.result:
		if ctx.Err() != nil || time.Now().After(challenge.Meta.Expires) {
			return authchallenge.Response{}, context.DeadlineExceeded
		}
		if reply.Refresh {
			return authchallenge.Response{}, authchallenge.ErrRefreshCaptcha
		}
		return reply.Response, nil
	}
}

func (f *workerFrontend) submit(reply authReply) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.pending == nil || !reply.Response.Meta.Matches(f.pending.meta) || time.Now().After(f.pending.meta.Expires) {
		return
	}
	select {
	case f.pending.result <- reply:
	default:
	}
}

func (f *workerFrontend) prompt(ctx context.Context, label string) (string, error) {
	if f.Profile.Auth.Interactive == "never" {
		return "", terminal.ErrInteractionRequired
	}
	timeout, _ := time.ParseDuration(f.Profile.Auth.Timeout)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	expires, _ := ctx.Deadline()
	meta := authchallenge.Metadata{Customer: f.Profile.ID, Generation: f.generation.Load(), ID: rand.Text(), Expires: expires}
	f.Status(instance.Status{SchemaVersion: 1, Customer: f.Profile.ID, Generation: meta.Generation, PID: os.Getpid(), State: "waiting_auth", Reason: "secret", At: time.Now().UTC()})
	reply, err := f.Respond(ctx, authchallenge.Challenge{Meta: meta, Kind: "secret", Message: label})
	if err == nil {
		f.Status(instance.Status{SchemaVersion: 1, Customer: f.Profile.ID, Generation: meta.Generation, PID: os.Getpid(), State: "authenticating", At: time.Now().UTC()})
	}
	return reply.Value, err
}

func safeError(err error) string {
	if err == nil {
		return ""
	}
	return terminal.SafeText(log.Redact(err.Error()))
}

// RunWorker is an internal entry point. Its parent owns stdin; losing that pipe
// cancels the VPN and closes all streams, including after a manager crash.
func RunWorker(ctx context.Context, path string, input io.Reader, output, diagnostic io.Writer, version, commit string) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 64<<10)
	if !scanner.Scan() {
		return 2
	}
	var bootstrap workerCommand
	if json.Unmarshal(scanner.Bytes(), &bootstrap) != nil || bootstrap.Type != "bootstrap" || len(bootstrap.Token) < 26 {
		return 2
	}
	events := &lockedEncoder{encoder: json.NewEncoder(output)}
	fail := func(code int, err error) int {
		_ = events.write(workerEvent{Type: "exit", Code: code, Error: safeError(err)})
		return code
	}
	p, err := configs.LoadManagedProfile(path)
	if err != nil {
		return fail(2, err)
	}
	if err := bootstrap.Overrides.Validate(); err != nil {
		return fail(2, err)
	}
	bootstrap.Overrides.Apply(&p)
	if err := p.ValidateForRun(); err != nil {
		return fail(2, err)
	}
	if p.Debug {
		log.EnableDebug()
	} else {
		log.DisableDebug()
	}
	f := &workerFrontend{CLIFrontend: instance.NewCLIFrontend(p, io.Discard, diagnostic, version, commit), events: events}
	f.PublishResources = func(rows []instance.ResourceEntry, total int) {
		// Keep each JSON line below the manager's scanner limit even for large ACLs.
		for len(rows) > 0 {
			n := min(128, len(rows))
			if events.write(workerEvent{Type: "resources", Resources: rows[:n]}) != nil {
				return
			}
			rows = rows[n:]
		}
		_ = events.write(workerEvent{Type: "resources_ready", Total: total})
	}
	f.Prompt, f.Responder = f.prompt, f
	defer f.Close()
	go func() {
		defer cancel()
		for scanner.Scan() {
			var command workerCommand
			if json.Unmarshal(scanner.Bytes(), &command) != nil {
				return
			}
			switch command.Type {
			case "stop":
				return
			case "auth":
				if command.Reply != nil {
					f.submit(*command.Reply)
				}
			default:
				return
			}
		}
	}()
	endpoint, err := newSessionEndpoint(bootstrap.Token, f.generation.Load)
	bootstrap.Token = ""
	if err != nil {
		return fail(2, err)
	}
	defer endpoint.Close()
	if err := events.write(workerEvent{Type: "endpoint", Address: endpoint.listener.Addr().String()}); err != nil {
		return 5
	}
	if p.OpenVPN != nil {
		for _, warning := range p.OpenVPN.Warnings {
			fmt.Fprintf(diagnostic, "Warning: %s\n", warning)
		}
	}
	material, err := instance.LoadMaterial(ctx, p, f.prompt)
	if err != nil {
		if ctx.Err() != nil {
			return fail(0, nil)
		}
		if errors.Is(err, terminal.ErrInteractionRequired) {
			return fail(3, err)
		}
		return fail(2, err)
	}
	err = instance.RunManaged(ctx, p, material, f, endpoint)
	if err == nil || ctx.Err() != nil || errors.Is(err, terminal.ErrCanceled) {
		return fail(0, nil)
	}
	var failure *instance.Failure
	if errors.As(err, &failure) {
		return fail(failure.Code, err)
	}
	return fail(5, err)
}
