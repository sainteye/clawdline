package terminal

import (
	"crypto/ed25519"
	"testing"

	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

func TestAnotherViewerPreservesALiveCarrierProof(t *testing.T) {
	for _, terminalOpen := range []bool{true, false} {
		name := "carrier_only"
		if terminalOpen {
			name = "carrier_and_terminal_control"
		}
		t.Run(name, func(t *testing.T) {
			f := newDirectFixture(t)
			f.carrier(t)
			f.s.terminals.authenticated = map[string]ed25519.PublicKey{"viewer": f.viewer.PublicKey()}
			if !terminalOpen {
				f.s.terminals.connections = map[string]*terminalConnection{}
			}
			f.s.requests = make(chan cloudport.TerminalInbound, 1)
			if len(f.s.AuthenticatedKey("viewer")) == 0 {
				t.Fatal("the carrier must begin with an authenticated key proof")
			}
			f.s.Deliver(cloudport.TerminalInbound{Sender: "second-viewer", VerifiedKey: f.viewer.PublicKey()})
			if !terminalOpen {
				f.s.sweepDirectCarriers()
			}
			if !f.s.directPeerOpen("viewer") {
				t.Fatal("another viewer closed the existing carrier")
			}
			if len(f.s.AuthenticatedKey("viewer")) == 0 {
				t.Fatal("a second viewer erased a live carrier's authentication proof")
			}
		})
	}
}

func TestAPendingCarrierKeepsItsProofUntilItsReservationEnds(t *testing.T) {
	f := newDirectFixture(t)
	f.s.terminals.connections = map[string]*terminalConnection{}
	f.s.direct.peers = map[string]*directPeer{"viewer": nil}
	f.s.terminals.authenticated = map[string]ed25519.PublicKey{"viewer": f.viewer.PublicKey()}
	f.s.requests = make(chan cloudport.TerminalInbound, 2)
	incoming := cloudport.TerminalInbound{Sender: "second-viewer", VerifiedKey: f.viewer.PublicKey()}
	f.s.Deliver(incoming)
	if len(f.s.AuthenticatedKey("viewer")) == 0 {
		t.Fatal("a pending carrier lost its proof")
	}
	f.s.direct.releaseReservation("viewer", 0)
	f.s.Deliver(incoming)
	if len(f.s.AuthenticatedKey("viewer")) != 0 {
		t.Fatal("a retired carrier retained its proof")
	}
}
