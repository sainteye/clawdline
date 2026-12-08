package beatsvc

import (
	"context"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/task"
)

type beatDispatch interface {
	NoteChildConversation(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record) brokerstate.Record
	Settle(ctx context.Context, id string, state model.State, why string, result *task.Result) (brokerstate.Record, error)
	SettleGuarded(ctx context.Context, id string, state model.State, why string, result *task.Result, before func(*brokerstate.Record) error, effects ...ledger.Effect) (brokerstate.Record, []int64, error)
	SettleResult(ctx context.Context, id string, state model.State, why string, result *task.Result, effects ...ledger.Effect) (brokerstate.Record, []int64, error)
	TendCallback(ctx context.Context, r brokerstate.Record) bool
	TendDialog(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, p *brokerstate.Pulse) bool
}
