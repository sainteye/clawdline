package beatsvc

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// Options configure the beat's current-session reading and daemon fault injection.
type Options struct {
	// Reading attaches source completeness to the live sessions seen in a pass.
	// A nil reading falls back to the host's live sessions.
	Reading func(context.Context) session.Inventory
	// Fault is bound only when CLAWDLINE_NEXT_BEAT_FAULT is set.
	Fault func(pass int64)
}

// Service observes live work, collects results and drives periodic recovery.
type Service struct {
	Options
	tasks        *brokerstate.TaskLedger
	host         *brokerstate.SessionHost
	bots         *botsvc.Service[brokerstate.Record]
	runtime      beatBroker
	dispatch     beatDispatch
	coordination beatCoordination
	maintenance  *Maintenance

	beat          beatState
	observed      observations
	stalls        stallWatch
	heldBriefs    heldWatch
	LingerStarted time.Time
	Lingers       LingerMemory
	todosOwed     atomic.Bool
}

// Maintenance audits task and checkout state and reclaims settled resources.
type Maintenance struct {
	tasks         *brokerstate.TaskLedger
	host          *brokerstate.SessionHost
	runtime       maintenanceBroker
	dispatch      maintenanceDispatch
	beatService   *Service
	LandingDetect landingDetectState
}

func New(tasks *brokerstate.TaskLedger, host *brokerstate.SessionHost, bots *botsvc.Service[brokerstate.Record], beat beatBroker, maintenance maintenanceBroker, opts Options) (*Service, *Maintenance) {
	s := &Service{Options: opts, tasks: tasks, host: host, bots: bots, runtime: beat}
	m := &Maintenance{tasks: tasks, host: host, runtime: maintenance, beatService: s}
	s.maintenance = m
	return s, m
}

func (b *Service) BindDispatch(dispatch beatDispatch, coordination beatCoordination, maintenance maintenanceDispatch) {
	b.dispatch = dispatch
	b.coordination = coordination
	b.maintenance.dispatch = maintenance
}
