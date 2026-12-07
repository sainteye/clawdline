package sessions

import (
	"context"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestConfirmedStartsShareAnEarlyInventoryReadForWatchingStreams(t *testing.T) {
	p := &listProducer{done: t.Context(), every: 700 * time.Millisecond, subs: map[int]chan struct{}{}}
	reads := make(chan bool, 2)
	p.sessions.SetBuilder(func(ctx context.Context) (httptransport.SessionsSnapshot, error) {
		_, fresh := app.ReadingSince(ctx)
		reads <- fresh
		return httptransport.SessionsSnapshot{}, nil
	})
	p.tasks.SetBuilder(func(context.Context) (contract.TaskList, error) { return contract.TaskList{}, nil })
	p.startConfirmed("%1")
	if p.launchCheck != nil {
		t.Fatal("an unwatched launch scheduled a scan")
	}
	token, wake := p.subscribe()
	defer p.unsubscribe(token)
	p.startConfirmed("%1")
	p.mu.Lock()
	active := p.launchCheck
	p.mu.Unlock()
	p.startConfirmed("%1")
	p.mu.Lock()
	shared := p.launchCheck == active
	p.mu.Unlock()
	if active == nil || !shared {
		t.Fatal("confirmed starts did not share one early check")
	}
	select {
	case fresh := <-reads:
		if !fresh {
			t.Fatal("the early check reused the pre-launch inventory")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the launch did not start discovery")
	}
	select {
	case <-wake:
	case <-time.After(3 * time.Second):
		t.Fatal("the early discovery did not wake the stream")
	}
}

func TestLaunchSignalAdvancesOnlyItsPendingInventoryCheck(t *testing.T) {
	// The test drives the check via the signal, well before any timer can fire.
	p := &listProducer{done: t.Context(), every: time.Hour, subs: map[int]chan struct{}{}}
	var builds atomic.Int64
	p.sessions.SetBuilder(func(ctx context.Context) (httptransport.SessionsSnapshot, error) {
		builds.Add(1)
		if _, fresh := app.ReadingSince(ctx); !fresh {
			t.Error("a launch signal reused the pre-launch inventory")
		}
		return httptransport.SessionsSnapshot{Sessions: []httptransport.SessionRowWire{
			{SessionRow: contract.SessionRow{ID: "%1", State: contract.SessionStateIdle}},
		}}, nil
	})
	token, wake := p.subscribe()
	defer p.unsubscribe(token)
	first := p.startConfirmed("%1")
	first()
	second := p.startConfirmed("%2")
	first()
	if got := builds.Load(); got != 1 {
		t.Fatalf("an old signal advanced a later launch: %d builds", got)
	}
	select {
	case <-wake:
	default:
		t.Fatal("the signalled pass did not wake the watching stream")
	}
	p.unsubscribe(token)
	second()
	if got := builds.Load(); got != 1 {
		t.Fatalf("a signal with no watching streams read inventory: %d builds", got)
	}
}

func TestEarlyInventoryMissKeepsTheScheduledLaunchCheck(t *testing.T) {
	p := &listProducer{done: t.Context(), every: time.Hour, subs: map[int]chan struct{}{}}
	var builds atomic.Int64
	p.sessions.SetBuilder(func(context.Context) (httptransport.SessionsSnapshot, error) {
		builds.Add(1)
		return httptransport.SessionsSnapshot{Sessions: []httptransport.SessionRowWire{
			{SessionRow: contract.SessionRow{ID: "%9", State: contract.SessionStateIdle}},
		}}, nil
	})
	token, _ := p.subscribe()
	defer p.unsubscribe(token)
	first := p.startConfirmed("%1")
	second := p.startConfirmed("%2")
	p.mu.Lock()
	check := p.launchCheck
	p.mu.Unlock()
	first()
	second()
	if got := builds.Load(); got != 1 {
		t.Fatalf("several signals triggered %d early reads", got)
	}
	p.checkLaunches(check, "")
	if got := builds.Load(); got != 2 {
		t.Fatalf("the scheduled read was lost after missing the launched panes: %d builds", got)
	}
}
