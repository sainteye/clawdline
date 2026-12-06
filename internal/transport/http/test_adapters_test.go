package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/codegraph"
	"github.com/sainteye/clawdline/internal/adapters/desktop"
	"github.com/sainteye/clawdline/internal/adapters/doctor"
	"github.com/sainteye/clawdline/internal/adapters/gocache"
	"github.com/sainteye/clawdline/internal/adapters/machineusage"
	"github.com/sainteye/clawdline/internal/adapters/opsdocs"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/adapters/skillfile"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func testDesktopCapabilities(ctx context.Context, pasteboardAvailable bool) ports.Capabilities {
	return desktop.New(pasteboardAvailable).Capabilities(ctx)
}

func testTreeBytes(ctx context.Context, dir string, maxFiles int64) (int64, bool, error) {
	return gocache.TreeBytes(ctx, dir, maxFiles)
}

type testDoctorAdapter struct {
	dir      string
	once     sync.Once
	recorder *doctor.Recorder
}

func testDoctorPort(dir string) DoctorPort {
	return &testDoctorAdapter{dir: dir}
}

func (a *testDoctorAdapter) history() *doctor.Recorder {
	a.once.Do(func() { a.recorder = doctor.New(a.dir) })
	return a.recorder
}

func (a *testDoctorAdapter) RecordQuota(snapshot any) {
	if s, ok := snapshot.(providerquota.Snapshot); ok {
		a.history().Record(s)
	}
}

func (a *testDoctorAdapter) Reading(bytes bool) capacity.Reading {
	return a.history().Reading(bytes)
}

func (a *testDoctorAdapter) BuildReport(ctx context.Context, version string, snapshot any, botShell ports.BotShellState) ([]byte, error) {
	qs, _ := snapshot.(providerquota.Snapshot)
	report := doctor.Build(ctx, version, qs, a.history())
	report.ObserveBotShell(botShell)
	b, err := json.Marshal(report)
	if err != nil || len(b) > doctor.ReportBytesLimit {
		return nil, ErrDoctorReportTooLarge
	}
	return b, nil
}

type testMachineUsageAdapter struct {
	once    sync.Once
	sampler *machineusage.Sampler
}

func testMachineUsagePort() MachineUsagePort { return &testMachineUsageAdapter{} }

func (a *testMachineUsageAdapter) Sample(ctx context.Context, roots []MachineUsageRoot) (contract.MachineUsage, error) {
	a.once.Do(func() { a.sampler = machineusage.NewSampler() })
	byKey := make(map[string]MachineUsageRoot, len(roots))
	in := make([]machineusage.Root, 0, len(roots))
	for _, r := range roots {
		byKey[r.Key] = r
		in = append(in, machineusage.Root{Key: r.Key, PID: r.PID})
	}
	u, err := a.sampler.Usage(ctx, in)
	if errors.Is(err, machineusage.ErrUnsupported) {
		return contract.MachineUsage{}, ErrMachineUsageUnsupported
	}
	if err != nil {
		return contract.MachineUsage{}, err
	}
	round1 := func(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }
	out := contract.MachineUsage{
		At: u.At.Unix(), IntervalMs: u.Interval.Milliseconds(), Cores: int64(u.Cores),
		CpuPercent: round1(u.CPUPercent), Load: []float64{u.Load[0], u.Load[1], u.Load[2]},
		MemoryTotalBytes: u.MemTotal, MemoryUsedBytes: u.MemUsed, MemoryAvailableBytes: u.MemAvail,
		SwapTotalBytes: u.SwapTotal, SwapUsedBytes: u.SwapUsed,
		Groups: []contract.MachineUsageGroup{}, Others: []contract.MachineUsageOther{},
	}
	for _, g := range u.Groups {
		r, ok := byKey[g.Key]
		if !ok {
			continue
		}
		var row contract.MachineUsageGroup
		if r.IsDaemon {
			row = contract.MachineUsageGroup{Kind: contract.MachineUsageGroupKindDaemon}
		} else {
			row = contract.MachineUsageGroup{
				Kind: contract.MachineUsageGroupKindSession,
				ID:   r.ID, Label: r.Label, Assistant: r.Assistant, TTY: r.TTY,
			}
		}
		row.PID, row.Processes = int64(g.PID), int64(g.Processes)
		row.CpuPercent, row.RssBytes, row.SwapBytes = round1(g.CPUPercent), g.RSS, g.Swap
		out.Groups = append(out.Groups, row)
	}
	for _, o := range u.Others {
		out.Others = append(out.Others, contract.MachineUsageOther{
			Name: o.Comm, Processes: int64(o.Processes),
			CpuPercent: round1(o.CPUPercent), RssBytes: o.RSS,
		})
	}
	return out, nil
}

type testCodeGraphAdapter struct{ b *codegraph.Builder }

func testCodeGraphPort(b *codegraph.Builder) CodeGraphPort { return &testCodeGraphAdapter{b: b} }

func testCodeGraphFactory(stateDir string) func(enabled func() bool) CodeGraphPort {
	return func(enabled func() bool) CodeGraphPort {
		return &testCodeGraphAdapter{b: codegraph.NewBuilder(filepath.Join(stateDir, "integrations", "codegraph"), enabled, nil)}
	}
}

func (a *testCodeGraphAdapter) BuildBodyBytesLimit() int64          { return codegraph.BuildBodyBytesLimit }
func (a *testCodeGraphAdapter) QueryBodyBytesLimit() int64          { return codegraph.QueryBodyBytesLimit }
func (a *testCodeGraphAdapter) QueryBytesLimit() int                { return codegraph.QueryBytesLimit }
func (a *testCodeGraphAdapter) Start(root, key string) (any, error) { return a.b.Start(root, key) }
func (a *testCodeGraphAdapter) View(ctx context.Context, r string) (any, error) {
	return a.b.View(ctx, r)
}
func (a *testCodeGraphAdapter) Query(ctx context.Context, d, q string) (any, error) {
	return a.b.Query(ctx, d, q)
}
func (a *testCodeGraphAdapter) ServiceCount() int64             { return a.b.ServiceCount() }
func (a *testCodeGraphAdapter) Counts() (int64, int64)          { return a.b.Counts() }
func (a *testCodeGraphAdapter) Close(ctx context.Context) error { return a.b.Close(ctx) }
func (a *testCodeGraphAdapter) ErrorCode(err error) (string, bool) {
	var typed codegraph.BuildError
	if errors.As(err, &typed) {
		return string(typed), true
	}
	return "", false
}

type testOpsDocsAdapter struct{ p *opsdocs.Prober }

func testOpsDocsFactory() func(token func(context.Context) string) OpsDocsPort {
	return func(token func(context.Context) string) OpsDocsPort {
		return &testOpsDocsAdapter{p: &opsdocs.Prober{
			Client: &http.Client{Timeout: opsdocs.GitHubProbeMillisecondsLimit * time.Millisecond},
			Token:  token,
		}}
	}
}

func (a *testOpsDocsAdapter) Setup(ctx context.Context, key string) contract.OpsSetup {
	return opsdocs.Setup(ctx, key)
}
func (a *testOpsDocsAdapter) Probe(ctx context.Context, key string, setup *contract.OpsSetup) {
	a.p.Probe(ctx, key, setup)
}
func (a *testOpsDocsAdapter) SetExcluded(ctx context.Context, key string, exclude bool) error {
	return opsdocs.SetExcluded(ctx, key, exclude)
}
func (a *testOpsDocsAdapter) IsNoRepository(err error) bool { return err == opsdocs.ErrNoRepository }
func (a *testOpsDocsAdapter) Cached() int                   { return a.p.Cached() }

type testSkillInstallAdapter struct{ paths func() skillfile.Paths }

func testSkillInstallPort(paths func() skillfile.Paths) SkillInstallPort {
	return &testSkillInstallAdapter{paths: paths}
}

func (a *testSkillInstallAdapter) targets() ([]skillfile.Paths, error) {
	if a.paths != nil {
		return skillfile.Targets(a.paths()), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return skillfile.Targets(skillfile.Paths{Home: home}), nil
}

func (a *testSkillInstallAdapter) ReadTargets(stub []byte) ([]contract.SkillTarget, error) {
	targets, err := a.targets()
	if err != nil {
		return nil, err
	}
	out := make([]contract.SkillTarget, 0, len(targets))
	for _, p := range targets {
		out = append(out, testReadSkillTarget(p, stub))
	}
	return out, nil
}

func (a *testSkillInstallAdapter) InstallTargets(stub []byte, now time.Time, replace bool) ([]contract.SkillTarget, error) {
	targets, err := a.targets()
	if err != nil {
		return nil, err
	}
	out := make([]contract.SkillTarget, 0, len(targets))
	for _, p := range targets {
		before := testReadSkillTarget(p, stub)
		outcome := "skipped"
		backupPath := ""
		shouldInstall := before.State == string(skillfile.StateMissing) || before.State == string(skillfile.StateStale)
		if replace && (before.State == string(skillfile.StateChanged) || before.State == string(skillfile.StateOther)) {
			shouldInstall = true
		}
		if shouldInstall {
			var (
				done skillfile.Installation
				err  error
			)
			if replace {
				done, err = skillfile.InstallReplace(p, stub, now)
			} else {
				done, err = skillfile.Install(p, stub, now)
			}
			switch {
			case err == nil:
				outcome = string(done.Outcome)
				backupPath = done.BackupPath
			case errors.Is(err, skillfile.ErrChanged):
				outcome = "skipped"
			default:
				outcome = "failed"
			}
		}
		after := testReadSkillTarget(p, stub)
		after.Outcome = outcome
		after.BackupPath = backupPath
		out = append(out, after)
	}
	return out, nil
}

func testReadSkillTarget(p skillfile.Paths, stub []byte) contract.SkillTarget {
	assistant, path := "claude", skillfile.StubPath(p.Home)
	if p.Target == skillfile.TargetAgents {
		assistant, path = "codex", skillfile.AgentsStubPath(p.Home)
	}
	out := contract.SkillTarget{Assistant: assistant, Path: path, State: "unreadable"}
	if state, err := skillfile.Status(p, stub); err == nil {
		out.State = string(state)
	}
	return out
}
