// Package peer implements machine-to-machine peer messaging, task start/event
// relays, discovery, and pair/grant control over the Cloud transport ports.
// Only a locally pinned, doubly signed machine pair may establish a principal.
package peer

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"time"

	peercontract "github.com/sainteye/clawdline/internal/domain/agenthandoff"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

const (
	PeerIngressLimit          = 16
	PeerAckIngressLimit       = 16
	PeerTaskStartIngressLimit = 16
	PeerProbeIngressLimit     = 16
)

const defaultTaskNoticeEvery = 10 * time.Second

type pendingTaskProof struct {
	challenge peercontract.TaskProbe
	reply     chan peercontract.TaskProbe
}

type pendingDiscovery struct {
	query peercontract.Discovery
	reply chan []byte
}

// Service owns all machine-peer inbound workers, outbound publishing, pair/grant
// control, and discovery state without touching adapters directly.
type Service struct {
	runtime     cloudport.PeerRuntime
	hooks       cloudport.PeerHooks
	openStore   cloudport.PeerStoreOpener
	openAccount cloudport.PeerAccountOpener
	noticeEvery time.Duration

	mu          sync.Mutex
	requests    chan []byte
	acks        chan []byte
	taskStarts  chan []byte
	taskProbes  chan []byte
	taskPending map[string]pendingTaskProof
	discovery   map[string]pendingDiscovery
}

var _ cloudport.PeerIngress = (*Service)(nil)

func New(runtime cloudport.PeerRuntime, hooks cloudport.PeerHooks,
	openStore cloudport.PeerStoreOpener, openAccount cloudport.PeerAccountOpener) *Service {
	if hooks.Now == nil {
		hooks.Now = time.Now
	}
	return &Service{
		runtime: runtime, hooks: hooks, openStore: openStore,
		openAccount: openAccount, noticeEvery: defaultTaskNoticeEvery,
	}
}

func (s *Service) logf(format string, args ...any) {
	if s.hooks.Log != nil {
		s.hooks.Log(format, args...)
	}
}

func (s *Service) now() time.Time {
	if s.hooks.Now != nil {
		return s.hooks.Now()
	}
	return time.Now()
}

// IngressUsage measures the fuller of the work, ack, task-start, probe, and
// discovery queues. Each has the same registered capacity and refuses when full.
func (s *Service) IngressUsage() (int, bool) {
	s.mu.Lock()
	requests, acks, starts, probes, pending := s.requests, s.acks, s.taskStarts, s.taskProbes, len(s.discovery)
	s.mu.Unlock()
	if requests == nil || acks == nil || starts == nil || probes == nil {
		return 0, false
	}
	return max(len(requests), len(acks), len(starts), len(probes), pending), true
}

func (s *Service) Enqueue(frame []byte) {
	if s.runtime == nil || len(frame) > s.runtime.PeerFrameBytesLimit() {
		return
	}
	var header struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(frame, &header) != nil {
		return
	}
	s.mu.Lock()
	queue := s.requests
	switch header.Type {
	case "peer_task_start_envelope":
		queue = s.taskStarts
	case "peer_task_probe_envelope":
		queue = s.taskProbes
	}
	s.mu.Unlock()
	if queue == nil {
		return
	}
	select {
	case queue <- append([]byte(nil), frame...):
	default:
		s.logf("cloud peer: inbound queue full; frame outcome unknown")
	}
}

func (s *Service) EnqueueAck(frame []byte) {
	if s.runtime == nil || len(frame) > s.runtime.PeerFrameBytesLimit() {
		return
	}
	s.mu.Lock()
	acks := s.acks
	s.mu.Unlock()
	if acks == nil {
		return
	}
	select {
	case acks <- append([]byte(nil), frame...):
	default:
		s.logf("cloud peer: ack queue full; relay delivery outcome unknown")
	}
}

func (s *Service) Start(ctx context.Context) func() {
	requests := make(chan []byte, PeerIngressLimit)
	acks := make(chan []byte, PeerAckIngressLimit)
	starts := make(chan []byte, PeerTaskStartIngressLimit)
	probes := make(chan []byte, PeerProbeIngressLimit)
	s.mu.Lock()
	s.requests, s.acks, s.taskStarts, s.taskProbes = requests, acks, starts, probes
	s.taskPending = make(map[string]pendingTaskProof)
	s.mu.Unlock()

	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); s.runPeer(ctx, requests, acks) }()
	go func() { defer wg.Done(); s.runQueue(ctx, starts, 180*time.Second, s.receivePeerTaskStart) }()
	go func() { defer wg.Done(); s.runQueue(ctx, probes, 8*time.Second, s.receivePeerTaskProbe) }()
	go func() { defer wg.Done(); s.runTaskNotices(ctx) }()
	return func() {
		wg.Wait()
		s.mu.Lock()
		if s.requests == requests {
			s.requests = nil
		}
		if s.acks == acks {
			s.acks = nil
		}
		if s.taskStarts == starts {
			s.taskStarts = nil
		}
		if s.taskProbes == probes {
			s.taskProbes = nil
		}
		s.mu.Unlock()
	}
}

func (s *Service) Run(ctx context.Context) {
	s.Start(ctx)()
}

func (s *Service) runQueue(ctx context.Context, ch <-chan []byte, timeout time.Duration, fn func(context.Context, []byte)) {
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-ch:
			reqCtx, cancel := context.WithTimeout(ctx, timeout)
			fn(reqCtx, frame)
			cancel()
		}
	}
}

func (s *Service) runPeer(ctx context.Context, requests, acks <-chan []byte) {
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-requests:
			reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			var header struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(frame, &header) == nil && header.Type == "peer_task_event_envelope" {
				s.receivePeerTaskEvent(reqCtx, frame)
			} else if header.Type == "peer_discovery_envelope" {
				s.receiveDiscovery(reqCtx, frame)
			} else {
				s.receivePeer(reqCtx, frame)
			}
			cancel()
		case frame := <-acks:
			s.recordPeerAck(ctx, frame)
		}
	}
}

func (s *Service) openPeerStore() (cloudport.PeerStore, error) {
	if s.runtime == nil || s.openStore == nil {
		return nil, peercontract.ErrRecordNotFound
	}
	keys := s.runtime.Snapshot().Keys
	if keys == nil {
		return nil, peercontract.ErrRecordNotFound
	}
	return s.openStore(keys.Dir())
}

func (s *Service) accountClient(apiBase string) cloudport.PeerAccountClient {
	if s.openAccount == nil || apiBase == "" {
		return nil
	}
	return s.openAccount(apiBase)
}

func (s *Service) activeOutbound() (cloudport.PeerSnapshot, bool) {
	if s.runtime == nil || s.hooks.AdmitTarget == nil {
		return cloudport.PeerSnapshot{}, false
	}
	snap := s.runtime.Snapshot()
	return snap, snap.AllowCommands && snap.Keys != nil && snap.Transport != nil
}

func (s *Service) transportForSend(gen uint64) (cloudport.PeerTransport, error) {
	if s.runtime == nil {
		return nil, errors.New("peer_send_unavailable")
	}
	cur := s.runtime.Snapshot()
	if !cur.AllowCommands || cur.Transport == nil {
		return nil, errors.New("peer_send_unavailable")
	}
	if cur.Generation != gen {
		return nil, errors.New("peer_runtime_rotated")
	}
	return cur.Transport, nil
}

func (s *Service) pairActive(pair peercontract.Pair, sourceMachineID, targetMachineID string) bool {
	return pair.SourceMachineID == sourceMachineID && pair.TargetMachineID == targetMachineID &&
		pair.TargetSignature != "" && pair.RevokedAt.IsZero() && s.now().Before(pair.ExpiresAt)
}

func pairKeys(pair peercontract.Pair) peercontract.PairKeys {
	return peercontract.PairKeys{
		PairID: pair.ID, SourceMachineID: pair.SourceMachineID, TargetMachineID: pair.TargetMachineID,
		SourceEncryptionKey: pair.SourceEncryptionKey, TargetEncryptionKey: pair.TargetEncryptionKey,
	}
}

func decodePairCrypto(publicB64 string, localPrivate []byte) (ed25519.PublicKey, *ecdh.PrivateKey, error) {
	signer, err := base64.StdEncoding.Strict().DecodeString(publicB64)
	if err != nil || len(signer) != ed25519.PublicKeySize {
		return nil, nil, errors.New("peer_signer_invalid")
	}
	priv, err := ecdh.X25519().NewPrivateKey(localPrivate)
	if err != nil {
		return nil, nil, err
	}
	return ed25519.PublicKey(signer), priv, nil
}

func requireSigningKey(keys cloudport.KeySource, fingerprint string) (domaincloud.DeviceKey, error) {
	key, found, err := keys.DeviceKey()
	if err != nil || !found || !key.Valid() || key.Fingerprint() != fingerprint {
		return domaincloud.DeviceKey{}, errors.New("peer_signer_changed")
	}
	return key, nil
}
