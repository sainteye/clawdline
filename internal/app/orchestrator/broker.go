package orchestrator

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
)

type TaskLedger = brokerstate.TaskLedger
type SessionHost = brokerstate.SessionHost
type LaunchOptions = dispatchsvc.LaunchOptions
type CoordinationOptions = dispatchsvc.CoordinationOptions
type BeatOptions = beatsvc.Options
type DispatchService = dispatchsvc.Service
type BeatService = beatsvc.Service

// Config supplies the collaborators used by a broker on one machine.
type Config struct {
	Ledger       *TaskLedger
	Host         SessionHost
	Dispatch     LaunchOptions
	Coordination CoordinationOptions
	Beat         BeatOptions
	Bots         *BotService
}

// Broker coordinates task admission, observation and delivery on one machine.
type Broker struct {
	*TaskLedger
	*SessionHost
	*DispatchService
	*dispatchsvc.Coordination
	*BeatService
	*beatsvc.Maintenance
	Bots *BotService
}

func New(cfg Config) *Broker {
	if cfg.Ledger == nil {
		cfg.Ledger = &TaskLedger{}
	}
	if cfg.Bots == nil {
		cfg.Bots = &BotService{}
	}
	b := &Broker{TaskLedger: cfg.Ledger, SessionHost: &cfg.Host, Bots: cfg.Bots}
	b.TaskLedger.BindDelivery(b)
	b.BeatService, b.Maintenance = beatsvc.New(b.TaskLedger, b.SessionHost, b, b, cfg.Beat)
	b.DispatchService, b.Coordination = dispatchsvc.New(b.TaskLedger, b.SessionHost, b.Bots, cfg.Dispatch, cfg.Coordination, b, b, b.BeatService, b.Maintenance, b.Maintenance)
	b.BeatService.BindDispatch(b.DispatchService, b.Coordination, b.DispatchService)
	return b
}
