package cloud

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

func TestTerminalManagerAdmissionLimitsAndExistingLookup(t *testing.T) {
	var m terminalManager
	now := time.Unix(1_700_000_000, 0)
	first := &terminalConnection{viewer: "v0", id: "c0", keyID: "k0", expires: now.Add(time.Minute)}
	res := m.admitOrExisting(first, "")
	if !res.admitted || res.existing != nil {
		t.Fatalf("first connection not admitted: %+v", res)
	}
	dup := &terminalConnection{viewer: "v0", id: "c0", keyID: "k0", expires: now.Add(time.Minute)}
	res = m.admitOrExisting(dup, "")
	if res.admitted || res.existing != first || !res.existingOK || !res.existingKeyMatch {
		t.Fatalf("duplicate connection should return matching existing: %+v", res)
	}
	for i := 1; i < CloudTerminalViewerConnectionsLimit; i++ {
		c := &terminalConnection{viewer: "v0", id: fmt.Sprintf("c%d", i), expires: now.Add(time.Minute)}
		if out := m.admitOrExisting(c, ""); !out.admitted {
			t.Fatalf("connection %d unexpectedly refused: %+v", i, out)
		}
	}
	overflow := &terminalConnection{viewer: "v0", id: "c-over", expires: now.Add(time.Minute)}
	res = m.admitOrExisting(overflow, "")
	if res.admitted || res.existing != nil || res.viewerCount != CloudTerminalViewerConnectionsLimit {
		t.Fatalf("viewer overflow should refuse: %+v", res)
	}
	reading := m.capacity(capacity.CloudTerminalViewerConnections, 0, 0, 0)
	if !reading.Known || reading.Used != CloudTerminalViewerConnectionsLimit {
		t.Fatalf("unexpected viewer capacity reading: %+v", reading)
	}

	// Fill up to the global 64-connection ceiling across additional viewers.
	viewers := CloudTerminalConnectionsLimit / CloudTerminalViewerConnectionsLimit
	for v := 1; v < viewers; v++ {
		viewer := fmt.Sprintf("v%d", v)
		for i := 0; i < CloudTerminalViewerConnectionsLimit; i++ {
			c := &terminalConnection{viewer: viewer, id: fmt.Sprintf("c%d", i), expires: now.Add(time.Minute)}
			if out := m.admitOrExisting(c, ""); !out.admitted {
				t.Fatalf("global fill viewer=%s i=%d unexpectedly refused: %+v", viewer, i, out)
			}
		}
	}
	globalOverflow := &terminalConnection{viewer: "v-extra", id: "c0", expires: now.Add(time.Minute)}
	res = m.admitOrExisting(globalOverflow, "")
	if res.admitted || res.existing != nil || res.totalCount != CloudTerminalConnectionsLimit || res.viewerCount != 0 {
		t.Fatalf("global overflow should refuse at total ceiling: %+v", res)
	}
	// Existing lookup must still succeed when the global table is full.
	res = m.admitOrExisting(dup, "")
	if res.admitted || res.existing != first || !res.existingOK {
		t.Fatalf("existing lookup should still succeed at global ceiling: %+v", res)
	}
	totalReading := m.capacity(capacity.CloudTerminalConnections, 0, 0, 0)
	if !totalReading.Known || totalReading.Used != CloudTerminalConnectionsLimit {
		t.Fatalf("unexpected global capacity reading: %+v", totalReading)
	}
}

func TestTerminalManagerGetSamplesClockAfterLock(t *testing.T) {
	var m terminalManager
	base := time.Unix(1_700_000_000, 0)
	var currentUnix atomic.Int64
	currentUnix.Store(base.Unix())
	clock := func() time.Time { return time.Unix(currentUnix.Load(), 0) }

	c := &terminalConnection{viewer: "v1", id: "c1", expires: base.Add(10 * time.Second)}
	if res := m.admitOrExisting(c, ""); !res.admitted {
		t.Fatalf("failed to admit connection: %+v", res)
	}

	// Hold m.mu while another goroutine attempts get(), then advance clock past expiry before unlocking.
	m.mu.Lock()
	entered := make(chan struct{})
	done := make(chan struct{})
	var live, expired *terminalConnection
	go func() {
		close(entered)
		live, expired = m.get("v1", "c1", clock)
		close(done)
	}()
	<-entered
	time.Sleep(15 * time.Millisecond)
	currentUnix.Store(base.Add(20 * time.Second).Unix())
	m.mu.Unlock()
	<-done

	if live != nil || expired != c {
		t.Fatalf("expected post-lock clock expiry: live=%v expired=%v", live, expired)
	}
	if m.lookup("v1", "c1") != nil {
		t.Fatal("expired connection should have been removed from table")
	}
}

func TestTerminalManagerConcurrentDuplicateAdmitAndRevocation(t *testing.T) {
	var m terminalManager
	now := time.Unix(1_700_000_000, 0)
	clock := func() time.Time { return now }

	const iterations = 64
	for i := 0; i < iterations; i++ {
		id := fmt.Sprintf("c-%d", i)
		orig := &terminalConnection{viewer: "v1", id: id, keyID: "k1", expires: now.Add(time.Minute)}
		if res := m.admitOrExisting(orig, ""); !res.admitted {
			t.Fatalf("admit %s failed: %+v", id, res)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			m.markDeniedForRevocation(orig, clock)
		}()
		go func() {
			defer wg.Done()
			dup := &terminalConnection{viewer: "v1", id: id, keyID: "k1", expires: now.Add(time.Minute)}
			res := m.admitOrExisting(dup, "")
			if res.existing != orig {
				t.Errorf("expected existing=%v, got %v", orig, res.existing)
			}
		}()
		wg.Wait()
		m.drop(orig)
	}
}

func TestTerminalManagerDropIfExpiredAtomic(t *testing.T) {
	var m terminalManager
	base := time.Unix(1_700_000_000, 0)
	ready := make(chan struct{})
	c := &terminalConnection{
		viewer:               "v1",
		id:                   "c1",
		expires:              base.Add(time.Minute),
		watchReceiptPending:  true,
		watchReceiptSeq:      5,
		watchReceiptDeadline: base.Add(5 * time.Second),
		watchReady:           ready,
	}
	m.admitOrExisting(c, "")

	// Settling the watch receipt clears watchReceiptDeadline so sweeping after 10s must not drop it.
	ch := terminalReceiptChannel("mac", c)
	m.settleReceipt("mac", ch, 5, adaptercloud.SettleDelivered)
	if present, dropped, _ := m.dropIfExpired(c, func() time.Time { return base.Add(10 * time.Second) }); !present || dropped {
		t.Fatalf("settled watch connection dropIfExpired = (present=%v, dropped=%v), want (true, false)", present, dropped)
	}
	if present, dropped, _ := m.dropIfExpired(c, func() time.Time { return base.Add(2 * time.Minute) }); !present || !dropped {
		t.Fatalf("connection past key expiry dropIfExpired = (present=%v, dropped=%v), want (true, true)", present, dropped)
	}
	// Already-removed connection must report present=false so sweep skips Allow/log side effects.
	if present, dropped, denied := m.dropIfExpired(c, func() time.Time { return base.Add(3 * time.Minute) }); present || dropped || denied {
		t.Fatalf("already-removed connection dropIfExpired = (%v, %v, %v), want (false, false, false)", present, dropped, denied)
	}
}

func TestPublishTerminalFrameRejectsStaleTerminalID(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	link := &Link{}
	link.opts.Now = func() time.Time { return base }
	c := &terminalConnection{
		viewer:     "v1",
		id:         "c1",
		expires:    base.Add(time.Minute),
		terminalID: terminal.ID("term-2"),
	}
	link.terminals.admitOrExisting(c, "")

	err := link.publishTerminalFrame(context.Background(), c, terminal.ID("term-1"), 1, "term/m/v1/c1", []byte("{}"), terminal.Frame{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for stale terminalID, got %v", err)
	}
	if c.framePending || c.publishedFrameSeq != 0 {
		t.Fatalf("stale frame must not mutate framePending or publishedFrameSeq: pending=%v seq=%d", c.framePending, c.publishedFrameSeq)
	}

	// Also reject an expired connection even when terminalID matches.
	link.opts.Now = func() time.Time { return base.Add(2 * time.Minute) }
	err = link.publishTerminalFrame(context.Background(), c, terminal.ID("term-2"), 2, "term/m/v1/c1", []byte("{}"), terminal.Frame{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for expired connection, got %v", err)
	}
}

func TestTerminalManagerReceiptEvictionAndExpiry(t *testing.T) {
	var m terminalManager
	now := time.Unix(1_700_000_000, 0)
	c := &terminalConnection{viewer: "v1", id: "c1", expires: now.Add(time.Minute)}
	m.admitOrExisting(c, "")

	m.mu.Lock()
	for i := 0; i < CloudTerminalReceiptsLimit; i++ {
		if stage := m.rememberReceiptLocked(c, fmt.Sprintf("r-%d", i), []byte(`{"ok":true}`), now); stage != "" {
			t.Fatalf("unexpected eviction at %d: %s", i, stage)
		}
	}
	stage := m.rememberReceiptLocked(c, "r-overflow", []byte(`{"ok":true}`), now)
	m.mu.Unlock()
	if stage == "" {
		t.Fatal("expected eviction stage log when exceeding CloudTerminalReceiptsLimit")
	}
	if got := m.receipt(c, "r-0"); len(got) != 0 {
		t.Fatal("oldest receipt should have been evicted")
	}
	if got := m.receipt(c, "r-overflow"); len(got) == 0 {
		t.Fatal("newest receipt should be retained")
	}

	later := now.Add(CloudTerminalReceiptSecondsLimit*time.Second + time.Second)
	m.mu.Lock()
	m.expireReceiptsLocked(c, later)
	remaining := len(c.receiptOrder)
	m.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected all expired receipts to be cleared, remaining=%d", remaining)
	}
}

func TestTerminalManagerSettleTransitionsAndRetireTarget(t *testing.T) {
	var m terminalManager
	now := time.Unix(1_700_000_000, 0)
	oldConn := &terminalConnection{viewer: "v1", id: "old", expires: now.Add(time.Minute)}
	c := &terminalConnection{
		viewer:                 "v1",
		id:                     "new",
		expires:                now.Add(time.Minute),
		rekeyPending:           true,
		activateReceiptPending: true,
		activateReceiptSeq:     7,
		activateOld:            oldConn,
		receiptRetries: map[uint64]receiptRetry{
			9: {receipt: terminalReceipt{RequestID: "req-9", Operation: "input"}, attempt: 1},
		},
	}
	m.admitOrExisting(oldConn, "")
	m.admitOrExisting(c, "")

	ch := terminalReceiptChannel("mac", c)
	out := m.settleReceipt("mac", ch, 9, adaptercloud.SettleRateLimited)
	if out.resend != c || out.again.attempt != 2 || out.failed != nil {
		t.Fatalf("rate-limited receipt should schedule retry attempt 2: %+v", out)
	}

	out = m.settleReceipt("mac", ch, 7, adaptercloud.SettleDelivered)
	if out.retireOld != oldConn || c.rekeyPending {
		t.Fatalf("delivered activate receipt should retire old connection and clear rekeyPending: %+v", out)
	}

	m.mu.Lock()
	m.recordRetireAfterReceiptLocked(terminalReceiptSettleID(ch, 11), c)
	m.mu.Unlock()
	out = m.settleReceipt("mac", ch, 11, adaptercloud.SettleDelivered)
	if out.retireTarget != c {
		t.Fatalf("expected retireTarget=%v, got %v", c, out.retireTarget)
	}
}

func TestTerminalManagerAuthenticatedKeyPruning(t *testing.T) {
	var m terminalManager
	var d directCarrier
	now := time.Unix(1_700_000_000, 0)
	c := &terminalConnection{viewer: "active", id: "c1", expires: now.Add(time.Minute), terminalID: terminal.ID("term-1")}
	m.admitOrExisting(c, "")

	kActive := make(ed25519.PublicKey, ed25519.PublicKeySize)
	kActive[0] = 1
	kStale := make(ed25519.PublicKey, ed25519.PublicKeySize)
	kStale[0] = 2
	kNew := make(ed25519.PublicKey, ed25519.PublicKeySize)
	kNew[0] = 3

	m.recordAuthenticated("active", kActive, &d)
	m.recordAuthenticated("stale", kStale, &d)
	m.recordAuthenticated("newest", kNew, &d)

	if len(m.authenticatedKey("active")) == 0 {
		t.Fatal("active terminal viewer key should be preserved")
	}
	if len(m.authenticatedKey("newest")) == 0 {
		t.Fatal("incoming viewer key should be recorded")
	}
	if len(m.authenticatedKey("stale")) != 0 {
		t.Fatal("inactive viewer key should have been pruned")
	}
}
