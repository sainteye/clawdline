package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/codegraph"
	"github.com/sainteye/clawdline/internal/adapters/jiraissues"
	"github.com/sainteye/clawdline/internal/adapters/machineusage"
	"github.com/sainteye/clawdline/internal/adapters/opsdocs"
	"github.com/sainteye/clawdline/internal/adapters/projectassistantacp"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/adapters/skillfile"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"github.com/sainteye/clawdline/skills"
)

func TestMachineUsageWireProjectionAndUnsupportedText(t *testing.T) {
	if httptransport.ErrMachineUsageUnsupported.Error() != machineusage.ErrUnsupported.Error() {
		t.Fatalf("unsupported wording drifted: %q vs %q", httptransport.ErrMachineUsageUnsupported.Error(), machineusage.ErrUnsupported.Error())
	}
	now := time.Unix(1700000000, 0)
	u := machineusage.Usage{
		At:         now,
		Interval:   250 * time.Millisecond,
		Cores:      8,
		CPUPercent: 12.34,
		Load:       [3]float64{1.1, 2.2, 3.3},
		MemTotal:   16 << 30,
		MemUsed:    8 << 30,
		MemAvail:   8 << 30,
		Pressure:   &machineusage.Pressure{CPUSome: 1.5, MemorySome: 2.5, MemoryFull: 0.5, IOSome: 3.5},
		Groups: []machineusage.Group{
			{Key: "daemon", PID: 100, Processes: 2, CPUPercent: 1.26, RSS: 4096, Swap: 128},
			{Key: "session:%1", PID: 200, Processes: 3, CPUPercent: 5.54, RSS: 8192, Swap: 256},
			{Key: "unmatched", PID: 300},
		},
		Others: []machineusage.Other{{Comm: "git", Processes: 1, CPUPercent: 0.46, RSS: 1024}},
	}
	got := machineUsageWire(u, func(key string) (contract.MachineUsageGroup, bool) {
		switch key {
		case "daemon":
			return contract.MachineUsageGroup{Kind: contract.MachineUsageGroupKindDaemon}, true
		case "session:%1":
			return contract.MachineUsageGroup{Kind: contract.MachineUsageGroupKindSession, ID: "%1", Label: "demo", Assistant: "codex"}, true
		default:
			return contract.MachineUsageGroup{}, false
		}
	})
	if got.Cores != 8 || got.CpuPercent != 12.3 || got.Pressure == nil || got.Pressure.CpuSome != 1.5 {
		t.Fatalf("unexpected header: %+v", got)
	}
	if len(got.Groups) != 2 || got.Groups[0].Kind != contract.MachineUsageGroupKindDaemon || got.Groups[1].ID != "%1" || got.Groups[1].CpuPercent != 5.5 {
		t.Fatalf("unexpected groups: %+v", got.Groups)
	}
	if len(got.Others) != 1 || got.Others[0].Name != "git" || got.Others[0].CpuPercent != 0.5 {
		t.Fatalf("unexpected others: %+v", got.Others)
	}
}

func TestJiraAdapterStatusErrorClassificationAndTracker(t *testing.T) {
	dir := t.TempDir()
	adapter := NewJiraAdapter(dir)
	if st := adapter.Status(); st.State != "disconnected" {
		t.Fatalf("initial status: %+v", st)
	}
	if _, ok := adapter.ConnectedSite(); ok {
		t.Fatal("expected disconnected site")
	}
	if adapter.Tracker() == nil {
		t.Fatal("expected non-nil Tracker")
	}
	cases := []struct {
		err  error
		want httptransport.JiraErrorKind
	}{
		{errJiraCredentialUnwritable, httptransport.JiraErrorCredentialUnwritable},
		{jiraissues.ErrNotConnected, httptransport.JiraErrorNotConnected},
		{jiraissues.ErrUnauthorized, httptransport.JiraErrorUnauthorized},
		{jiraissues.ErrRateLimited, httptransport.JiraErrorRateLimited},
		{jiraissues.ErrTargetNotFound, httptransport.JiraErrorTargetNotFound},
		{errors.New("boom"), httptransport.JiraErrorUnreachable},
	}
	for _, tc := range cases {
		if got := adapter.ClassifyError(tc.err); got != tc.want {
			t.Fatalf("ClassifyError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
	// Disconnect removes saved credential cleanly.
	if err := adapter.store().Save(jiraissues.Credential{
		Site: "https://team.atlassian.net", Email: "alice@example.com", Token: "tok", Account: "Alice",
	}); err != nil {
		t.Fatal(err)
	}
	if site, ok := adapter.ConnectedSite(); !ok || site != "https://team.atlassian.net" {
		t.Fatalf("ConnectedSite = %q %v", site, ok)
	}
	if st := adapter.Status(); st.State != "connected" || st.Account != "Alice" {
		t.Fatalf("connected status: %+v", st)
	}
	if err := adapter.Disconnect(); err != nil {
		t.Fatalf("Disconnect: %v", err)
	}
	if st := adapter.Status(); st.State != "disconnected" {
		t.Fatalf("post-disconnect status: %+v", st)
	}
}

func TestSkillInstallAdapterLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	stateDir := filepath.Join(home, "state")
	adapter := NewSkillInstallAdapter(stateDir)
	stub := skills.Stub()

	before, err := adapter.ReadTargets(stub)
	if err != nil || len(before) == 0 {
		t.Fatalf("ReadTargets: %v %+v", err, before)
	}
	for _, tgt := range before {
		if tgt.State != string(skillfile.StateMissing) {
			t.Fatalf("expected missing before install, got %+v", tgt)
		}
	}

	first, err := adapter.InstallTargets(stub, time.Now(), false)
	if err != nil {
		t.Fatalf("first InstallTargets: %v", err)
	}
	for _, tgt := range first {
		if tgt.Outcome != "installed" || tgt.State != string(skillfile.StateCurrent) {
			t.Fatalf("expected installed/current, got %+v", tgt)
		}
	}

	second, err := adapter.InstallTargets(stub, time.Now(), false)
	if err != nil {
		t.Fatalf("second InstallTargets: %v", err)
	}
	for _, tgt := range second {
		if tgt.Outcome != "skipped" || tgt.State != string(skillfile.StateCurrent) {
			t.Fatalf("expected skipped/current, got %+v", tgt)
		}
	}

	// Custom user-edited skill file must be skipped by default, and backed up
	// and replaced when replace is explicitly requested.
	customPath := skillfile.StubPath(home)
	if err := os.WriteFile(customPath, []byte("custom user content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	third, err := adapter.InstallTargets(stub, time.Now(), false)
	if err != nil {
		t.Fatalf("third InstallTargets: %v", err)
	}
	for _, tgt := range third {
		if tgt.Assistant == "claude" && (tgt.Outcome != "skipped" || tgt.State != string(skillfile.StateChanged)) {
			t.Fatalf("custom claude skill should be skipped/changed, got %+v", tgt)
		}
	}
	fourth, err := adapter.InstallTargets(stub, time.Now(), true)
	if err != nil {
		t.Fatalf("fourth InstallTargets(replace): %v", err)
	}
	for _, tgt := range fourth {
		if tgt.Assistant == "claude" {
			if tgt.Outcome != "updated" || tgt.State != string(skillfile.StateCurrent) || tgt.BackupPath == "" {
				t.Fatalf("expected updated/current with backup, got %+v", tgt)
			}
			if got, err := os.ReadFile(tgt.BackupPath); err != nil || string(got) != "custom user content\n" {
				t.Fatalf("backup = %q %v", got, err)
			}
		}
	}
}

func TestDoctorCodeGraphAndOpsDocsAdapters(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()

	// DoctorAdapter
	doc := NewDoctorAdapter(dir)
	doc.RecordQuota(providerquota.Snapshot{})
	if r := doc.Reading(false); !r.Known {
		t.Fatalf("doctor reading not known: %+v", r)
	}
	if b, err := doc.BuildReport(context.Background(), "v-test", providerquota.Snapshot{}, ports.BotShellState("")); err != nil || len(b) == 0 {
		t.Fatalf("BuildReport: %v %d", err, len(b))
	}

	// CodeGraphAdapter
	cg := NewCodeGraphFactory(dir)(func() bool { return true })
	t.Cleanup(func() { _ = cg.Close(context.Background()) })
	if cg.BuildBodyBytesLimit() != codegraph.BuildBodyBytesLimit || cg.QueryBodyBytesLimit() != codegraph.QueryBodyBytesLimit || cg.QueryBytesLimit() != codegraph.QueryBytesLimit {
		t.Fatal("codegraph limits mismatch")
	}
	if code, ok := cg.ErrorCode(codegraph.BuildError("busy")); !ok || code != "busy" {
		t.Fatalf("ErrorCode: %q %v", code, ok)
	}
	if _, err := cg.View(context.Background(), t.TempDir()); err != nil {
		t.Fatalf("View: %v", err)
	}

	// OpsDocsAdapter
	ops := NewOpsDocsFactory()(func(context.Context) string { return "" })
	nonRepo := t.TempDir()
	setup := ops.Setup(context.Background(), nonRepo)
	if setup.Git == contract.OpsGitStateRepo {
		t.Fatalf("unexpected repo state for temp dir: %+v", setup)
	}
	if err := ops.SetExcluded(context.Background(), nonRepo, true); !ops.IsNoRepository(err) {
		t.Fatalf("expected ErrNoRepository, got %v (opsdocs.ErrNoRepository=%v)", err, opsdocs.ErrNoRepository)
	}
	if ops.Cached() != 0 {
		t.Fatalf("expected 0 cached probes, got %d", ops.Cached())
	}
}

func TestBotACPAdapter(t *testing.T) {
	acp := newBotACPAdapter()
	rep := acp.SweepOrphanRuntimeDirs(t.TempDir(), time.Now())
	if rep.Removed != 0 {
		t.Fatalf("unexpected removed count on empty state dir: %+v", rep)
	}
	if n := acp.SourceTCPReaders(); n < 0 {
		t.Fatalf("SourceTCPReaders returned negative count: %d", n)
	}
	if acp.LocalRules() == nil {
		t.Fatal("LocalRules returned nil")
	}
	if acp.InstalledProviderWithProfiles(t.TempDir(), nil, nil) == nil {
		t.Fatal("InstalledProviderWithProfiles returned nil")
	}
	var gotBot, gotTool, gotCode, gotField string
	unregister := acp.RegisterToolRefusalObserver(func(botID, tool, code, field string) {
		gotBot, gotTool, gotCode, gotField = botID, tool, code, field
	})
	defer unregister()
	projectassistantacp.NotifyToolRefusalForTest("bot-acp", "read_file", "pa_scope_denied", "scope")
	if gotBot != "bot-acp" || gotTool != "read_file" || gotCode != "pa_scope_denied" || gotField != "scope" {
		t.Fatalf("tool refusal observer mismatch: got (%q,%q,%q,%q)", gotBot, gotTool, gotCode, gotField)
	}
}
