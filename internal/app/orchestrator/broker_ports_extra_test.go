package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestExtraPortsFailClosedAndDefaults(t *testing.T) {
	ctx := context.Background()

	var sq SquadPortFuncs
	if sq.SupportsAutoDispatch() || sq.SupportsAutoAssignable() || sq.SupportsResolveSnapshot() {
		t.Fatal("empty SquadPortFuncs reported supported ops")
	}
	if _, err := sq.AutoDispatchEnabled(ctx); !errors.Is(err, errSquadPortUnavailable) {
		t.Fatalf("AutoDispatchEnabled err = %v", err)
	}
	if _, err := sq.AutoAssignable(ctx, "p", "/repo"); !errors.Is(err, errSquadPortUnavailable) {
		t.Fatalf("AutoAssignable err = %v", err)
	}
	if _, err := sq.ResolveSnapshot(ctx, "p", "/repo"); !errors.Is(err, errSquadPortUnavailable) {
		t.Fatalf("ResolveSnapshot err = %v", err)
	}

	var notif NotificationPortFuncs
	if notif.SupportsPush() || notif.SupportsPushEnabled() || notif.SupportsBotPermission() {
		t.Fatal("empty NotificationPortFuncs reported supported ops")
	}
	if !notif.NotifyEnabled() {
		t.Fatal("empty NotificationPortFuncs.NotifyEnabled = false, want true")
	}
	if _, ok := notif.BotReplyLanguage(); ok {
		t.Fatal("empty BotReplyLanguage reported configured")
	}
	if _, _, err := notif.Send(ctx, "t", "b", "", "tag", PushDestination{}); !errors.Is(err, errNotificationPortUnavailable) {
		t.Fatalf("empty Send err = %v", err)
	}

	var obs SessionObserverPortFuncs
	if obs.SupportsAbsentOwnedRoot() || obs.SupportsNoticeRead() {
		t.Fatal("empty SessionObserverPortFuncs reported supported ops")
	}
	if obs.WorkSessionTail(session.Session{}) != "" || obs.MessageSourceLabel(session.Session{}) != "" {
		t.Fatal("empty SessionObserverPortFuncs returned non-empty string")
	}
	if obs.MatchRootWorkProcess(RootAssignment{}, session.Session{}) {
		t.Fatal("empty MatchRootWorkProcess = true")
	}
	if _, err := obs.NoticeRead(ctx, session.Session{}, "n1"); !errors.Is(err, errSessionObserverUnavailable) {
		t.Fatalf("empty NoticeRead err = %v", err)
	}

	var set SettingsPolicyPortFuncs
	if set.Terminal() != projects.TerminalAuto || set.SupportsPolicy() || !set.ClaudeSetsLanguage() {
		t.Fatal("empty SettingsPolicyPortFuncs defaults mismatch")
	}
	if _, ok := set.ChildLinger(); ok {
		t.Fatal("empty ChildLinger reported configured")
	}
	if set.ProductLanguage() != "en" || !set.BotWorkContinuationEnabled() {
		t.Fatal("empty SettingsPolicyPortFuncs language/continuation mismatch")
	}
	if perm, err := set.DispatchPermission(); err != nil || perm != "full" {
		t.Fatalf("empty DispatchPermission = (%q, %v)", perm, err)
	}

	var proc ProcessPortFuncs
	if proc.SupportsStart() || proc.SupportsCWDs() || proc.SupportsUses() || proc.SupportsStopGroup() {
		t.Fatal("empty ProcessPortFuncs reported supported ops")
	}
	if !proc.Start(1).IsZero() {
		t.Fatal("empty ProcessPortFuncs.Start non-zero")
	}
	if _, err := proc.CWDs(ctx); !errors.Is(err, errProcessPortUnavailable) {
		t.Fatalf("empty CWDs err = %v", err)
	}
	if err := proc.StopGroup(1, time.Millisecond); !errors.Is(err, errProcessPortUnavailable) {
		t.Fatalf("empty StopGroup err = %v", err)
	}
}

func TestBrokerNotificationDefaultsAndBotPermissionAttachmentRace(t *testing.T) {
	b := &Broker{}
	if !b.notifyEnabled() || !b.pushEnabled("push_on_waiting", true) || b.pushEnabled("smart_notifications", false) {
		t.Fatal("nil notification port fallback semantics mismatch")
	}
	if b.canCheckBotPermission() {
		t.Fatal("nil broker unexpectedly has bot permission reader")
	}

	// Concurrent AttachBotPermission + botPermission must be race-free and keep first attached reader.
	var wg sync.WaitGroup
	firstOffer := pa.PermissionOffer{ID: "perm-1", State: pa.PermissionPending}
	secondOffer := pa.PermissionOffer{ID: "perm-2", State: pa.PermissionPending}
	b.AttachBotPermission(func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
		return firstOffer, nil
	})
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			b.AttachBotPermission(func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
				return secondOffer, nil
			})
		}()
		go func() {
			defer wg.Done()
			got, err := b.botPermission(context.Background(), pa.BotKey{BotID: "b"}, "p")
			if err != nil || got.ID != firstOffer.ID {
				t.Errorf("unexpected attached offer: %+v err=%v", got, err)
			}
		}()
	}
	wg.Wait()

	// Explicit NotificationPort BotPermission takes precedence over late-attached reader.
	b.Notifications = NotificationPortFuncs{
		OnBotPermission: func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
			return secondOffer, nil
		},
	}
	got, err := b.botPermission(context.Background(), pa.BotKey{BotID: "b"}, "p")
	if err != nil || got.ID != secondOffer.ID {
		t.Fatalf("explicit NotificationPort BotPermission did not take precedence: %+v err=%v", got, err)
	}
}

type fakeOutboxStore struct {
	effects      []store.Effect
	perTask      int
	perHour      int
	recordedTask string
}

func (f *fakeOutboxStore) Effects(context.Context, string, string) ([]store.Effect, error) {
	return f.effects, nil
}
func (f *fakeOutboxStore) StartEffect(_ context.Context, id int64) (store.Effect, error) {
	return store.Effect{ID: id}, nil
}
func (f *fakeOutboxStore) FinishEffect(context.Context, int64, string, string, []store.Event, *store.ReceiptAnswer) error {
	return nil
}
func (f *fakeOutboxStore) NotificationCounts(context.Context, string) (int, int, error) {
	return f.perTask, f.perHour, nil
}
func (f *fakeOutboxStore) RecordNotification(_ context.Context, taskID, _, _ string) (int, int, error) {
	f.recordedTask = taskID
	f.perTask++
	f.perHour++
	return f.perTask, f.perHour, nil
}

func TestOutboxStorePortWorksWithoutSQLite(t *testing.T) {
	ctx := context.Background()
	fake := &fakeOutboxStore{
		effects: []store.Effect{{ID: 1, Kind: EffectBotDecisionPush, Outcome: "pushed"}},
	}
	var gotDest PushDestination
	b := &Broker{
		OutboxStore: fake,
		Notifications: NotificationPortFuncs{
			OnSend: func(_ context.Context, _, _, _, _ string, dest PushDestination) (int, int, error) {
				gotDest = dest
				return 1, 0, nil
			},
		},
	}

	// MachineNotifyBot records via OutboxStorePort without touching SQLite.
	res, err := b.MachineNotifyBot(ctx, "Notice", "Ready", "bot-1", "conv-1")
	if err != nil || res.Sent != 1 || fake.perHour != 1 {
		t.Fatalf("MachineNotifyBot = (%+v, %v), perHour=%d", res, err, fake.perHour)
	}
	if gotDest.Bot != "bot-1" || gotDest.Conversation != "conv-1" || gotDest.Quiet {
		t.Fatalf("unexpected Bot notify destination: %+v", gotDest)
	}

	// runBotDecisionRetract queries prior pushes via OutboxStorePort and sends a quiet Bot push.
	payload, _ := json.Marshal(botDecisionPush{
		Bot: "bot-1", Conversation: "conv-1", Permission: "perm-1", Tag: "tag-1", Name: "Helper",
	})
	out := runBotDecisionRetract(ctx, b, store.Effect{ID: 2, Subject: "bot-1", Payload: payload})
	if out.state != store.EffectDone || out.outcome != "retracted" || !gotDest.Quiet {
		t.Fatalf("runBotDecisionRetract = %+v, dest=%+v", out, gotDest)
	}
}
