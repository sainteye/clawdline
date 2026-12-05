package daemon

import (
	"context"
	"errors"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/machineusage"
	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// MachineUsageAdapter adapts internal/adapters/machineusage to httptransport.MachineUsagePort.
type MachineUsageAdapter struct {
	once    sync.Once
	sampler *machineusage.Sampler
}

func NewMachineUsageAdapter() *MachineUsageAdapter {
	return &MachineUsageAdapter{}
}

func (a *MachineUsageAdapter) Sample(ctx context.Context, roots []httptransport.MachineUsageRoot) (contract.MachineUsage, error) {
	a.once.Do(func() {
		a.sampler = machineusage.NewSampler()
	})
	byKey := make(map[string]httptransport.MachineUsageRoot, len(roots))
	in := make([]machineusage.Root, 0, len(roots))
	for _, r := range roots {
		byKey[r.Key] = r
		in = append(in, machineusage.Root{Key: r.Key, PID: r.PID})
	}
	u, err := a.sampler.Usage(ctx, in)
	if errors.Is(err, machineusage.ErrUnsupported) {
		return contract.MachineUsage{}, httptransport.ErrMachineUsageUnsupported
	}
	if err != nil {
		return contract.MachineUsage{}, err
	}
	return machineUsageWire(u, func(key string) (contract.MachineUsageGroup, bool) {
		r, ok := byKey[key]
		if !ok {
			return contract.MachineUsageGroup{}, false
		}
		if r.IsDaemon {
			return contract.MachineUsageGroup{Kind: contract.MachineUsageGroupKindDaemon}, true
		}
		return contract.MachineUsageGroup{
			Kind:      contract.MachineUsageGroupKindSession,
			ID:        r.ID,
			Label:     r.Label,
			Assistant: r.Assistant,
			TTY:       r.TTY,
		}, true
	}), nil
}

func machineUsageWire(u machineusage.Usage, named func(string) (contract.MachineUsageGroup, bool)) contract.MachineUsage {
	out := contract.MachineUsage{
		At: u.At.Unix(), IntervalMs: u.Interval.Milliseconds(), Cores: int64(u.Cores),
		CpuPercent: round1(u.CPUPercent), Load: []float64{u.Load[0], u.Load[1], u.Load[2]},
		MemoryTotalBytes: u.MemTotal, MemoryUsedBytes: u.MemUsed, MemoryAvailableBytes: u.MemAvail,
		SwapTotalBytes: u.SwapTotal, SwapUsedBytes: u.SwapUsed,
		Groups: []contract.MachineUsageGroup{}, Others: []contract.MachineUsageOther{},
	}
	if p := u.Pressure; p != nil {
		out.Pressure = &contract.MachinePressure{
			CpuSome: p.CPUSome, MemorySome: p.MemorySome,
			MemoryFull: p.MemoryFull, IoSome: p.IOSome,
		}
	}
	for _, g := range u.Groups {
		row, ok := named(g.Key)
		if !ok {
			continue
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
	return out
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }
