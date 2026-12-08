package peer

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	peercontract "github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type stubPeerRuntime struct {
	keys cloudport.KeySource
}

func (r stubPeerRuntime) Identity() cloudport.Identity           { return cloudport.Identity{} }
func (r stubPeerRuntime) Keys() cloudport.KeySource              { return r.keys }
func (r stubPeerRuntime) Fingerprint() string                    { return "" }
func (r stubPeerRuntime) PeerTransport() cloudport.PeerTransport { return nil }
func (r stubPeerRuntime) AllowCommands() bool                    { return false }
func (r stubPeerRuntime) PeerFrameBytesLimit() int               { return 1 << 20 }

// The notice loop opens the peer store once for its life and closes it when
// the line stops, however many passes it makes.
func TestTheNoticeLoopOpensThePeerStoreOnce(t *testing.T) {
	keys, err := cloudkeys.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var opened []*peerstore.Store
	openStore := func(dir string) (cloudport.PeerStore, error) {
		st, err := peerstore.Open(dir)
		if err == nil {
			mu.Lock()
			opened = append(opened, st)
			mu.Unlock()
		}
		return st, err
	}
	svc := New(stubPeerRuntime{keys: keys}, cloudport.PeerHooks{
		Now:               time.Now,
		TaskNotice:        func(context.Context, peercontract.TaskStart) error { return nil },
		TaskMessageNotice: func(context.Context, peercontract.TaskEvent) error { return nil },
	}, openStore, nil)
	svc.noticeEvery = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); svc.runTaskNotices(ctx) }()
	time.Sleep(60 * time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(opened) != 1 {
		t.Fatalf("the loop opened the peer store %d times, want once", len(opened))
	}
	if _, err := opened[0].PendingTaskFinishes(context.Background()); err == nil {
		t.Fatal("the peer store is still open after the line stopped")
	}
}
