package http

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/desktop"
	"github.com/sainteye/clawdline/internal/adapters/doctor"
	"github.com/sainteye/clawdline/internal/adapters/gocache"
	"github.com/sainteye/clawdline/internal/adapters/machineusage"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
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
