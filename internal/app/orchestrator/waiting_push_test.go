package orchestrator

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestModelCapacityOutboxRechecksItsOwnSwitch(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		calls := 0
		b := New(Config{
			Ledger: &brokerstate.TaskLedger{
				Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: &brokerstate.NotificationPortFuncs{OnPushEnabled: func(key string) bool {
					if key != "push_on_model_capacity" {
						t.Fatalf("checked %q", key)
					}
					return enabled
				}, OnPush: func(context.Context, string, string, string, string) (int, int, error) {
					calls++
					return 1, 0, nil
				}}},
			},
		})
		payload, _ := json.Marshal(outboxsvc.WaitingPush{Key: "A|c|model_capacity", Terminal: "A", Title: "Model at capacity: A", Reason: session.ProviderBlockModelCapacity})
		result := b.Ledger.Outbox.RunWaitingPush(context.Background(), ledger.Effect{Payload: payload})
		if result.State != ledger.EffectDone || (calls == 1) != enabled {
			t.Fatalf("enabled %v: calls %d, result %+v", enabled, calls, result)
		}
	}
}

// A stopped session's push is an outbox row like the capacity push, so the
// same crash has the same answer: the one never begun is sent, with the tap
// landing on the terminal that is waiting; the one begun and unfinished is
// recorded unknown and not sent again. Without the handler registered the
// never-begun push would be finished `failed` and nothing would be sent.
func TestAWaitingPushLeftByADeadDaemonIsSettledExactlyOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	earlier, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	owe := func(terminal string) int64 {
		key := terminal + "|conv"
		payload, _ := json.Marshal(outboxsvc.WaitingPush{Key: key, Terminal: terminal, Title: "等你回答：" + terminal,
			Body: "停在一個問題上 10 分鐘了。", Tag: "waiting-" + terminal})
		ids, err := earlier.Tasks.Outbox.RecordIntent(ctx, []ledger.Event{{Kind: "session.waiting", Subject: key}},
			[]ledger.Effect{{Kind: outboxsvc.EffectWaitingPush, Subject: key, Payload: payload}})
		if err != nil || len(ids) != 1 {
			t.Fatalf("record %s: %v %v", terminal, ids, err)
		}
		return ids[0]
	}
	owe("never-begun")
	begun := owe("begun")
	if _, err := earlier.Tasks.Outbox.StartEffect(ctx, begun); err != nil {
		t.Fatal(err)
	}
	_ = earlier.Close()

	later, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer later.Close()
	type sent struct{ terminal, tag string }
	var pushes []sent
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     newTestStoreRepos(later),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: &brokerstate.NotificationPortFuncs{OnPush: func(_ context.Context, title, body, terminal, tag string) (int, int, error) {
				pushes = append(pushes, sent{terminal, tag})
				return 1, 0, nil
			}}},
		},
	})
	if n := b.RecoverEffects(ctx); n != 2 {
		t.Fatalf("recovery settled %d, want 2", n)
	}
	if n := b.RecoverEffects(ctx); n != 0 {
		t.Fatalf("a second recovery settled %d", n)
	}
	if len(pushes) != 1 || pushes[0] != (sent{"never-begun", "waiting-never-begun"}) {
		t.Fatalf("pushed %v; want the never-begun one, once, opening its terminal", pushes)
	}
	done, _ := later.Tasks.Outbox.Effects(ctx, outboxsvc.EffectWaitingPush, "never-begun|conv")
	unknown, _ := later.Tasks.Outbox.Effects(ctx, outboxsvc.EffectWaitingPush, "begun|conv")
	if len(done) != 1 || done[0].State != ledger.EffectDone || done[0].Outcome != "pushed" {
		t.Fatalf("the never-begun push: %+v", done)
	}
	if len(unknown) != 1 || unknown[0].State != ledger.EffectUnknown {
		t.Fatalf("the begun push: %+v", unknown)
	}
}

// Nobody subscribed is an answer, not a failure: it is finished and not
// retried, and a push service that refused is a failure with its reason.
func TestAWaitingPushSaysWhatThePushServicesAnswered(t *testing.T) {
	ctx := context.Background()
	payload, _ := json.Marshal(outboxsvc.WaitingPush{Key: "A|c", Terminal: "A", Title: "等你回答：A", Body: "…", Tag: "waiting-A"})
	e := ledger.Effect{ID: 7, Kind: outboxsvc.EffectWaitingPush, Subject: "A|c", Payload: payload}
	for _, c := range []struct {
		sent, failed int
		state        string
		outcome      string
	}{
		{0, 0, ledger.EffectDone, "not_subscribed"},
		{0, 2, ledger.EffectFailed, "no push service accepted it"},
		{1, 1, ledger.EffectDone, "pushed"},
	} {
		b := New(Config{
			Ledger: &brokerstate.TaskLedger{
				Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: &brokerstate.NotificationPortFuncs{OnPush: func(context.Context, string, string, string, string) (int, int, error) {
					return c.sent, c.failed, nil
				}}},
			},
		})
		got := b.Ledger.Outbox.RunWaitingPush(ctx, e)
		if got.State != c.state || got.Outcome != c.outcome || len(got.Events) != 1 ||
			got.Events[0].Kind != "session.waiting.pushed" {
			t.Fatalf("sent %d failed %d: %+v", c.sent, c.failed, got)
		}
	}
	if got := New(Config{}).Ledger.Outbox.RunWaitingPush(ctx, e); got.State != ledger.EffectFailed {
		t.Fatalf("a daemon that cannot push: %+v", got)
	}
	if got := New(Config{}).Ledger.Outbox.RunWaitingPush(ctx, ledger.Effect{Payload: []byte(`{}`)}); got.State != ledger.EffectFailed {
		t.Fatalf("an effect with no stop: %+v", got)
	}
}

func TestCustomWaitingPushWorksWhenStandardWaitingIsOff(t *testing.T) {
	sent := 0
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: &brokerstate.NotificationPortFuncs{OnPushEnabled: func(string) bool { return false }, OnPush: func(_ context.Context, _, _, terminal, _ string) (int, int, error) {
				if terminal != "session-a" {
					t.Fatalf("opened %q", terminal)
				}
				sent++
				return 1, 0, nil
			}}},
		},
	})
	effect := func(custom bool) ledger.Effect {
		body, _ := json.Marshal(outboxsvc.WaitingPush{Key: "session-a|conv", Terminal: "session-a", Title: "Waiting", Custom: custom})
		return ledger.Effect{Payload: body}
	}
	if got := b.Ledger.Outbox.RunWaitingPush(context.Background(), effect(false)); got.Outcome != "disabled_by_user" {
		t.Fatalf("standard: %+v", got)
	}
	if got := b.Ledger.Outbox.RunWaitingPush(context.Background(), effect(true)); got.Outcome != "pushed" || sent != 1 {
		t.Fatalf("custom: %+v, sent=%d", got, sent)
	}
}
