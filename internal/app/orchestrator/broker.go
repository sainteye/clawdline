package orchestrator

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
)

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
	ForgetClosedBrowserSession func(string)
	Ledger                     *brokerstate.TaskLedger
	Host                       *brokerstate.SessionHost
	Dispatch                   *dispatchsvc.Service
	Coordination               *dispatchsvc.Coordination
	Beat                       *beatsvc.Service
	Maintenance                *beatsvc.Maintenance
	Bots                       *botsvc.Service[brokerstate.Record]
}

func New(cfg Config) *Broker {
	if cfg.Ledger == nil {
		cfg.Ledger = &brokerstate.TaskLedger{}
	}
	if cfg.Bots == nil {
		cfg.Bots = &botsvc.Service[brokerstate.Record]{}
	}
	b := &Broker{Ledger: cfg.Ledger, Host: &cfg.Host, Bots: cfg.Bots}
	b.Ledger.BindDelivery(b)
	b.Beat, b.Maintenance = beatsvc.New(b.Ledger, b.Host, b.Bots, b, b, cfg.Beat)
	b.Dispatch, b.Coordination = dispatchsvc.New(b.Ledger, b.Host, b.Bots, cfg.Dispatch, cfg.Coordination, b, b, b.Beat, b.Maintenance, b.Maintenance)
	b.Beat.BindDispatch(b.Dispatch, b.Coordination, b.Dispatch)
	return b
}
