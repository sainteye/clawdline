package terminal

import (
	"errors"
	"sync/atomic"
	"testing"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

func TestClosedPeerSkipsCarrierPairingLookupAndStaleClosePreservesReplacement(t *testing.T) {
	host := newFakeTerminalHost(t)
	var pairingCalls atomic.Int32
	host.carrierPairingFn = func(string) bool {
		pairingCalls.Add(1)
		return false
	}
	svc := New(host)

	// Closed peer must return ErrNoDirectCarrier before touching CarrierPairingRequired.
	closedPeer := &directPeer{viewer: "viewer-a", open: false, closed: true}
	svc.direct.mu.Lock()
	svc.direct.peers = map[string]*directPeer{"viewer-a": closedPeer}
	svc.direct.mu.Unlock()
	err := svc.sendCarrierAtEpoch("viewer-a", "t/mac/1", domaincloud.Class("ctl"), []byte(`{}`), domaincloud.ContentKey{}, "k1", true)
	if !errors.Is(err, cloudport.ErrNoDirectCarrier) {
		t.Fatalf("sendCarrierAtEpoch on closed peer = %v, want ErrNoDirectCarrier", err)
	}
	if calls := pairingCalls.Load(); calls != 0 {
		t.Fatalf("CarrierPairingRequired called %d times on closed peer, want 0", calls)
	}

	// Delayed close callback from a superseded peer must not close a replacement peer's active direct terminal.
	oldPeer := &directPeer{viewer: "viewer-b", open: true}
	newPeer := &directPeer{viewer: "viewer-b", open: true}
	svc.direct.mu.Lock()
	svc.direct.peers["viewer-b"] = newPeer
	svc.direct.mu.Unlock()

	activeConn := &terminalConnection{viewer: "viewer-b"}
	activeConn.probe.carrier = carrierDirect
	svc.terminals.mu.Lock()
	svc.terminals.connections = map[string]*terminalConnection{"viewer-b/conn-new": activeConn}
	svc.terminals.mu.Unlock()

	svc.closeDirectPeer(oldPeer, "stale-timeout")
	svc.terminals.mu.Lock()
	_, stillPresent := svc.terminals.connections["viewer-b/conn-new"]
	svc.terminals.mu.Unlock()
	if !stillPresent {
		t.Fatal("delayed closeDirectPeer from superseded peer retired replacement peer's active direct terminal")
	}
}
