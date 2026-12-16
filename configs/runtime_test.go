package configs

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunOptionsPrecedence(t *testing.T) {
	p, err := ParseProfile([]byte(validProfile), t.TempDir())
	if err != nil || p.Resources != "full" || p.Debug || p.Diagnostics != (Diagnostics{}) {
		t.Fatalf("unexpected defaults: %v", err)
	}
	for _, invalid := range []string{"resources: partial", "resources: ''", "diagnostics: {auth: 'false'}", "diagnostics: {values: true}"} {
		if _, err := ParseProfile([]byte(validProfile+invalid), t.TempDir()); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	p, err = ParseProfile([]byte(validProfile+"resources: none\ndebug: true\ndiagnostics: {auth: true, resource_values: true}\n"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var options RunOverrides
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	options.Register(flags)
	if err := flags.Parse([]string{"--auth-debug=false", "--resource-debug", "--resources", "summary", "--resource-debug-values=false"}); err != nil {
		t.Fatal(err)
	}
	if err := options.Validate(); err != nil {
		t.Fatal(err)
	}
	options.Apply(&p)
	if p.Resources != "summary" || !p.Debug || p.Diagnostics != (Diagnostics{Resource: true}) {
		t.Fatal("omitted flags must inherit profile values and explicit false must override true")
	}
}

func TestManagedSettingsPreserveProfileAndDetectChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "customer.yaml")
	source := validProfile + "# keep me\nauth:\n  username: alice\n  secret_file: secrets/login\ndebug: true # temporary\n"
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	p, revision, err := ReadManagedSettings(path, "customer-a")
	if err != nil {
		t.Fatal(err)
	}
	p.Resources, p.Debug, p.Diagnostics.Auth = "none", false, true
	if err := SaveManagedSettings(path, p.ID, revision, p.RunSettings()); err != nil {
		t.Fatal(err)
	}
	got, err := LoadManagedProfile(path)
	if err != nil || got.Resources != "none" || got.Debug || !got.Diagnostics.Auth {
		t.Fatalf("settings were not persisted: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"# keep me", "# temporary", "secret_file: secrets/login", "VPN.Example.:0443"} {
		if !strings.Contains(string(data), text) {
			t.Errorf("lost %q", text)
		}
	}
	if err := SaveManagedSettings(path, p.ID, revision, p.RunSettings()); err == nil {
		t.Fatal("stale edit succeeded")
	}
}
