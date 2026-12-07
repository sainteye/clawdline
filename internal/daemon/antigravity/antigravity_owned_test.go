package antigravity

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
)

func TestOwnedSessionReportsMissingProfileInsteadOfGenericDisabled(t *testing.T) {
	s := New(config.Config{Dir: t.TempDir()}, nil)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(map[string]any{"executable": exe, "accountDir": filepath.Join(t.TempDir(), "removed-account")})
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "antigravity-acp-pilot.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if stop != nil {
		stop()
	}
	if err == nil {
		t.Fatal("a deleted account directory was advertised as usable")
	}
	for _, row := range s.AvailableAssistants() {
		if row.ID == "antigravity" && row.IntegrationState != contract.StartIntegrationStateMissing {
			t.Fatalf("missing setup became %+v", row)
		}
	}
}

func TestOwnedSessionReplacesOnlyAMissingLegacyExecutable(t *testing.T) {
	s := New(config.Config{Dir: t.TempDir()}, nil)
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe, Version: "1.5.0"}
	}
	cfg, _ := json.Marshal(map[string]any{"executable": filepath.Join(dir, "deleted-evaluation", "agy_acp_server.par"), "accountDir": dir})
	if err := os.WriteFile(filepath.Join(s.cfg.Dir, "antigravity-acp-pilot.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatalf("installed CLI could not replace removed evaluation binary: %v", err)
	}
	defer stop()
	if s.antigravitySessions.Load() == nil {
		t.Fatal("runtime was not restored")
	}
}

func TestLegacyExecutableRecoveryPreservesProfileAndCustomLaunches(t *testing.T) {
	s := New(config.Config{Dir: t.TempDir()}, nil)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe}
	}
	for _, tc := range []struct {
		name    string
		args    []string
		recover bool
	}{
		{"agy_acp_server.par", nil, true}, {"custom-server", nil, false}, {"agy_acp_server.par", []string{"custom"}, false},
	} {
		path := filepath.Join(t.TempDir(), tc.name)
		args := append([]string(nil), tc.args...)
		err := s.resolveOwnedAntigravityExecutable(context.Background(), &path, &args)
		if tc.recover {
			if err != nil || path != exe || !reflect.DeepEqual(args, []string{"acp", "--app-data-dir", "antigravity-acp"}) {
				t.Fatalf("recovery = %q %v %v", path, args, err)
			}
		} else if err == nil {
			t.Fatalf("custom launch %s was replaced", tc.name)
		}
	}
}

func TestOwnedSessionAutoEnablesCompatibleCLIWithoutPilotFile(t *testing.T) {
	s := New(config.Config{Dir: t.TempDir()}, nil)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe, Version: "1.5.16"}
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatalf("auto-enable failed: %v", err)
	}
	if s.antigravitySessions.Load() == nil {
		t.Fatal("compatible CLI did not auto-enable owned runtime")
	}
	settingsPath := filepath.Join(s.cfg.Dir, "antigravity-account", "antigravity-acp", "settings.json")
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("default settings missing: %v", err)
	}
	if string(raw) != defaultAntigravityPersonalSettings {
		t.Fatalf("default settings = %q, want %q", string(raw), defaultAntigravityPersonalSettings)
	}
	// Existing settings must not be overwritten on a later startup.
	custom := `{"useG1Credits":false,"auth":{"type":"oauth-personal"},"toolPermission":"always-proceed"}`
	if err := os.WriteFile(settingsPath, []byte(custom), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureDefaultAntigravityAccountDir(s.cfg.Dir); err != nil {
		t.Fatalf("ensureDefaultAntigravityAccountDir failed: %v", err)
	}
	if after, err := os.ReadFile(settingsPath); err != nil || string(after) != custom {
		t.Fatalf("existing settings overwritten: %q %v", string(after), err)
	}
	found := false
	for _, row := range s.AvailableAssistants() {
		if row.ID != "antigravity" {
			continue
		}
		found = true
		if row.IntegrationState != contract.StartIntegrationStateActive || row.Capabilities == nil || !row.Capabilities.Start {
			t.Fatalf("auto-enabled assistant not active/startable: %+v", row)
		}
	}
	if !found {
		t.Fatal("antigravity missing from availableAssistants")
	}
	stop()
	if s.antigravitySessions.Load() != nil {
		t.Fatal("stop did not clear auto-enabled runtime")
	}
}

func TestOwnedSessionAutoEnablesAfterLateCLIInstall(t *testing.T) {
	s := New(config.Config{Dir: t.TempDir()}, nil)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	installed := false
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		if !installed {
			return antigravity.Installation{InstalledKnown: true, Installed: false, Reason: "provider_cli_missing"}
		}
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe, Version: "1.5.16"}
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatalf("StartAntigravitySessions failed: %v", err)
	}
	defer stop()
	if s.antigravitySessions.Load() != nil {
		t.Fatal("missing CLI enabled runtime")
	}
	installed = true
	var got contract.StartAssistant
	for _, row := range s.AvailableAssistants() {
		if row.ID == "antigravity" {
			got = row
		}
	}
	if s.antigravitySessions.Load() == nil || got.IntegrationState != contract.StartIntegrationStateActive || got.Capabilities == nil || !got.Capabilities.Start {
		t.Fatalf("late CLI install did not auto-enable runtime: %+v", got)
	}
	stop()
	if s.antigravitySessions.Load() != nil {
		t.Fatal("stop did not clean up late-started runtime")
	}
}

func TestOwnedSessionAutoEnableRefusesIncompatibleCLIAndAccountDirFailure(t *testing.T) {
	s := New(config.Config{Dir: t.TempDir()}, nil)
	s.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: false, Reason: "provider_cli_incompatible"}
	}
	stop, err := s.StartAntigravitySessions(context.Background())
	if err != nil {
		t.Fatalf("incompatible CLI returned startup error: %v", err)
	}
	stop()
	if s.antigravitySessions.Load() != nil {
		t.Fatal("incompatible CLI enabled runtime")
	}

	s2 := New(config.Config{Dir: t.TempDir()}, nil)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s2.antigravityInstallation = func(context.Context) antigravity.Installation {
		return antigravity.Installation{InstalledKnown: true, Installed: true, Compatible: true, Path: exe, Version: "1.5.16"}
	}
	// Block creation of the default account directory with a regular file.
	if err := os.WriteFile(filepath.Join(s2.cfg.Dir, "antigravity-account"), []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	stop2, err := s2.StartAntigravitySessions(context.Background())
	if stop2 != nil {
		stop2()
	}
	if err == nil {
		t.Fatal("unwritable default account directory was silently ignored")
	}
	if s2.antigravitySessions.Load() != nil {
		t.Fatal("failed account directory setup still published runtime")
	}
}
