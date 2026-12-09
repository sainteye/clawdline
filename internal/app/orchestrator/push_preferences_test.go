package orchestrator

import (
	"context"
	"encoding/json"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"testing"
)

func TestDisabledEventPreferencesDoNotCallThePushService(t *testing.T) {
	called := 0
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: &brokerstate.NotificationPortFuncs{
				OnPushEnabled: func(string) bool { return false },
				OnPush: func(context.Context, string, string, string, string) (int, int, error) {
					called++
					return 1, 0, nil
				},
			}},
		},
	})
	rows := []struct {
		name string
		kind string
		body any
		run  func(context.Context, *Broker, ledger.Effect) effectResult
	}{
		{"waiting", outboxsvc.EffectWaitingPush, outboxsvc.WaitingPush{Key: "stop", Title: "answer", Body: "question"}, func(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
			return b.Ledger.Outbox.RunWaitingPush(ctx, e)
		}},
		{"board done", outboxsvc.EffectWorkItemCompletedPush, outboxsvc.WorkItemCompletedPush{WorkID: "item", Title: "done", Body: "finished"}, func(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
			return b.Ledger.Outbox.RunWorkItemCompletedPush(ctx, e)
		}},
		{"capacity", outboxsvc.EffectCapacityPush, outboxsvc.CapacityPush{Name: "queue", Title: "full", Body: "limit"}, func(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
			return b.Ledger.Outbox.RunCapacityPush(ctx, e)
		}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			payload, err := json.Marshal(row.body)
			if err != nil {
				t.Fatal(err)
			}
			e := ledger.Effect{Kind: row.kind, Payload: payload}
			if row.kind == outboxsvc.EffectWorkItemCompletedPush {
				e.Subject = "item"
			}
			if got := row.run(context.Background(), b, e); got.State != ledger.EffectDone || got.Outcome != "disabled_by_user" {
				t.Fatalf("disabled event = %+v", got)
			}
		})
	}
	if called != 0 {
		t.Fatalf("push service called %d times", called)
	}
}
