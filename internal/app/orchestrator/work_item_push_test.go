package orchestrator

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

func TestACompletedWorkItemPushIsRecoveredExactlyOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	earlier, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(WorkItemCompletedPush{WorkID: "item-a", Terminal: "terminal-a",
		Title: "看板項目已完成", Body: "有完成時間", Tag: "work-item-item-a"})
	ids, err := earlier.Tasks.Outbox.RecordIntent(ctx, nil,
		[]ledger.Effect{{Kind: EffectWorkItemCompletedPush, Subject: "item-a", Payload: payload}})
	if err != nil || len(ids) != 1 {
		t.Fatalf("record: %v %v", ids, err)
	}
	_ = earlier.Close()

	later, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer later.Close()
	var got WorkItemCompletedPush
	b := New(Config{
		Ledger: &TaskLedger{
			Store:     store.NewBrokerStore(later),
			Resources: ResourceService{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Outbox: OutboxService{Notifications: &NotificationPortFuncs{OnPush: func(_ context.Context, title, body, terminal, tag string) (int, int, error) {
				got = WorkItemCompletedPush{WorkID: "item-a", Terminal: terminal, Title: title, Body: body, Tag: tag}
				return 1, 0, nil
			}}},
		},
	})
	if n := b.RecoverEffects(ctx); n != 1 {
		t.Fatalf("recovery settled %d, want 1", n)
	}
	if n := b.RecoverEffects(ctx); n != 0 {
		t.Fatalf("second recovery settled %d", n)
	}
	if got.WorkID != "item-a" || got.Terminal != "terminal-a" || got.Title != "看板項目已完成" || got.Body != "有完成時間" {
		t.Fatalf("push: %+v", got)
	}
	effects, _ := later.Tasks.Outbox.Effects(ctx, EffectWorkItemCompletedPush, "item-a")
	if len(effects) != 1 || effects[0].State != ledger.EffectDone || effects[0].Outcome != "pushed" {
		t.Fatalf("effect: %+v", effects)
	}
}

func TestACompletedWorkItemPushRecordsThePushServiceAnswer(t *testing.T) {
	ctx := context.Background()
	payload, _ := json.Marshal(WorkItemCompletedPush{WorkID: "item-a", Title: "done", Body: "title", Tag: "work-item-item-a"})
	e := ledger.Effect{ID: 9, Kind: EffectWorkItemCompletedPush, Subject: "item-a", Payload: payload}
	for _, c := range []struct {
		sent, failed int
		state        string
		outcome      string
	}{
		{0, 0, ledger.EffectDone, "not_subscribed"},
		{0, 1, ledger.EffectFailed, "no push service accepted it"},
		{1, 1, ledger.EffectDone, "pushed"},
	} {
		b := New(Config{
			Ledger: &TaskLedger{
				Outbox: OutboxService{Notifications: &NotificationPortFuncs{OnPush: func(context.Context, string, string, string, string) (int, int, error) {
					return c.sent, c.failed, nil
				}}},
			},
		})
		got := runWorkItemCompletedPush(ctx, b, e)
		if got.State != c.state || got.Outcome != c.outcome || len(got.Events) != 1 ||
			got.Events[0].Kind != "work.item.completed.pushed" {
			t.Fatalf("sent %d failed %d: %+v", c.sent, c.failed, got)
		}
	}
	if got := runWorkItemCompletedPush(ctx, New(Config{}), e); got.State != ledger.EffectFailed {
		t.Fatalf("no push seam: %+v", got)
	}
	if got := runWorkItemCompletedPush(ctx, New(Config{}), ledger.Effect{Payload: []byte(`{}`)}); got.State != ledger.EffectFailed {
		t.Fatalf("empty effect: %+v", got)
	}
}
