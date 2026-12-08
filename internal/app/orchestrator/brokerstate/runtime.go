package brokerstate

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// TaskLedger owns task records, their transaction boundaries and the resources
// named by those records.
type TaskLedger struct {
	Store     BrokerStorePort
	Resources resourcesvc.Service
	Outbox    outboxsvc.Service[Record]
	Dir       string
	Clock     func() time.Time
	runtime   ledgerBroker
}

// BindDelivery connects the post-commit work projection and effect runner.
func (b *TaskLedger) BindDelivery(runtime ledgerBroker) {
	b.runtime = runtime
}

// SessionHost is the machine's live session and terminal boundary.
type SessionHost struct {
	Live          func(context.Context) []session.Session
	Sessions      SessionObserverPort
	TerminalIO    TerminalPort
	OwnedChildren OwnedChildPort
	Settings      SettingsPolicyPort
	Processes     ProcessPort
	Launcher      ports.Launcher
	Launch        LaunchPort
	Language      string
}
