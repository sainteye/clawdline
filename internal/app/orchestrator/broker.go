package orchestrator

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
)

type dispatchService = dispatchsvc.Service
type beatService = beatsvc.Service

// Config supplies the collaborators used by a broker on one machine.
type Config struct {
	Ledger       *brokerstate.TaskLedger
	Host         brokerstate.SessionHost
	Dispatch     dispatchsvc.LaunchOptions
	Coordination dispatchsvc.CoordinationOptions
	Beat         beatsvc.Options
	Bots         *botsvc.Service[brokerstate.Record]
}

// Broker coordinates task admission, observation and delivery on one machine.
type Broker struct {
	*brokerstate.TaskLedger
	*brokerstate.SessionHost
	*dispatchService
	*dispatchsvc.Coordination
	*beatService
	*beatsvc.Maintenance
	Bots *botsvc.Service[brokerstate.Record]
}

func New(cfg Config) *Broker {
	if cfg.Ledger == nil {
		cfg.Ledger = &brokerstate.TaskLedger{}
	}
	if cfg.Bots == nil {
		cfg.Bots = &botsvc.Service[brokerstate.Record]{}
	}
	b := &Broker{TaskLedger: cfg.Ledger, SessionHost: &cfg.Host, Bots: cfg.Bots}
	b.TaskLedger.BindDelivery(b)
	b.beatService, b.Maintenance = beatsvc.New(b.TaskLedger, b.SessionHost, b.Bots, b, b, cfg.Beat)
	b.dispatchService, b.Coordination = dispatchsvc.New(b.TaskLedger, b.SessionHost, b.Bots, cfg.Dispatch, cfg.Coordination, b, b, b.beatService, b.Maintenance, b.Maintenance)
	b.beatService.BindDispatch(b.dispatchService, b.Coordination, b.dispatchService)
	return b
}
