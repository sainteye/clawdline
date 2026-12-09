package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/app/taskresources"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestPartialBrokerRefusesUnavailablePorts(t *testing.T) {
	ctx := t.Context()
	var b Broker
	id := machineID('c', 0)
	r := brokerstate.Record{ID: id, State: model.StateQueued}
	for _, ledger := range []*brokerstate.TaskLedger{b.Ledger, {}} {
		_, _, readErr := ledger.Record(ctx, id)
		_, createErr := ledger.Create(ctx, r, "")
		saveErr := ledger.Save(ctx, r, "", "task.queued")
		_, mutateErr := ledger.Mutate(ctx, id, "task.changed", func(*brokerstate.Record) error { return nil })
		_, liveErr := ledger.LiveTasks(ctx)
		for op, err := range map[string]error{"read": readErr, "create": createErr, "save": saveErr, "mutate": mutateErr, "live": liveErr} {
			if refusalCode(err) != "orchestrator_store_unavailable" {
				t.Errorf("%s without a store returned %v", op, err)
			}
		}
	}
	if _, err := b.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id}); refusalCode(err) != "orchestrator_store_unavailable" {
		t.Fatalf("dispatch on the zero-value broker returned %v", err)
	}
	if _, err := b.Dispatch.StartCallback(ctx, dispatchsvc.CallbackRequest{TaskID: id}); refusalCode(err) != "orchestrator_store_unavailable" {
		t.Fatalf("callback on the zero-value broker returned %v", err)
	}
	if _, err := New(Config{}).Maintenance.ReadInventory(ctx, "/", nil); refusalCode(err) != "bad_request" {
		t.Fatalf("inventory without Git returned %v", err)
	}
	if err := b.ResourceService().Close(); err != nil {
		t.Fatal(err)
	}
	for _, resources := range []*resourcesvc.Service{nil, {}, {Managed: &taskresources.Service{}}} {
		if err := resources.Close(); err != nil {
			t.Fatal(err)
		}
	}

	m := newBrokerMachine(t)
	m.broker.Ledger.Resources.Git = nil
	writeBrief(t, m.broker, id, m.project, nil)
	got, err := m.broker.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: w1Secret})
	m.must(err)
	if got.Record.State != model.StateSpawning || got.Record.Repository != "" {
		t.Fatalf("shared checkout dispatch without Git returned %+v", got.Record)
	}
	isolated := machineID('c', 1)
	writeBrief(t, m.broker, isolated, m.project, map[string]any{"isolation": brokerstate.IsolationWorktree})
	_, err = m.broker.Dispatch.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: isolated, Secret: w1Secret})
	m.code(err, "bad_task")
	_, _, err = m.broker.Dispatch.PlanGateWorktree(ctx, brokerstate.Record{ProjectDir: m.project, RecordOwnership: brokerstate.RecordOwnership{Gate: &brokerstate.GateOrigin{}}})
	m.code(err, "gate_repository_mismatch")

	if brokerstate.CallbackSupported {
		callbackCtx := context.WithValue(ctx, machineRelayFault{}, opBeforeStart)
		out, err := m.broker.Dispatch.StartCallback(callbackCtx, dispatchsvc.CallbackRequest{
			TaskID: machineID('d', 0), Title: "Run without Git", Argv: []string{"true"}, Dir: m.project,
			Root: model.RootRef{SessionID: rootConversation, Assistant: "claude"},
		})
		m.must(err)
		if out.Record.State != model.StateBriefed || out.Record.Repository != "" {
			t.Fatalf("callback without Git returned %+v", out.Record)
		}
	}

	// A standalone ledger can still durably record the effect of a Bot task
	// settlement without a live publisher or effect runner.
	standalone := brokerstate.TaskLedger{Store: m.broker.Ledger.Store}
	r.ID = machineID('c', 2)
	r.AssistantOwner = &model.AssistantOwner{}
	m.must(standalone.Save(ctx, r, "", "task.queued"))
	_, err = standalone.Mutate(ctx, r.ID, "task.success", func(current *brokerstate.Record) error {
		current.State = model.StateSuccess
		return nil
	})
	m.must(err)
	effects, err := standalone.Store.Outbox.Effects(ctx, botsvc.EffectAssistantWorkCompleted, r.ID)
	m.must(err)
	if len(effects) != 1 || effects[0].State != ledger.EffectPending {
		t.Fatalf("want one durable pending completion effect, got %+v", effects)
	}
}

func TestResourceServiceReadsReplacementStore(t *testing.T) {
	b, ctx := newTestBroker(t)
	s := b.ResourceService()
	id := machineID('c', 0)
	if row, ok := s.ArtifactsExpired(ctx, id); ok {
		t.Fatalf("empty store reported an artifact removal: %+v", row)
	}
	other, _ := newTestBroker(t)
	if _, err := other.Ledger.Store.Handovers.MarkReclaim(ctx, ledger.Reclaim{
		Task: id, Subject: resourcesvc.ReclaimTaskArtifacts, Outcome: resourcesvc.ReclaimRemoved, Reason: resourcesvc.WhyArtifactRetention, LastAt: time.Now(),
	}, nil); err != nil {
		t.Fatal(err)
	}
	b.Ledger.Store = other.Ledger.Store
	if row, ok := s.ArtifactsExpired(ctx, id); !ok || row.Task != id {
		t.Fatalf("replacement store's artifact removal was not read: %+v", row)
	}
}

func TestExtraPortsFailClosedAndDefaults(t *testing.T) {
	ctx := context.Background()

	var sq brokerstate.SquadPortFuncs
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

	var notif brokerstate.NotificationPortFuncs
	if notif.SupportsPush() || notif.SupportsPushEnabled() || notif.SupportsBotPermission() {
		t.Fatal("empty NotificationPortFuncs reported supported ops")
	}
	if !notif.NotifyEnabled() {
		t.Fatal("empty NotificationPortFuncs.NotifyEnabled = false, want true")
	}
	if _, ok := notif.BotReplyLanguage(); ok {
		t.Fatal("empty BotReplyLanguage reported configured")
	}
	if _, _, err := notif.Send(ctx, "t", "b", "", "tag", outboxsvc.PushDestination{}); !errors.Is(err, errNotificationPortUnavailable) {
		t.Fatalf("empty Send err = %v", err)
	}

	var obs brokerstate.SessionObserverPortFuncs
	if obs.SupportsAbsentOwnedRoot() || obs.SupportsNoticeRead() {
		t.Fatal("empty SessionObserverPortFuncs reported supported ops")
	}
	if obs.WorkSessionTail(session.Session{}) != "" || obs.MessageSourceLabel(session.Session{}) != "" {
		t.Fatal("empty SessionObserverPortFuncs returned non-empty string")
	}
	if obs.MatchRootWorkProcess(model.RootAssignment{}, session.Session{}) {
		t.Fatal("empty MatchRootWorkProcess = true")
	}
	if _, err := obs.NoticeRead(ctx, session.Session{}, "n1"); !errors.Is(err, errSessionObserverUnavailable) {
		t.Fatalf("empty NoticeRead err = %v", err)
	}

	var set brokerstate.SettingsPolicyPortFuncs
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

	var proc brokerstate.ProcessPortFuncs
	if proc.SupportsStart() || proc.SupportsCWDs() || proc.SupportsUses() {
		t.Fatal("empty ProcessPortFuncs reported supported ops")
	}
	if !proc.Start(1).IsZero() {
		t.Fatal("empty ProcessPortFuncs.Start non-zero")
	}
	if _, err := proc.CWDs(ctx); !errors.Is(err, errProcessPortUnavailable) {
		t.Fatalf("empty CWDs err = %v", err)
	}
}

func TestBrokerNotificationDefaultsAndBotPermissionAttachmentRace(t *testing.T) {
	b := New(Config{})
	if !b.Ledger.NotifyEnabled() || !b.Ledger.PushEnabled("push_on_waiting", true) || b.Ledger.PushEnabled("smart_notifications", false) {
		t.Fatal("nil notification port fallback semantics mismatch")
	}
	if b.Bots.PermissionReader(b.Ledger.Outbox.Notifications) != nil {
		t.Fatal("nil broker unexpectedly has bot permission reader")
	}

	// Concurrent AttachBotPermission + botPermission must be race-free and keep first attached reader.
	var wg sync.WaitGroup
	firstOffer := pa.PermissionOffer{ID: "perm-1", State: pa.PermissionPending}
	secondOffer := pa.PermissionOffer{ID: "perm-2", State: pa.PermissionPending}
	b.Bots.AttachBotPermission(func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
		return firstOffer, nil
	})
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			b.Bots.AttachBotPermission(func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
				return secondOffer, nil
			})
		}()
		go func() {
			defer wg.Done()
			got, err := b.Bots.PermissionReader(b.Ledger.Outbox.Notifications)(context.Background(), pa.BotKey{BotID: "b"}, "p")
			if err != nil || got.ID != firstOffer.ID {
				t.Errorf("unexpected attached offer: %+v err=%v", got, err)
			}
		}()
	}
	wg.Wait()

	// Explicit NotificationPort BotPermission takes precedence over late-attached reader.
	b.Ledger.Outbox.Notifications = brokerstate.NotificationPortFuncs{
		OnBotPermission: func(context.Context, pa.BotKey, string) (pa.PermissionOffer, error) {
			return secondOffer, nil
		},
	}
	got, err := b.Bots.PermissionReader(b.Ledger.Outbox.Notifications)(context.Background(), pa.BotKey{BotID: "b"}, "p")
	if err != nil || got.ID != secondOffer.ID {
		t.Fatalf("explicit NotificationPort BotPermission did not take precedence: %+v err=%v", got, err)
	}
}

type fakeOutboxStore struct {
	brokerstate.BrokerOutboxRepository
	brokerstate.BrokerReceiptRepository
	brokerstate.BrokerTaskRepository
	effects      []ledger.Effect
	started      map[int64]ledger.Effect
	finishedID   int64
	finishedOut  string
	perTask      int
	perHour      int
	recordedTask string
}

func (f *fakeOutboxStore) Effects(context.Context, string, string) ([]ledger.Effect, error) {
	return f.effects, nil
}
func (f *fakeOutboxStore) StartEffect(_ context.Context, id int64) (ledger.Effect, error) {
	if e, ok := f.started[id]; ok {
		return e, nil
	}
	return ledger.Effect{ID: id}, nil
}
func (f *fakeOutboxStore) FinishEffect(_ context.Context, id int64, _, outcome string, _ []ledger.Event, _ *receipt.Answer) error {
	f.finishedID = id
	f.finishedOut = outcome
	return nil
}
func (f *fakeOutboxStore) ReleaseReceipt(context.Context, receipt.Key) error {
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
	payload, _ := json.Marshal(botDecisionPush{
		Bot: "bot-1", Conversation: "conv-1", Permission: "perm-1", Tag: "tag-1", Name: "Helper",
	})
	fake := &fakeOutboxStore{
		effects: []ledger.Effect{{ID: 1, Kind: botsvc.EffectBotDecisionPush, Outcome: "pushed"}},
		started: map[int64]ledger.Effect{
			2: {ID: 2, Kind: botsvc.EffectBotDecisionRetract, Subject: "bot-1", Payload: payload},
		},
	}
	var gotDest outboxsvc.PushDestination
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store: &brokerstate.StoreRepos{
				Outbox:   fake,
				Receipts: fake,
				Tasks:    fake,
			},
			Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: brokerstate.NotificationPortFuncs{
				OnSend: func(_ context.Context, _, _, _, _ string, dest outboxsvc.PushDestination) (int, int, error) {
					gotDest = dest
					return 1, 0, nil
				},
			}},
		},
	})

	// MachineNotifyBot records via OutboxStorePort without touching SQLite.
	res, err := b.MachineNotifyBot(ctx, "Notice", "Ready", "bot-1", "conv-1")
	if err != nil || res.Sent != 1 || fake.perHour != 1 {
		t.Fatalf("MachineNotifyBot = (%+v, %v), perHour=%d", res, err, fake.perHour)
	}
	if gotDest.Bot != "bot-1" || gotDest.Conversation != "conv-1" || gotDest.Quiet {
		t.Fatalf("unexpected Bot notify destination: %+v", gotDest)
	}

	// runEffect starts and finishes entirely via OutboxStorePort with Store == nil.
	out, err := b.Ledger.Outbox.Run(ctx, b.Ledger.Store.EffectStore(), b.effectHooks(), 2)
	if err != nil || out.State != ledger.EffectDone || out.Outcome != "retracted" || !gotDest.Quiet {
		t.Fatalf("runEffect = (%+v, %v), dest=%+v", out, err, gotDest)
	}
	if fake.finishedID != 2 || fake.finishedOut != "retracted" {
		t.Fatalf("FinishEffect recorded (%d, %q), want (2, retracted)", fake.finishedID, fake.finishedOut)
	}
}

type fakeLedgerReadStore struct {
	brokerstate.BrokerTaskRepository
	brokerstate.BrokerNoticeRepository
	rows    map[string]ledger.BrokerRow
	notices map[string]ledger.BrokerNotice
}

func (f *fakeLedgerReadStore) BrokerTask(_ context.Context, id string) (ledger.BrokerRow, error) {
	row, ok := f.rows[id]
	if !ok {
		return ledger.BrokerRow{}, ledger.ErrNoTask
	}
	return row, nil
}
func (f *fakeLedgerReadStore) BrokerTaskTally(context.Context) (ledger.BrokerTally, error) {
	var t ledger.BrokerTally
	for _, r := range f.rows {
		t.Rows++
		t.Versions += r.Version
		if u := r.UpdatedAt.Unix(); u > t.Through {
			t.Through = u
		}
	}
	return t, nil
}
func (f *fakeLedgerReadStore) BrokerTaskHeads(context.Context) ([]ledger.BrokerHead, error) {
	out := make([]ledger.BrokerHead, 0, len(f.rows))
	for _, r := range f.rows {
		out = append(out, ledger.BrokerHead{
			ID: r.ID, Project: r.Project, Repository: r.Repository, Assistant: r.Assistant,
			State: r.State, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Version: r.Version,
		})
	}
	return out, nil
}
func (f *fakeLedgerReadStore) BrokerTaskHeadsSince(ctx context.Context, _ time.Time) ([]ledger.BrokerHead, error) {
	return f.BrokerTaskHeads(ctx)
}
func (f *fakeLedgerReadStore) BrokerTaskRecords(_ context.Context, ids []string) (map[string]ledger.BrokerRow, error) {
	out := make(map[string]ledger.BrokerRow, len(ids))
	for _, id := range ids {
		if row, ok := f.rows[id]; ok {
			out[id] = row
		}
	}
	return out, nil
}
func (f *fakeLedgerReadStore) BrokerNotice(_ context.Context, taskID string) (ledger.BrokerNotice, error) {
	n, ok := f.notices[taskID]
	if !ok {
		return ledger.BrokerNotice{}, ledger.ErrNoNotice
	}
	return n, nil
}
func (f *fakeLedgerReadStore) BrokerNotices(context.Context) (map[string]ledger.BrokerNotice, error) {
	out := make(map[string]ledger.BrokerNotice, len(f.notices))
	for k, v := range f.notices {
		out[k] = v
	}
	return out, nil
}
func (f *fakeLedgerReadStore) BrokerNoticesFor(_ context.Context, ids []string) (map[string]ledger.BrokerNotice, error) {
	out := make(map[string]ledger.BrokerNotice, len(ids))
	for _, id := range ids {
		if n, ok := f.notices[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

func TestLedgerReadStorePortWorksWithoutSQLite(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	rec := brokerstate.Record{ID: "task-mem-1", Title: "In-memory task", Assistant: "claude", State: model.StateBriefed, CreatedAt: now}
	row := ledger.BrokerRow{
		ID: rec.ID, Assistant: rec.Assistant, State: string(rec.State),
		CreatedAt: now, UpdatedAt: now, Version: 1, Record: rec.Encode(),
	}
	fake := &fakeLedgerReadStore{
		rows:    map[string]ledger.BrokerRow{rec.ID: row},
		notices: map[string]ledger.BrokerNotice{rec.ID: {ID: "notice-1", TaskID: rec.ID, State: string(model.NoticeDelivered)}},
	}
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Store: &brokerstate.StoreRepos{
				Tasks:   fake,
				Notices: fake,
			},
		},
	})

	got, _, err := b.Ledger.Record(ctx, rec.ID)
	if err != nil || got.Title != "In-memory task" || got.Notice == nil || got.Notice.ID != "notice-1" || got.Notice.State != model.NoticeDelivered {
		t.Fatalf("Broker.Record via LedgerStore = (%+v, %v)", got, err)
	}
	all, bad, err := b.Ledger.Ledger(ctx)
	if err != nil || len(bad) != 0 || len(all) != 1 || all[0].Notice == nil || all[0].Notice.ID != "notice-1" {
		t.Fatalf("Broker.ledger via LedgerStore = (%+v, %+v, %v)", all, bad, err)
	}
	win, err := b.Ledger.TaskWindow(ctx, 10)
	if err != nil || len(win.Live) != 1 || win.Live[0].Notice == nil {
		t.Fatalf("Broker.TaskWindow via LedgerStore = (%+v, %v)", win, err)
	}
	sess, bad, err := b.Ledger.SessionTasks(ctx, nil)
	if err != nil || len(bad) != 0 || len(sess) != 1 || sess[0].Notice == nil {
		t.Fatalf("Broker.SessionTasks via LedgerStore = (%+v, %+v, %v)", sess, bad, err)
	}
}

func TestOutboxStoreNilGuardsNeverPanic(t *testing.T) {
	ctx := context.Background()
	b := New(Config{
		Ledger: &brokerstate.TaskLedger{
			Outbox: outboxsvc.Service[brokerstate.Record]{Notifications: brokerstate.NotificationPortFuncs{
				OnSend: func(_ context.Context, _, _, _, _ string, _ outboxsvc.PushDestination) (int, int, error) {
					return 1, 0, nil
				},
			}},
		},
	})
	if _, err := b.MachineNotify(ctx, "Notice", "Ready", ""); err == nil {
		t.Fatal("MachineNotify with nil outboxStore succeeded, want error")
	}
	if _, err := b.MachineNotifyBot(ctx, "Notice", "Ready", "bot-1", "conv-1"); err == nil {
		t.Fatal("MachineNotifyBot with nil outboxStore succeeded, want error")
	}
	if _, err := b.sendNotify(ctx, "", "Clawdline: Notice", "Notice", "Ready", "", "agent-root", outboxsvc.PushDestination{}); err == nil {
		t.Fatal("sendNotify with nil outboxStore succeeded, want error")
	}
	payload, _ := json.Marshal(completionPush{Terminal: "%1", After: time.Unix(1, 0), Tag: "done"})
	n := b.Ledger.Outbox.SettleDeliveryPush(ctx, b.Ledger.Store.EffectStore(), b.effectHooks(), ledger.Effect{ID: 7, Kind: outboxsvc.EffectSessionDeliveryPush, Payload: payload}, outboxReading(reading{
		At:      time.Unix(10, 0),
		Sources: map[string]bool{"tmux": true},
	}))
	if n != 0 {
		t.Fatalf("settleDeliveryPush with nil outboxStore = %d, want 0", n)
	}
}

func (*fakeOutboxStore) InsideWrite() bool { return false }
