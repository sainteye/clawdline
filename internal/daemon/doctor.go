package daemon

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/doctor"
	"github.com/sainteye/clawdline/internal/adapters/providerquota"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// DoctorAdapter adapts internal/adapters/doctor to httptransport.DoctorPort.
type DoctorAdapter struct {
	dir      string
	once     sync.Once
	recorder *doctor.Recorder
}

func NewDoctorAdapter(dir string) *DoctorAdapter {
	return &DoctorAdapter{dir: dir}
}

func (a *DoctorAdapter) history() *doctor.Recorder {
	a.once.Do(func() {
		a.recorder = doctor.New(a.dir)
	})
	return a.recorder
}

func (a *DoctorAdapter) RecordQuota(snapshot any) {
	if s, ok := snapshot.(providerquota.Snapshot); ok {
		a.history().Record(s)
	}
}

func (a *DoctorAdapter) Reading(bytes bool) capacity.Reading {
	return a.history().Reading(bytes)
}

func (a *DoctorAdapter) BuildReport(ctx context.Context, version string, snapshot any, botShell ports.BotShellState) ([]byte, error) {
	qs, _ := snapshot.(providerquota.Snapshot)
	report := doctor.Build(ctx, version, qs, a.history())
	report.ObserveBotShell(botShell)
	b, err := json.Marshal(report)
	if err != nil || len(b) > doctor.ReportBytesLimit {
		return nil, httptransport.ErrDoctorReportTooLarge
	}
	return b, nil
}
