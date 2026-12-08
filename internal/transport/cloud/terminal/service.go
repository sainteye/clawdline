// Package terminal serves signed Cloud terminal requests, frame streaming, and
// WebRTC direct carriers behind cloudport.TerminalHost without depending on
// any Cloud adapter implementation.
package terminal

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

// CloudTerminalUnverifiedRetireSecondsLimit is how long a registered connection
// pauses while its viewer's authority cannot be verified before retiring
// without a revocation notice.
const CloudTerminalUnverifiedRetireSecondsLimit = 10

// Service owns Cloud terminal connections, direct WebRTC carriers, and the
// bounded terminal ingress lanes for one Cloud link.
type Service struct {
	host               cloudport.TerminalHost
	direct             directCarrier
	terminals          terminalManager
	machineIncarnation string

	queueMu  sync.RWMutex
	requests chan cloudport.TerminalInbound
	lists    chan cloudport.TerminalInbound
	refusals chan cloudport.TerminalInbound
}

// New builds a terminal and direct-carrier service backed by host.
func New(host cloudport.TerminalHost) *Service {
	incarnation := make([]byte, 16)
	_, _ = rand.Read(incarnation)
	return &Service{
		host:               host,
		machineIncarnation: base64.RawURLEncoding.EncodeToString(incarnation),
	}
}

// NewLoopback builds a terminal service configured for local loopback ICE
// without external STUN servers (used by in-process loopback harnesses).
func NewLoopback(host cloudport.TerminalHost, api *webrtc.API) *Service {
	s := New(host)
	s.direct.loopback = true
	s.direct.noSTUN = true
	s.direct.api = api
	return s
}

func (s *Service) now() time.Time {
	if s.host != nil {
		return s.host.Now()
	}
	return time.Now()
}

func (s *Service) logf(format string, args ...any) {
	if s.host != nil {
		s.host.Logf(format, args...)
	}
}

// Start synchronously initializes the bounded terminal ingress queues and
// launches the terminal worker goroutines. Calling the returned wait function
// waits for the workers to exit, closes all direct peers and terminal
// connections, and clears the queues.
func (s *Service) Start(ctx context.Context) func() {
	requests := make(chan cloudport.TerminalInbound, CloudTerminalIngressLimit)
	lists := make(chan cloudport.TerminalInbound, CloudTerminalListIngressLimit)
	refusals := make(chan cloudport.TerminalInbound, CloudTerminalRefusalsLimit)

	s.queueMu.Lock()
	s.requests = requests
	s.lists = lists
	s.refusals = refusals
	s.queueMu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runTerminal(ctx, requests, lists, refusals)
	}()
	return func() {
		<-done
		s.closeAllDirectPeers()
		s.OnDisconnect()
		s.queueMu.Lock()
		if s.requests == requests {
			s.requests = nil
		}
		if s.lists == lists {
			s.lists = nil
		}
		if s.refusals == refusals {
			s.refusals = nil
		}
		s.queueMu.Unlock()
	}
}

// CloseMux releases the shared WebRTC UDP mux when the link stops.
func (s *Service) CloseMux() {
	s.direct.closeMux()
}

// RetireDirectPeers detaches and closes every active direct peer for a content
// key cutover.
func (s *Service) RetireDirectPeers() error {
	var closeErr error
	for _, peer := range s.direct.retireAll() {
		if peer.pc != nil {
			if err := peer.pc.Close(); err != nil && closeErr == nil {
				closeErr = err
			}
		}
	}
	return closeErr
}

// WatchesTerminal reports whether an active, unrevoked terminal connection is
// watching id.
func (s *Service) WatchesTerminal(id string) bool {
	return s.terminals.watchesTerminal(id, s.now)
}

// DirectWatching reports whether any viewer currently holds a direct carrier
// peer.
func (s *Service) DirectWatching() bool {
	return s.direct.watching()
}

// AuthenticatedKey returns the verified Ed25519 key most recently observed on
// an authenticated terminal envelope from viewer.
func (s *Service) AuthenticatedKey(viewer string) ed25519.PublicKey {
	return s.terminals.authenticatedKey(viewer)
}

// Capacity reports the terminal rail without exposing its keys or terminal
// contents to diagnostics.
func (s *Service) Capacity(name string) capacity.Reading {
	if name == capacity.CloudTerminalDirectPeers {
		return capacity.Reading{Known: true, Used: s.direct.activePeerCount()}
	}
	s.queueMu.RLock()
	reqLen, listLen, refLen := len(s.requests), len(s.lists), len(s.refusals)
	s.queueMu.RUnlock()
	return s.terminals.capacity(name, reqLen, listLen, refLen)
}
