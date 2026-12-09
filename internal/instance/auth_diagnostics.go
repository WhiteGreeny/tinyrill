package instance

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/mythologyli/zju-connect/internal/authdiag"
	"github.com/mythologyli/zju-connect/internal/securefile"
	"github.com/mythologyli/zju-connect/internal/terminal"
	"github.com/mythologyli/zju-connect/log"
)

const maxAuthEvents = 64
const maxOpenVPNEvents = 128

type authDiagnosticReport struct {
	SchemaVersion int              `json:"schema_version"`
	Protocol      string           `json:"protocol"`
	Version       string           `json:"version"`
	Commit        string           `json:"commit"`
	StartedAt     time.Time        `json:"started_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
	ValuePolicy   string           `json:"value_policy"`
	State         string           `json:"state"`
	Reason        string           `json:"reason,omitempty"`
	DroppedEvents uint64           `json:"dropped_events"`
	Events        []authdiag.Event `json:"events"`
}

// Run calls this only after acquiring the per-customer state lock. A new run
// replaces the old report; within a run a bounded tail also covers session checks.
func (f *CLIFrontend) AuthDiagnostics(generation uint64) authdiag.Observer {
	if !f.DebugAuth {
		return nil
	}
	f.authMu.Lock()
	if f.authReport == nil {
		f.authReport = &authDiagnosticReport{SchemaVersion: 1, Protocol: f.Profile.Protocol, Version: f.Version, Commit: f.Commit, StartedAt: time.Now().UTC(), ValuePolicy: "allowlisted_metadata_only", State: "starting", Events: []authdiag.Event{}}
		f.saveAuthDiagnostic()
	}
	f.authMu.Unlock()
	return func(event authdiag.Event) {
		f.authMu.Lock()
		defer f.authMu.Unlock()
		event.Generation = generation
		limit := maxAuthEvents
		if f.Profile.Protocol == "openvpn" {
			limit = maxOpenVPNEvents
		}
		if len(f.authReport.Events) == limit {
			copy(f.authReport.Events, f.authReport.Events[1:])
			f.authReport.Events = f.authReport.Events[:limit-1]
			f.authReport.DroppedEvents++
		}
		f.authReport.Events = append(f.authReport.Events, event)
		if event.OpenVPN != nil && f.Diagnostic != nil {
			fmt.Fprintln(f.Diagnostic, terminal.SafeText(openVPNDiagnosticLine(event)))
		}
		f.saveAuthDiagnostic()
	}
}

func openVPNDiagnosticLine(event authdiag.Event) string {
	d := event.OpenVPN
	var line strings.Builder
	fmt.Fprintf(&line, "%s [OpenVPN] generation=%d stage=%s event=%s elapsed_ms=%d stage_elapsed_ms=%d message=%q",
		event.At.Format(time.RFC3339Nano), event.Generation, d.Stage, event.Outcome, d.ElapsedMS, d.StageElapsedMS, d.Message)
	if d.SetupRemainingMS != nil {
		fmt.Fprintf(&line, " setup_remaining_ms=%d", *d.SetupRemainingMS)
	}
	fmt.Fprintf(&line, " network=%q remote=%q local=%q sent_packets=%d received_packets=%d sent_bytes=%d received_bytes=%d hard_reset_retries=%d",
		d.Network, d.Remote, d.Local, d.Traffic.SentPackets, d.Traffic.ReceivedPackets, d.Traffic.SentBytes, d.Traffic.ReceivedBytes, d.Traffic.HardResetRetries)
	if p := d.Packet; p != nil {
		fmt.Fprintf(&line, " direction=%s opcode=%s key_id=%d bytes=%d count=%d", p.Direction, p.Opcode, p.KeyID, p.Bytes, p.Count)
	}
	// These values are already selected metadata. JSON quoting also keeps
	// addresses and typed error messages on a single terminal line.
	if d.Configuration != nil {
		data, _ := json.Marshal(d.Configuration)
		fmt.Fprintf(&line, " configuration=%s", data)
	}
	if d.Tunnel != nil {
		data, _ := json.Marshal(d.Tunnel)
		fmt.Fprintf(&line, " tunnel=%s", data)
	}
	if d.TLS != nil {
		data, _ := json.Marshal(d.TLS)
		fmt.Fprintf(&line, " tls=%s", data)
	}
	if d.Failure != nil {
		data, _ := json.Marshal(d.Failure)
		fmt.Fprintf(&line, " failure=%s", data)
	}
	if d.TransportFailure != nil && event.Outcome != "packet" {
		data, _ := json.Marshal(d.TransportFailure)
		fmt.Fprintf(&line, " first_transport_failure=%s", data)
	}
	return line.String()
}

// Caller holds authMu. Only sanitized reports enter this writer; write errors
// never include response data and cannot change the authentication result.
func (f *CLIFrontend) saveAuthDiagnostic() {
	f.authReport.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(f.authReport, "", "  ")
	path := filepath.Join(f.Profile.Session.StateDir, "auth-debug.json")
	if err == nil {
		err = securefile.Write(path, append(data, '\n'))
	}
	if err != nil {
		if !f.authWriteFailed {
			log.Println("Unable to save authentication diagnostic; VPN setup will continue")
		}
		f.authWriteFailed = true
		return
	}
	f.authWriteFailed = false
	if !f.authNotice && f.Diagnostic != nil {
		fmt.Fprintf(f.Diagnostic, "Authentication diagnostic saved (limited metadata; review before sharing): %s\n", terminal.SafeText(path))
		f.authNotice = true
	}
}
