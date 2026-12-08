package cloud

import (
	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// SetPeerIngress attaches the peer subsystem that receives inbound peer frames
// and runs its workers for the lifetime of each socket pass.
func (l *Link) SetPeerIngress(p cloudport.PeerIngress) {
	l.mu.Lock()
	l.peerIngress = p
	l.mu.Unlock()
}

func (l *Link) currentPeerIngress() cloudport.PeerIngress {
	l.mu.Lock()
	p := l.peerIngress
	l.mu.Unlock()
	return p
}

func (l *Link) enqueuePeerFrame(frame []byte) {
	if p := l.currentPeerIngress(); p != nil {
		p.Enqueue(frame)
	}
}

func (l *Link) enqueuePeerAckFrame(frame []byte) {
	if p := l.currentPeerIngress(); p != nil {
		p.EnqueueAck(frame)
	}
}

// PeerRuntime returns a live cloudport.PeerRuntime view backed by this Link,
// remaining current across signing-key rotations.
func (l *Link) PeerRuntime() cloudport.PeerRuntime { return linkPeerRuntime{link: l} }

type linkPeerRuntime struct{ link *Link }

func (r linkPeerRuntime) Snapshot() cloudport.PeerSnapshot {
	r.link.mu.Lock()
	gen := r.link.peerGen
	id, s := r.link.identity, r.link.settings
	keys := r.link.keys
	fp := r.link.fingerprint
	tr := r.link.transport
	r.link.mu.Unlock()

	snap := cloudport.PeerSnapshot{
		Generation: gen,
		Identity: cloudport.Identity{
			AccountID: id.AccountID, MachineID: id.MachineID,
			MachineCredential: id.MachineCredential, Name: id.Name,
			RelayURL: s.RelayURL, APIBase: s.APIBase,
		},
		Fingerprint:   fp,
		AllowCommands: r.link.allowCommands(),
	}
	if keys != nil {
		snap.Keys = keys
	}
	if tr != nil {
		snap.Transport = tr
	}
	return snap
}

func (r linkPeerRuntime) PeerFrameBytesLimit() int { return adaptercloud.PeerFrameBytesLimit }
