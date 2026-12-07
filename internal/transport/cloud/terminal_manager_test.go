package cloud

import (
	"crypto/ed25519"
	"fmt"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/terminal"
)

func TestTerminalManagerAdmissionLimitsAndExistingLookup(t *testing.T) {
	var m terminalManager
	now := time.Unix(1_700_000_000, 0)
	first := &terminalConnection{viewer: "v1", id: "c0", expires: now.Add(time.Minute)}
	existing, admitted, _, _ := m.admitOrExisting(first)
	if !admitted || existing != nil {
		t.Fatalf("first connection not admitted: existing=%v admitted=%v", existing, admitted)
	}
	dup := &terminalConnection{viewer: "v1", id: "c0", expires: now.Add(time.Minute)}
	existing, admitted, _, _ = m.admitOrExisting(dup)
	if admitted || existing != first {
		t.Fatalf("duplicate connection should return existing: existing=%v admitted=%v", existing, admitted)
	}
	for i := 1; i < CloudTerminalViewerConnectionsLimit; i++ {
		c := &terminalConnection{viewer: "v1", id: fmt.Sprintf("c%d", i), expires: now.Add(time.Minute)}
		if _, ok, _, _ := m.admitOrExisting(c); !ok {
			t.Fatalf("connection %d unexpectedly refused", i)
		}
	}
	overflow := &terminalConnection{viewer: "v1", id: "c-over", expires: now.Add(time.Minute)}
	existing, admitted, viewerCount, _ := m.admitOrExisting(overflow)
	if admitted || existing != nil || viewerCount != CloudTerminalViewerConnectionsLimit {
		t.Fatalf("viewer overflow should refuse: existing=%v admitted=%v viewerCount=%d", existing, admitted, viewerCount)
	}
	reading := m.capacity(capacity.CloudTerminalViewerConnections, 0, 0, 0)
	if !reading.Known || reading.Used != CloudTerminalViewerConnectionsLimit {
		t.Fatalf("unexpected viewer capacity reading: %+v", reading)
	}
}

func TestTerminalManagerReceiptEvictionAndExpiry(t *testing.T) {
	var m terminalManager
	now := time.Unix(1_700_000_000, 0)
	c := &terminalConnection{viewer: "v1", id: "c1", expires: now.Add(time.Minute)}
	m.admitOrExisting(c)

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
	m.admitOrExisting(oldConn)
	m.admitOrExisting(c)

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
	m.admitOrExisting(c)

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
