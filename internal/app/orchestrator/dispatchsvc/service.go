package dispatchsvc

import (
	"context"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/ports"
)

// LaunchOptions describe the machine's child admission and launch policy.
type LaunchOptions struct {
	// SquadActorRequired makes agent dispatch prove the bound launch and root
	// conversation. Isolated broker tests can run the legacy protocol.
	SquadActorRequired bool
	Squad              brokerstate.SquadPort
	// AssistantQuotas returns the evidence frozen into the dispatched task.
	AssistantQuotas      func(time.Time) ([]brokerstate.AssistantQuotaSnapshot, error)
	TerminalCapabilities func(context.Context) ports.Capabilities
	Executable           string
	Lanes                *lane.Lanes
	Port                 int
	MaxChildren          int
	ModelAdmission
	ScreenReadEvery time.Duration
	NewID           func() string
}

// Service admits and dispatches work, then owns the lifecycle of its launch.
type Service struct {
	LaunchOptions
	tasks        *brokerstate.TaskLedger
	host         *brokerstate.SessionHost
	bots         *botsvc.Service[brokerstate.Record]
	runtime      dispatchBroker
	coordination *Coordination
	beatService  dispatchBeat
	maintenance  dispatchMaintenance

	admission  chan struct{}
	mu         sync.Mutex
	dispatches []time.Time
}

func (b *Service) acquireAdmission(ctx context.Context) (func(), error) {
	select {
	case b.admission <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	leave := func() { <-b.admission }
	if err := ctx.Err(); err != nil {
		leave()
		return nil, err
	}
	return leave, nil
}

// CoordinationOptions are local overrides for the registered lease and wait ceilings.
type CoordinationOptions struct {
	LeaseLine int
	OpenWaits int
}

// Coordination owns leases, wait delivery, handoffs and verification gates.
type Coordination struct {
	CoordinationOptions
	tasks       *brokerstate.TaskLedger
	host        *brokerstate.SessionHost
	bots        *botsvc.Service[brokerstate.Record]
	runtime     coordinationBroker
	dispatch    *Service
	maintenance coordinationMaintenance
	// One daemon serializes gate admission before it spends an artifact slot.
	gateMu sync.Mutex
}

func New(tasks *brokerstate.TaskLedger, host *brokerstate.SessionHost, bots *botsvc.Service[brokerstate.Record], launch LaunchOptions, options CoordinationOptions, runtime dispatchBroker, coordination coordinationBroker, beat dispatchBeat, maintenance dispatchMaintenance, leaseLiveness coordinationMaintenance) (*Service, *Coordination) {
	s := &Service{LaunchOptions: launch, tasks: tasks, host: host, bots: bots, runtime: runtime, beatService: beat, maintenance: maintenance, admission: make(chan struct{}, 1)}
	c := &Coordination{CoordinationOptions: options, tasks: tasks, host: host, bots: bots, runtime: coordination, dispatch: s, maintenance: leaseLiveness}
	s.coordination = c
	return s, c
}
