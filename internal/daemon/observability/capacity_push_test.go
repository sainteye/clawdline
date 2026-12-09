package observability

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/brokerfs"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// pushes is a push service that records what it was handed.
type pushes struct {
	mu     sync.Mutex
	calls  []string // tag, title
	answer func() (int, int, error)
}

func (p *pushes) push(_ context.Context, title, body, terminal, tag string) (int, int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, tag+" "+title)
	if p.answer != nil {
		return p.answer()
	}
	return 1, 0, nil
}

func (p *pushes) sent() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.calls...)
}

// pushBeat is fakeBeat with the push path wired: the store's outbox, a broker
// that runs it against p, and the read-back of the last pushes. readings is
// read on every pass, so a test moves a row by writing to it. seed=false leaves
// the read-back out, for the control that shows what it holds back.
func pushBeat(t *testing.T, s *capacityState, readings map[string]capacity.Reading, limits map[string]int64,
	p *pushes, seed bool) *capacityBeat {
	t.Helper()
	var resolved []capacity.Resolved
	measures := map[string]func() capacity.Reading{}
	for _, e := range capacity.Register() {
		name := e.Name
		limit := e.Limit
		if l, ok := limits[name]; ok {
			limit = l
		}
		resolved = append(resolved, capacity.Resolved{Entry: e, Limit: limit, Overridden: limit != e.Limit})
		measures[name] = func() capacity.Reading {
			if r, ok := readings[name]; ok {
				return r
			}
			return capacity.Reading{Known: true}
		}
	}
	broker := orchestrator.New(orchestrator.Config{
		Ledger: &brokerstate.TaskLedger{
			Store:     daemonports.NewBrokerStoreRepos(s.store()),
			Resources: resourcesvc.Service{Projects: projects.BrokerProjects{}, FS: brokerfs.Resources{}},
			Outbox:    outboxsvc.Service[brokerstate.Record]{Notifications: brokerstate.NotificationPortFuncs{OnPush: p.push}},
		},
	})
	b := &capacityBeat{resolved: resolved, tracker: capacity.NewTracker(),
		measure: func() map[string]func() capacity.Reading { return measures },
		record:  s.store().Append, since: time.Now(), started: time.Now(), tick: time.Minute,
		intent: s.store().Tasks.Outbox.RecordIntent, run: func(ctx context.Context, ids []int64) { broker.RunRecorded(ctx, ids) }, loc: time.UTC}
	if seed {
		b.latest = func(ctx context.Context) ([]ledger.Effect, error) {
			return usagestore.NewResource(s.store().DB()).LatestEffects(ctx, outboxsvc.EffectCapacityPush)
		}
	}
	installTestBeat(s, b)
	return b
}

func passAndSend(b *capacityBeat) {
	b.pass(context.Background())
	b.sending.Wait()
}

func eventCount(t *testing.T, s *capacityState, kind string) int {
	t.Helper()
	n, err := s.store().EventCount(context.Background(), kind)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// limits §4.7, layer 4 in small: a row driven to full produces one notice,
// and that notice is recorded with the push it owes in one commit, sent after
// it, and finished with how it ended — on the wire as last_push, and in the
// store as one `capacity.notify` and one `capacity.notify.pushed`. A pass that
// sees nothing new sends nothing.
func TestANoticeOwesOnePushSentAfterItsCommit(t *testing.T) {
	s := capacityServer(t)
	p := &pushes{}
	b := pushBeat(t, s, map[string]capacity.Reading{capacity.StoreDB: {Known: true, Used: 10}},
		map[string]int64{capacity.StoreDB: 10}, p, true)
	passAndSend(b)

	got := p.sent()
	if len(got) != 1 || !strings.HasPrefix(got[0], "capacity-store.db Capacity full: store.db") {
		t.Fatalf("pushed %q", got)
	}
	if eventCount(t, s, capacity.EventNotify) != 1 || eventCount(t, s, "capacity.notify.pushed") != 1 {
		t.Fatalf("notify %d, pushed %d", eventCount(t, s, capacity.EventNotify), eventCount(t, s, "capacity.notify.pushed"))
	}
	effects, err := s.store().Tasks.Outbox.Effects(context.Background(), outboxsvc.EffectCapacityPush, capacity.StoreDB)
	if err != nil || len(effects) != 1 || effects[0].State != ledger.EffectDone || effects[0].Outcome != "pushed" {
		t.Fatalf("the outbox: %+v %v", effects, err)
	}

	// The wire reads the push back once it has finished.
	b.pass(context.Background())
	d, _ := s.CapacityDiagnostics()
	e := entry(t, d, capacity.StoreDB)
	if e.LastPush == nil || e.LastPush.Push != contract.CapacityPushStatePushed ||
		e.LastPush.State != contract.CapacityStateFull || e.LastPush.FinishedAt == 0 || e.LastNoticeAt == 0 {
		t.Fatalf("store.db on the wire: %+v last_push %+v", e, e.LastPush)
	}
	if !e.Exhausted || healthOf(t, s).Reason != contract.HealthReasonCapacityExhausted {
		t.Fatalf("store.db full and health not capacity_exhausted: %+v", e)
	}
	if len(p.sent()) != 1 {
		t.Fatalf("a pass that saw nothing new pushed: %q", p.sent())
	}
}

func TestManagedStorageTotalsPushWithoutExhaustingCapacity(t *testing.T) {
	s := capacityServer(t)
	p := &pushes{}
	const cache = "resources.cache_total_bytes"
	const scratch = "resources.scratch_total_bytes"
	b := pushBeat(t, s, map[string]capacity.Reading{
		cache:   {Known: true, Used: 11},
		scratch: {Known: true, Used: 11},
	}, map[string]int64{cache: 10, scratch: 10}, p, true)
	passAndSend(b)
	passAndSend(b)

	got := p.sent()
	if len(got) != 2 || eventCount(t, s, capacity.EventNotify) != 2 {
		t.Fatalf("expected one capacity notice per managed total: %q", got)
	}
	d, _ := s.CapacityDiagnostics()
	for _, name := range []string{cache, scratch} {
		e := entry(t, d, name)
		if e.Exhausted || e.State != contract.CapacityStateFull || e.LastPush == nil ||
			e.LastPush.Push != contract.CapacityPushStatePushed {
			t.Fatalf("%s did not report an advisory push: %+v", name, e)
		}
	}
}

func TestCapacityPushKeepsLanguageChosenAtIntent(t *testing.T) {
	s := capacityServer(t)
	p := &pushes{}
	b := pushBeat(t, s, map[string]capacity.Reading{capacity.StoreDB: {Known: true, Used: 10}},
		map[string]int64{capacity.StoreDB: 10}, p, true)
	language := "ja"
	b.language = func() string { return language }
	passAndSend(b)
	effects, err := s.store().Tasks.Outbox.Effects(context.Background(), outboxsvc.EffectCapacityPush, capacity.StoreDB)
	if err != nil || len(effects) != 1 {
		t.Fatalf("effects: %+v %v", effects, err)
	}
	var before outboxsvc.CapacityPush
	if err := json.Unmarshal(effects[0].Payload, &before); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(before.Title, "容量が満杯") || before.Tag != capacity.PushTag(capacity.StoreDB) {
		t.Fatalf("Japanese intent: %+v", before)
	}
	language = "de"
	var after outboxsvc.CapacityPush
	if err := json.Unmarshal(effects[0].Payload, &after); err != nil || after != before {
		t.Fatalf("saved text changed after preference: %+v %v", after, err)
	}
}

// A row whose register line answers the sender — a lease queue — writes its
// notice down and pushes nothing: the one person a push reaches cannot do
// anything about it.
func TestOnlyARowThatTellsAPersonPushes(t *testing.T) {
	s := capacityServer(t)
	p := &pushes{}
	b := pushBeat(t, s, map[string]capacity.Reading{capacity.LeasesQueue: {Known: true, Used: 4}},
		map[string]int64{capacity.LeasesQueue: 4}, p, true)
	passAndSend(b)
	if len(p.sent()) != 0 {
		t.Fatalf("pushed %q", p.sent())
	}
	if eventCount(t, s, capacity.EventNotify) != 1 {
		t.Fatal("the notice was not written down")
	}
	if effects, _ := s.store().Tasks.Outbox.Effects(context.Background(), outboxsvc.EffectCapacityPush, capacity.LeasesQueue); len(effects) != 0 {
		t.Fatalf("a push was owed: %+v", effects)
	}
	d, _ := s.CapacityDiagnostics()
	if e := entry(t, d, capacity.LeasesQueue); e.LastPush != nil || e.LastNoticeAt == 0 {
		t.Fatalf("leases.queue on the wire: %+v", e)
	}
}

// A daemon that restarts with a row still full does not push again the same
// day: the new beat reads what the last one pushed and holds the notice back,
// and says it held one. The control is the same restart without the read-back,
// which pushes a second time — the read-back is what holds it.
func TestARestartDoesNotSpendTheDailyPushAgain(t *testing.T) {
	s := capacityServer(t)
	p := &pushes{}
	full := map[string]capacity.Reading{capacity.StoreDB: {Known: true, Used: 10}}
	limits := map[string]int64{capacity.StoreDB: 10}
	passAndSend(pushBeat(t, s, full, limits, p, true))
	first, _ := s.CapacityDiagnostics()
	pushedAt := entry(t, first, capacity.StoreDB).LastNoticeAt

	restarted := pushBeat(t, s, full, limits, p, true)
	passAndSend(restarted)
	if len(p.sent()) != 1 {
		t.Fatalf("the restart pushed again: %q", p.sent())
	}
	d, _ := s.CapacityDiagnostics()
	e := entry(t, d, capacity.StoreDB)
	// The earlier notice's time as the outbox kept it, to the second it was
	// committed in.
	if e.NoticesSuppressed != 1 || e.LastNoticeAt < pushedAt || e.LastNoticeAt > pushedAt+1 || e.LastPush == nil ||
		e.LastPush.Push != contract.CapacityPushStatePushed {
		t.Fatalf("after the restart: %+v last_push %+v", e, e.LastPush)
	}

	control := pushBeat(t, s, full, limits, p, false)
	passAndSend(control)
	if len(p.sent()) != 2 {
		t.Fatalf("the control without the read-back pushed %d in all; the test cannot see the seed", len(p.sent()))
	}
}

// Nothing is sent for a notice the store would not take: a push with no
// record is one a restart would send again and nobody could account for. The
// failure is counted where the beat's other write failures are.
func TestANoticeTheStoreRefusedIsNotPushed(t *testing.T) {
	s := capacityServer(t)
	p := &pushes{}
	b := pushBeat(t, s, map[string]capacity.Reading{capacity.StoreDB: {Known: true, Used: 10}},
		map[string]int64{capacity.StoreDB: 10}, p, true)
	b.intent = func(context.Context, []ledger.Event, []ledger.Effect) ([]int64, error) {
		return nil, errors.New("database or disk is full")
	}
	passAndSend(b)
	if len(p.sent()) != 0 {
		t.Fatalf("pushed %q for a notice with no record", p.sent())
	}
	d, _ := s.CapacityDiagnostics()
	if d.Beat.EventErrors != 1 || !strings.Contains(d.Beat.LastEventError, "disk is full") {
		t.Fatalf("beat: %+v", d.Beat)
	}
}

// A push no service accepted is finished failed and said so, and it is not
// retried on the next pass: the notice was about a crossing, and there has
// not been another one.
func TestAPushNobodyAcceptedIsFailedAndNotRetried(t *testing.T) {
	s := capacityServer(t)
	p := &pushes{answer: func() (int, int, error) { return 0, 1, nil }}
	b := pushBeat(t, s, map[string]capacity.Reading{capacity.AuditSecurity: {Known: true, Used: 99}},
		map[string]int64{capacity.AuditSecurity: 100}, p, true)
	passAndSend(b)
	passAndSend(b)
	if len(p.sent()) != 1 {
		t.Fatalf("pushed %q", p.sent())
	}
	d, _ := s.CapacityDiagnostics()
	e := entry(t, d, capacity.AuditSecurity)
	if e.LastPush == nil || e.LastPush.Push != contract.CapacityPushStateFailed ||
		e.LastPush.State != contract.CapacityStateCritical || !strings.Contains(e.LastPush.Detail, "no push service") {
		t.Fatalf("last_push %+v", e.LastPush)
	}
}

// The budget is the register's own. An hour in which the agents have spent
// all thirty of theirs does not silence a full store, and a capacity push is
// not one of the agents' thirty.
func TestTheAgentsSpentHourDoesNotSilenceCapacity(t *testing.T) {
	s := capacityServer(t)
	ctx := context.Background()
	for i := 0; i < 30; i++ {
		if _, _, err := s.store().Tasks.Broker.RecordNotification(ctx, "some-task", "t", "b"); err != nil {
			t.Fatal(err)
		}
	}
	p := &pushes{}
	passAndSend(pushBeat(t, s, map[string]capacity.Reading{capacity.StoreDB: {Known: true, Used: 10}},
		map[string]int64{capacity.StoreDB: 10}, p, true))
	if len(p.sent()) != 1 {
		t.Fatalf("pushed %q with the agents' hour spent", p.sent())
	}
	if _, perHour, _ := s.store().Tasks.Broker.NotificationCounts(ctx, "some-task"); perHour != 30 {
		t.Fatalf("the agents' hour counts %d; a capacity push was charged to it", perHour)
	}
}
