package terminal

import (
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"

	"github.com/sainteye/clawdline/internal/domain/terminal"
)

// directCarrier owns the direct WebRTC peer table, per-viewer offer rate
// window, WebRTC API/UDP mux, and test loopback/STUN switches behind direct.mu.
// Lock order: terminals.mu -> direct.mu -> peer.mu. Never acquire terminals.mu
// while holding direct.mu, and never nest direct.mu with Link.mu.
type directCarrier struct {
	mu         sync.Mutex
	peers      map[string]*directPeer
	reserveGen map[string]uint64
	offers     map[string][]time.Time
	api        *webrtc.API
	udpMux     ice.UDPMux
	loopback   bool // tests only: two peers on one host
	noSTUN     bool // tests only: no network beyond this host
}

func (d *directCarrier) getAPI(udpPort int, publicIP string) (*webrtc.API, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.api != nil {
		return d.api, nil
	}
	se := webrtc.SettingEngine{}
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4, webrtc.NetworkTypeUDP6})
	// Detect a temporarily unreachable pair quickly. Keep its candidates
	// through Pion's normal recovery window; failed releases them permanently.
	// The independent offer timer still bounds peers that have never opened.
	se.SetICETimeouts(4*time.Second, CloudTerminalDirectICERecoverySecondsLimit*time.Second, time.Second)
	if !d.loopback {
		se.SetIPFilter(func(ip net.IP) bool { return directAddressAllowed(ip) })
	} else {
		se.SetIncludeLoopbackCandidate(true)
	}
	if udpPort != 0 {
		muxOptions := []ice.UDPMuxFromPortOption{ice.UDPMuxFromPortWithNetworks(ice.NetworkTypeUDP4)}
		if d.loopback {
			muxOptions = append(muxOptions, ice.UDPMuxFromPortWithLoopback())
		}
		mux, err := ice.NewMultiUDPMuxFromPort(udpPort, muxOptions...)
		if err != nil {
			return nil, fmt.Errorf("bind direct ICE UDP port %d: %w", udpPort, err)
		}
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
		se.SetICEUDPMux(mux)
		// EC2's public IPv4 is mapped to its private NIC. Publish the same
		// fixed port on the public host candidate, without a separate STUN
		// socket whose ephemeral port would need another ingress rule.
		se.SetNAT1To1IPs([]string{publicIP}, webrtc.ICECandidateTypeHost)
		d.udpMux = mux
	}
	d.api = webrtc.NewAPI(webrtc.WithSettingEngine(se))
	return d.api, nil
}

func (d *directCarrier) closeMux() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.udpMux != nil {
		_ = d.udpMux.Close()
		d.udpMux = nil
	}
}

func (d *directCarrier) reserveOffer(viewer string, replaceCarrier bool, gen uint64, now time.Time) (*directPeer, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.offers == nil {
		d.offers = map[string][]time.Time{}
	}
	recent := d.offers[viewer][:0]
	for _, at := range d.offers[viewer] {
		if now.Sub(at) < time.Minute {
			recent = append(recent, at)
		}
	}
	d.offers[viewer] = recent
	if len(recent) >= CloudTerminalDirectOffersPerMinuteLimit {
		return nil, terminal.Refuse(terminal.CodeBusy, "this device asked for too many direct connections this minute")
	}
	peer, held := d.peers[viewer]
	if held && (!replaceCarrier || peer == nil || !peer.carrier) {
		return nil, terminal.Refuse(terminal.CodeBusy, "this device already has a direct connection")
	}
	if !held && len(d.peers) >= CloudTerminalDirectPeersLimit {
		return nil, terminal.Refuse(terminal.CodeBusy, "this machine already serves as many direct connections as it can")
	}
	d.offers[viewer] = append(d.offers[viewer], now)
	if d.peers == nil {
		d.peers = map[string]*directPeer{}
	}
	if d.reserveGen == nil {
		d.reserveGen = map[string]uint64{}
	}
	d.peers[viewer] = nil // reserved while the answer is made
	d.reserveGen[viewer] = gen
	return peer, nil
}

func (d *directCarrier) installPeer(viewer string, gen uint64, peer *directPeer) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if existing, reserved := d.peers[viewer]; !reserved || existing != nil || d.reserveGen[viewer] != gen {
		return false
	}
	d.peers[viewer] = peer
	delete(d.reserveGen, viewer)
	return true
}

func (d *directCarrier) releaseReservation(viewer string, gen uint64) {
	d.mu.Lock()
	if peer, ok := d.peers[viewer]; ok && peer == nil && d.reserveGen[viewer] == gen {
		delete(d.peers, viewer)
		delete(d.reserveGen, viewer)
	}
	d.mu.Unlock()
}

func (d *directCarrier) peer(viewer string) *directPeer {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.peers[viewer]
}

func (d *directCarrier) hasViewer(viewer string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.peers[viewer]
	return ok
}

func (d *directCarrier) peerCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.peers)
}

func (d *directCarrier) moveOwner(viewer, connection string) {
	d.mu.Lock()
	if peer := d.peers[viewer]; peer != nil {
		peer.mu.Lock()
		if !peer.carrier {
			peer.owner = connection
		}
		peer.mu.Unlock()
	}
	d.mu.Unlock()
}

func (d *directCarrier) removeIfMatch(peer *directPeer) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.peers[peer.viewer] == peer {
		delete(d.peers, peer.viewer)
		return true
	}
	return false
}

func (d *directCarrier) snapshotPeers(carriersOnly bool) []*directPeer {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]*directPeer, 0, len(d.peers))
	for _, peer := range d.peers {
		if peer == nil {
			continue
		}
		if carriersOnly && !peer.carrier {
			continue
		}
		out = append(out, peer)
	}
	return out
}

func (d *directCarrier) drainPeers() []*directPeer {
	d.mu.Lock()
	defer d.mu.Unlock()
	peers := make([]*directPeer, 0, len(d.peers))
	for viewer, peer := range d.peers {
		if peer != nil {
			peers = append(peers, peer)
		} else {
			delete(d.peers, viewer)
			delete(d.reserveGen, viewer)
		}
	}
	return peers
}

func (d *directCarrier) watching() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.peers) > 0
}

func (d *directCarrier) activePeerCount() int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	var used int64
	for _, p := range d.peers {
		if p != nil {
			used++
		}
	}
	return used
}

// retireAll marks every active direct peer closed and clears the peer table
// under directCarrier.mu, returning the detached peers so the caller can close
// their underlying PeerConnections without holding the lock.
func (d *directCarrier) retireAll() []*directPeer {
	d.mu.Lock()
	defer d.mu.Unlock()
	peers := make([]*directPeer, 0, len(d.peers))
	for viewer, peer := range d.peers {
		if peer != nil {
			peer.mu.Lock()
			peer.closed = true
			peer.open = false
			if peer.partTimer != nil {
				peer.partTimer.Stop()
				peer.partTimer = nil
			}
			peer.mu.Unlock()
			peers = append(peers, peer)
		}
		delete(d.peers, viewer)
		delete(d.reserveGen, viewer)
	}
	return peers
}

// withLockedPeerViewers runs fn while holding directCarrier.mu, passing the
// viewer IDs currently present in the direct peer table (including pending
// offer reservations). Callers that hold terminals.mu must acquire terminals.mu
// before calling this helper so lock order stays terminals.mu -> directCarrier.mu.
func (d *directCarrier) withLockedPeerViewers(fn func(hasViewer func(string) bool)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fn(func(viewer string) bool {
		_, ok := d.peers[viewer]
		return ok
	})
}
