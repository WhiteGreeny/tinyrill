package management

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mythologyli/zju-connect/client/authchallenge"
	"github.com/mythologyli/zju-connect/configs"
	"github.com/mythologyli/zju-connect/internal/hostnet"
	"github.com/mythologyli/zju-connect/internal/securefile"
	"github.com/mythologyli/zju-connect/internal/state"
	"github.com/mythologyli/zju-connect/internal/terminal"
)

const Help = `Background management:
  tinyrill                                (open the management page)
  tinyrill manager start|stop|status|serve|ui [--manager-dir PATH]
  tinyrill manager import --config customer.yaml [--auto-connect]
  tinyrill manager config-check [--manager-dir PATH]
  tinyrill connection add --config customer.yaml [--group default] [--auto-connect]
  tinyrill connection list
  tinyrill connection start|stop|restart --id ID|all
    start and restart accept [--resources full|summary|none] [--debug]
      [--auth-debug] [--resource-debug] [--resource-debug-values]
    Use =false to disable a profile switch for this run.
  tinyrill connection auth|remove --id ID
  tinyrill connection auto-connect --id ID --enabled true|false
  tinyrill tun start|stop|status|recover
  tinyrill tun put --file tun.yaml
  tinyrill tun install|uninstall          (Windows service)
  tinyrill group list
  tinyrill group put --file group.yaml
  tinyrill group start|stop|remove --id ID
  tinyrill logs [--connection ID] [--group ID] [--follow]
  tinyrill tray start|run                 (Windows)
  tinyrill autostart enable|disable|status

All management commands accept --manager-dir PATH. Customer profiles keep
their existing identity, secret references and state directories.
`

func RunCLI(ctx context.Context, args []string, out, diagnostic io.Writer, version, commit string) (int, bool) {
	if len(args) == 0 {
		args = []string{"manager", "ui"}
	}
	command := args[0]
	switch command {
	case "manager", "tun", "connection", "group", "logs", "tray", "autostart", "internal-worker":
	default:
		return 0, false
	}
	fail := func(err error) (int, bool) { fmt.Fprintln(diagnostic, safeError(err)); return 2, true }
	remaining := args[1:]
	action := ""
	if command != "logs" && command != "internal-worker" {
		if len(remaining) == 0 || remaining[0] == "help" || remaining[0] == "--help" {
			fmt.Fprint(out, Help)
			return 0, true
		}
		action, remaining = remaining[0], remaining[1:]
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dirFlag := flags.String("manager-dir", "", "manager state directory")
	path := flags.String("config", "", "customer configuration")
	file := flags.String("file", "", "group configuration")
	id := flags.String("id", "", "connection or group id")
	group := flags.String("group", "", "group id")
	connection := flags.String("connection", "", "connection log filter")
	autoConnect := flags.Bool("auto-connect", false, "connect when the manager starts")
	enabled := flags.String("enabled", "", "true or false")
	follow := flags.Bool("follow", false, "follow log records")
	var overrides configs.RunOverrides
	if command == "connection" && (action == "start" || action == "restart") {
		overrides.Register(flags)
	}
	if err := flags.Parse(remaining); err != nil || flags.NArg() != 0 {
		return fail(errors.New("invalid management arguments; use tinyrill manager help"))
	}
	if err := overrides.Validate(); err != nil {
		return fail(err)
	}
	if command == "internal-worker" {
		if *path == "" {
			return fail(errors.New("internal worker requires --config"))
		}
		return RunWorker(ctx, *path, os.Stdin, out, diagnostic, version, commit), true
	}
	dir := *dirFlag
	var err error
	if dir == "" {
		dir, err = DefaultDirectory()
	}
	if err == nil {
		dir, err = filepath.Abs(dir)
	}
	if err != nil {
		return fail(err)
	}
	if command == "manager" && action == "ui" {
		if err := openManagerPage(ctx, dir); err != nil {
			return fail(err)
		}
		return 0, true
	}
	if command == "manager" && action == "serve" {
		if err := Serve(ctx, dir); err != nil {
			return fail(err)
		}
		return 0, true
	}
	if command == "autostart" {
		result, err := AutoStart(ctx, dir, action)
		if err != nil {
			return fail(err)
		}
		_ = json.NewEncoder(out).Encode(result)
		return 0, true
	}
	if command == "manager" && action == "config-check" {
		config, err := configs.LoadManager(filepath.Join(dir, "manager.yaml"))
		if err == nil {
			err = validateProfiles(config)
		}
		if err != nil {
			return fail(err)
		}
		_ = json.NewEncoder(out).Encode(map[string]bool{"valid": true})
		return 0, true
	}
	if command == "tray" {
		if action == "start" {
			if err := StartTray(ctx, dir); err != nil {
				return fail(err)
			}
			return 0, true
		}
		if action == "run" {
			if err := RunTray(ctx, dir); err != nil {
				return fail(err)
			}
			return 0, true
		}
		return fail(errors.New("tray expects start or run"))
	}
	if command == "tun" && (action == "status" || action == "recover" || action == "install" || action == "uninstall") {
		// A stale endpoint file after a crash cannot prove a manager is alive.
		lock, lockErr := state.Acquire(dir)
		if lockErr == nil {
			defer lock.Close()
			view := TUNView{State: "stopped"}
			switch action {
			case "recover":
				if err := hostnet.Recovered(); err != nil {
					return fail(err)
				}
				view.Recovery = "adapter released"
			case "status", "uninstall":
				cfg, loadErr := configs.LoadManager(filepath.Join(dir, "manager.yaml"))
				if errors.Is(loadErr, os.ErrNotExist) {
					cfg = configs.DefaultManager()
				} else if loadErr != nil {
					return fail(loadErr)
				}
				view.Config = cfg.TUN
				view.Defaults = make(map[string]string)
				for _, g := range cfg.Groups {
					if cfg.TUN.Uses(g.ID) {
						view.Defaults[g.ID] = g.Default
					}
				}
				if action == "uninstall" && cfg.TUN.Enabled {
					return fail(errors.New("disable tun.enabled before removing the Windows service"))
				}
			}
			if action == "install" || action == "uninstall" {
				if err := hostnet.ChangeService(action); err != nil {
					return fail(err)
				}
			}
			view.Service = hostnet.ServiceStatus()
			_ = json.NewEncoder(out).Encode(view)
			return 0, true
		}
		if !errors.Is(lockErr, state.ErrLocked) {
			return fail(lockErr)
		}
	}
	var client *Client
	if command == "tun" && action == "start" || command == "manager" && (action == "start" || action == "import") || command == "connection" && action == "add" {
		client, err = EnsureRunning(ctx, dir)
	} else {
		client, err = Connect(dir)
	}
	if err != nil {
		return fail(err)
	}
	defer client.Close()
	if command == "tun" {
		var view TUNView
		switch action {
		case "status":
			err = client.Call(ctx, http.MethodGet, "/api/tun", nil, &view)
		case "put", "start", "stop", "recover", "install", "uninstall":
			req := tunRequest{Action: action}
			if action == "put" {
				if *file == "" {
					return fail(errors.New("--file is required"))
				}
				data, readErr := securefile.ReadLimited(*file, configs.MaxConfigBytes)
				if readErr != nil {
					return fail(readErr)
				}
				req.Action, req.Config = "save", &configs.TUN{}
				if err = configs.DecodeStrict(data, req.Config); err != nil {
					return fail(err)
				}
			}
			err = client.Call(ctx, http.MethodPost, "/api/tun", req, &view)
		default:
			return fail(errors.New("tun expects start, stop, status, recover, put, install or uninstall"))
		}
		if err != nil {
			return fail(err)
		}
		_ = json.NewEncoder(out).Encode(view)
		return 0, true
	}
	printSnapshot := func() (int, bool) {
		snapshot, err := client.Snapshot(ctx)
		if err != nil {
			return fail(err)
		}
		if command == "connection" {
			_ = json.NewEncoder(out).Encode(snapshot.Connections)
		} else if command == "group" {
			_ = json.NewEncoder(out).Encode(snapshot.Groups)
		} else {
			_ = json.NewEncoder(out).Encode(snapshot)
		}
		return 0, true
	}
	if command == "logs" {
		if err := followLogs(ctx, client, *connection, *group, *follow, out); err != nil {
			return fail(err)
		}
		return 0, true
	}
	if command == "manager" {
		switch action {
		case "start", "status":
			return printSnapshot()
		case "stop":
			if err := client.Call(ctx, http.MethodPost, "/api/stop", struct{}{}, nil); err != nil {
				return fail(err)
			}
			fmt.Fprintln(out, "Background manager is stopping.")
			return 0, true
		case "import":
		default:
			return fail(errors.New("unknown manager action"))
		}
	}
	if command == "manager" && action == "import" || command == "connection" && action == "add" {
		if *path == "" {
			return fail(errors.New("--config is required"))
		}
		absolute, err := filepath.Abs(*path)
		if err != nil {
			return fail(err)
		}
		var result any
		if err := client.Call(ctx, http.MethodPost, "/api/connections", AddConnection{Config: absolute, Group: *group, Migrate: action == "import", AutoConnect: *autoConnect}, &result); err != nil {
			return fail(err)
		}
		_ = json.NewEncoder(out).Encode(result)
		return 0, true
	}
	if action == "list" {
		return printSnapshot()
	}
	if command == "group" && action == "put" {
		if *file == "" {
			return fail(errors.New("--file is required"))
		}
		data, err := securefile.ReadLimited(*file, configs.MaxConfigBytes)
		if err != nil {
			return fail(err)
		}
		var group configs.Group
		if err := configs.DecodeStrict(data, &group); err != nil {
			return fail(err)
		}
		if err := client.Call(ctx, http.MethodPost, "/api/groups", group, nil); err != nil {
			return fail(err)
		}
		return printSnapshot()
	}
	if *id == "" {
		return fail(errors.New("--id is required"))
	}
	if command == "connection" && action == "auth" {
		if err := authenticate(ctx, client, dir, *id, diagnostic); err != nil {
			return fail(err)
		}
		return 0, true
	}
	request := map[string]any{"id": *id, "action": action}
	if overrides != (configs.RunOverrides{}) {
		request["overrides"] = overrides
	}
	if action == "auto-connect" {
		if *enabled != "true" && *enabled != "false" {
			return fail(errors.New("--enabled must be true or false"))
		}
		request["auto_connect"] = *enabled == "true"
	}
	endpoint := "/api/connection-action"
	if command == "group" {
		endpoint = "/api/group-action"
	}
	if err := client.Call(ctx, http.MethodPost, endpoint, request, nil); err != nil {
		return fail(err)
	}
	return printSnapshot()
}

func authenticate(ctx context.Context, client *Client, dir, id string, diagnostic io.Writer) error {
	if !configs.ValidID(id) {
		return errors.New("invalid connection id")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	for {
		var challenge *authchallenge.Challenge
		if err := client.Call(ctx, http.MethodGet, "/api/auth?id="+url.QueryEscape(id), nil, &challenge); err != nil {
			return err
		}
		if challenge != nil {
			requestCtx, stop := context.WithDeadline(ctx, challenge.Meta.Expires)
			reply := authReply{Response: authchallenge.Response{Meta: challenge.Meta}}
			var err error
			if challenge.Kind == "secret" {
				fmt.Fprintf(diagnostic, "[%s / session %d]\n", id, challenge.Meta.Generation)
				reply.Response.Value, err = terminal.ReadLine(requestCtx, diagnostic, challenge.Message, true)
			} else {
				handler := authchallenge.NewCLIHandler(authchallenge.CLIOptions{Output: diagnostic, CaptchaFile: filepath.Join(dir, "captcha-"+id+".png")})
				reply.Response, err = handler.Respond(requestCtx, *challenge)
				if errors.Is(err, authchallenge.ErrRefreshCaptcha) {
					reply.Response.Meta = challenge.Meta
					reply.Refresh = true
					err = nil
				}
			}
			stop()
			if err != nil {
				return err
			}
			if err := client.Call(ctx, http.MethodPost, "/api/auth", reply, nil); err != nil {
				return err
			}
		}
		snapshot, err := client.Snapshot(ctx)
		if err != nil {
			return err
		}
		found := false
		for _, c := range snapshot.Connections {
			if c.Config.ID != id {
				continue
			}
			found = true
			if c.Status.State == "ready" {
				fmt.Fprintln(diagnostic, "Connection is ready.")
				return nil
			}
			if c.Status.State == "failed" || c.Status.State == "stopped" || c.Status.State == "waiting_auth" && c.Status.PID == 0 {
				return fmt.Errorf("connection %s is %s: %s; start or restart it to authenticate", id, c.Status.State, c.Error)
			}
		}
		if !found {
			return errors.New("connection does not exist")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func followLogs(ctx context.Context, client *Client, connection, group string, follow bool, out io.Writer) error {
	var sequence uint64
	for {
		query := url.Values{"after": {strconv.FormatUint(sequence, 10)}, "connection": {connection}, "group": {group}}
		var records []LogRecord
		if err := client.Call(ctx, http.MethodGet, "/api/logs?"+query.Encode(), nil, &records); err != nil {
			return err
		}
		for _, record := range records {
			if err := json.NewEncoder(out).Encode(record); err != nil {
				return err
			}
			sequence = record.Sequence
		}
		if !follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}
