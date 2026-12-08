package peer

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/cloudkeys"
	"github.com/sainteye/clawdline/internal/adapters/peerstore"
	peercontract "github.com/sainteye/clawdline/internal/domain/agenthandoff"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
)

type recordingTransport struct {
	mu          sync.Mutex
	starts      [][]byte
	events      [][]byte
	probes      [][]byte
	peers       [][]byte
	discoveries [][]byte
}

func (r *recordingTransport) PublishPeer(frame []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.peers = append(r.peers, append([]byte(nil), frame...))
	return nil
}
func (r *recordingTransport) PublishPeerTaskStart(frame []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.starts = append(r.starts, append([]byte(nil), frame...))
	return nil
}
func (r *recordingTransport) PublishPeerTaskProbe(frame []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.probes = append(r.probes, append([]byte(nil), frame...))
	return nil
}
func (r *recordingTransport) PublishPeerTaskEvent(frame []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, append([]byte(nil), frame...))
	return nil
}
func (r *recordingTransport) PublishPeerDiscovery(frame []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.discoveries = append(r.discoveries, append([]byte(nil), frame...))
	return nil
}

type mutablePeerRuntime struct {
	mu   sync.Mutex
	snap cloudport.PeerSnapshot
}

func (r *mutablePeerRuntime) Snapshot() cloudport.PeerSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snap
}
func (r *mutablePeerRuntime) PeerFrameBytesLimit() int { return 1 << 20 }

type stubPeerAccount struct {
	sourceFP    string
	onAuthorize func()
}

func (a *stubPeerAccount) PeerMachines(context.Context, string) ([]peercontract.PeerMachine, error) {
	return nil, nil
}
func (a *stubPeerAccount) StartPeerPair(context.Context, string, peercontract.PeerPairStart) (peercontract.PeerPair, error) {
	return peercontract.PeerPair{}, nil
}
func (a *stubPeerAccount) GetPeerPair(context.Context, string, string) (peercontract.PeerPair, error) {
	return peercontract.PeerPair{}, nil
}
func (a *stubPeerAccount) AcceptPeerPair(context.Context, string, string, peercontract.PeerPairAccept) (peercontract.PeerPair, error) {
	return peercontract.PeerPair{}, nil
}
func (a *stubPeerAccount) RevokePeerPair(context.Context, string, string) error { return nil }
func (a *stubPeerAccount) CreatePeerGrant(context.Context, string, peercontract.PeerGrantCreate) (peercontract.PeerGrant, error) {
	return peercontract.PeerGrant{}, nil
}
func (a *stubPeerAccount) GetPeerGrant(context.Context, string, string) (peercontract.PeerGrant, error) {
	return peercontract.PeerGrant{}, nil
}
func (a *stubPeerAccount) RevokePeerGrant(context.Context, string, string) error { return nil }
func (a *stubPeerAccount) AuthorizePeer(context.Context, string, peercontract.Request, string) (peercontract.PeerAuthorization, error) {
	return peercontract.PeerAuthorization{}, nil
}
func (a *stubPeerAccount) AuthorizePeerTaskStart(_ context.Context, _ string, start peercontract.TaskStart, sourcePub string) (peercontract.PeerTaskStartAuthorization, error) {
	if a.onAuthorize != nil {
		a.onAuthorize()
	}
	return peercontract.PeerTaskStartAuthorization{
		Authorized: true, PairID: start.PairID, SourcePublicKey: sourcePub,
		SourceKeyFingerprint: a.sourceFP, TargetMachineID: start.TargetMachineID,
	}, nil
}

func setupResendFixture(t *testing.T) (*Service, *mutablePeerRuntime, *recordingTransport, *stubPeerAccount, peercontract.Pair, *peerstore.Store) {
	t.Helper()
	dir := t.TempDir()
	keys, err := cloudkeys.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	sourceKey, err := domaincloud.LoadOrCreateDeviceKey(keys, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	targetKey, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sourceX, _ := ecdh.X25519().NewPrivateKey([]byte(strings.Repeat("c", 32)))
	targetX, _ := ecdh.X25519().NewPrivateKey([]byte(strings.Repeat("d", 32)))
	now := time.Now().UTC()
	pair := peercontract.Pair{
		ID: "pair-1", AccountID: "acct-1",
		SourceMachineID: "mac-src", TargetMachineID: "mac-dst",
		SourcePublicKey:     base64.StdEncoding.EncodeToString(sourceKey.PublicKey()),
		TargetPublicKey:     base64.StdEncoding.EncodeToString(targetKey.PublicKey()),
		SourceFingerprint:   sourceKey.Fingerprint(),
		TargetFingerprint:   targetKey.Fingerprint(),
		SourceEncryptionKey: base64.StdEncoding.EncodeToString(sourceX.PublicKey().Bytes()),
		TargetEncryptionKey: base64.StdEncoding.EncodeToString(targetX.PublicKey().Bytes()),
		LocalPrivateKey:     sourceX.Bytes(),
		ExpiresAt:           now.Add(2 * time.Hour),
	}
	transcript := peercontract.PairTranscript{
		PairID: pair.ID, SourceMachineID: pair.SourceMachineID, TargetMachineID: pair.TargetMachineID,
		SourcePublicKey: pair.SourcePublicKey, TargetPublicKey: pair.TargetPublicKey,
		SourceFingerprint: pair.SourceFingerprint, TargetFingerprint: pair.TargetFingerprint,
		SourceEncryptionKey: pair.SourceEncryptionKey, TargetEncryptionKey: pair.TargetEncryptionKey,
	}
	pair.SourceSignature = peercontract.SignOffer(transcript, ed25519.NewKeyFromSeed(sourceKey.Seed()))
	transcript.SourceOfferSignature = pair.SourceSignature
	pair.TargetSignature = peercontract.SignAcceptance(transcript, ed25519.NewKeyFromSeed(targetKey.Seed()))

	st, err := peerstore.Open(keys.Dir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.PinPair(context.Background(), pair, "mac-src", pair.TargetFingerprint); err != nil {
		t.Fatal(err)
	}
	tr := &recordingTransport{}
	rt := &mutablePeerRuntime{
		snap: cloudport.PeerSnapshot{
			Generation: 1,
			Identity: cloudport.Identity{
				AccountID: "acct-1", MachineID: "mac-src", MachineCredential: "cred", APIBase: "https://api.example",
			},
			Keys: keys, Fingerprint: sourceKey.Fingerprint(), Transport: tr, AllowCommands: true,
		},
	}
	acct := &stubPeerAccount{sourceFP: pair.SourceFingerprint}
	svc := New(rt, cloudport.PeerHooks{
		AdmitTarget: func(context.Context, string, string, string) error { return nil },
		Now:         time.Now,
	}, func(d string) (cloudport.PeerStore, error) { return peerstore.Open(d) },
		func(string) cloudport.PeerAccountClient { return acct })
	return svc, rt, tr, acct, pair, st
}

func sampleTaskStart(pairID string, body []byte) peercontract.TaskStart {
	sum := sha256.Sum256(body)
	return peercontract.TaskStart{
		TaskID: "c6000001-0000-4000-8000-000000000001", RequestID: "req-1", PairID: pairID,
		Source: peercontract.Endpoint{
			MachineID: "mac-src", SessionID: "sess-src", ExecutionGeneration: strings.Repeat("1", 32),
		},
		TargetMachineID: "mac-dst", TargetProjectID: "proj-1",
		BodyDigest: hex.EncodeToString(sum[:]),
	}
}

func TestPublishTaskStartResendRechecksCloudSwitchAndRotationBeforeSend(t *testing.T) {
	ctx := context.Background()
	body := []byte(`{"assistant":"claude","title":"test task","instructions":"do work"}`)

	t.Run("cloud disabled during resend stops write", func(t *testing.T) {
		svc, rt, tr, acct, pair, st := setupResendFixture(t)
		start := sampleTaskStart(pair.ID, body)
		if err := st.SaveTaskStartOutbox(ctx, peercontract.TaskStartOutboxItem{
			Start: start, Frame: []byte(`{"type":"peer_task_start_publish"}`),
			RelayAccepted: "unknown", RelayDelivered: "unknown", At: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		acct.onAuthorize = func() {
			rt.mu.Lock()
			rt.snap.AllowCommands = false
			rt.mu.Unlock()
		}
		if _, err := svc.PublishTaskStart(ctx, start, body); err == nil {
			t.Fatal("resend succeeded after Cloud was disabled")
		}
		if len(tr.starts) != 0 {
			t.Fatalf("retired/disabled write occurred: %d frames", len(tr.starts))
		}
	})

	t.Run("signing key rotation during resend refuses retired transport", func(t *testing.T) {
		svc, rt, tr, acct, pair, st := setupResendFixture(t)
		start := sampleTaskStart(pair.ID, body)
		if err := st.SaveTaskStartOutbox(ctx, peercontract.TaskStartOutboxItem{
			Start: start, Frame: []byte(`{"type":"peer_task_start_publish"}`),
			RelayAccepted: "unknown", RelayDelivered: "unknown", At: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		acct.onAuthorize = func() {
			rt.mu.Lock()
			rt.snap.Generation++
			rt.mu.Unlock()
		}
		_, err := svc.PublishTaskStart(ctx, start, body)
		if err == nil || err.Error() != "peer_runtime_rotated" {
			t.Fatalf("rotation error = %v, want peer_runtime_rotated", err)
		}
		if len(tr.starts) != 0 {
			t.Fatalf("wrote to retired transport after rotation: %d frames", len(tr.starts))
		}
	})
}

func TestPublishTaskEventResendChecksEmptyFrameSessionGenerationAndSwitch(t *testing.T) {
	ctx := context.Background()
	startBody := []byte(`{"assistant":"claude","title":"test task","instructions":"do work"}`)
	evBody := []byte(`{"text":"update"}`)
	evSum := sha256.Sum256(evBody)

	makeEvent := func(pairID string) peercontract.TaskEvent {
		return peercontract.TaskEvent{
			Start: sampleTaskStart(pairID, startBody), RequestID: "ev-req-1", Kind: peercontract.TaskEventMessage,
			Sender:     peercontract.Endpoint{MachineID: "mac-src", SessionID: "sess-src", ExecutionGeneration: strings.Repeat("1", 32)},
			Recipient:  peercontract.Endpoint{MachineID: "mac-dst", SessionID: "sess-dst", ExecutionGeneration: strings.Repeat("2", 32)},
			BodyDigest: hex.EncodeToString(evSum[:]),
		}
	}

	t.Run("missing outbox frame preserves error code", func(t *testing.T) {
		svc, _, tr, _, pair, _ := setupResendFixture(t)
		ev := makeEvent(pair.ID)
		origOpen := svc.openStore
		svc.openStore = func(dir string) (cloudport.PeerStore, error) {
			base, err := origOpen(dir)
			if err != nil {
				return nil, err
			}
			return &emptyFrameStore{PeerStore: base, record: peercontract.TaskEventRecord{Event: ev, Direction: "out"}}, nil
		}
		err := svc.PublishTaskEvent(ctx, ev, evBody)
		if err == nil || err.Error() != "peer_task_event_outbox_missing" {
			t.Fatalf("empty frame err = %v, want peer_task_event_outbox_missing", err)
		}
		if len(tr.events) != 0 {
			t.Fatal("empty frame wrote to transport")
		}
	})

	t.Run("sender generation invalidated after lookup stops resend", func(t *testing.T) {
		svc, _, tr, _, pair, st := setupResendFixture(t)
		ev := makeEvent(pair.ID)
		if err := st.SaveTaskEvent(ctx, peercontract.TaskEventRecord{
			Event: ev, Direction: "out", Frame: []byte(`{"type":"peer_task_event_publish"}`),
			RelayDelivered: "unknown", At: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		var calls atomic.Int32
		svc.hooks.AdmitTarget = func(context.Context, string, string, string) error {
			if calls.Add(1) >= 2 {
				return errors.New("session_generation_replaced")
			}
			return nil
		}
		if err := svc.PublishTaskEvent(ctx, ev, evBody); err == nil {
			t.Fatal("resend ignored replaced sender session generation")
		}
		if len(tr.events) != 0 {
			t.Fatal("stale sender generation wrote to transport")
		}
	})

	t.Run("cloud disabled after lookup stops resend", func(t *testing.T) {
		svc, rt, tr, acct, pair, st := setupResendFixture(t)
		ev := makeEvent(pair.ID)
		if err := st.SaveTaskEvent(ctx, peercontract.TaskEventRecord{
			Event: ev, Direction: "out", Frame: []byte(`{"type":"peer_task_event_publish"}`),
			RelayDelivered: "unknown", At: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
		acct.onAuthorize = func() {
			rt.mu.Lock()
			rt.snap.AllowCommands = false
			rt.mu.Unlock()
		}
		if err := svc.PublishTaskEvent(ctx, ev, evBody); err == nil {
			t.Fatal("resend ignored Cloud switch off")
		}
		if len(tr.events) != 0 {
			t.Fatal("disabled Cloud wrote to transport")
		}
	})
}

type emptyFrameStore struct {
	cloudport.PeerStore
	record peercontract.TaskEventRecord
}

func (e *emptyFrameStore) TaskEventByRequest(context.Context, string) (peercontract.TaskEventRecord, error) {
	return e.record, nil
}

func TestServiceStartInstallsQueuesSynchronouslyAndClearsOnStop(t *testing.T) {
	keys, err := cloudkeys.Open(filepath.Join(t.TempDir(), "keys"))
	if err != nil {
		t.Fatal(err)
	}
	probeHandled := make(chan struct{}, 1)
	rt := &mutablePeerRuntime{
		snap: cloudport.PeerSnapshot{
			Generation: 1,
			Identity:   cloudport.Identity{MachineID: "mac-src"},
			Keys:       keys,
			Transport:  &recordingTransport{},
		},
	}
	svc := New(rt, cloudport.PeerHooks{
		AdmitTarget: func(context.Context, string, string, string) error { return nil },
		Now:         time.Now,
	}, func(dir string) (cloudport.PeerStore, error) {
		select {
		case probeHandled <- struct{}{}:
		default:
		}
		return peerstore.Open(dir)
	}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	wait := svc.Start(ctx)
	// Immediately active with zero sleep; an inbound frame arriving right after
	// Start must not be dropped.
	if _, active := svc.IngressUsage(); !active {
		cancel()
		wait()
		t.Fatal("Start returned before peer queues were installed")
	}
	probeFrame, _ := json.Marshal(map[string]any{
		"type": "peer_task_probe_envelope",
		"probe": peercontract.TaskProbe{
			Kind:  peercontract.TaskProbeChallenge,
			Start: sampleTaskStart("pair-1", []byte("body")),
		},
	})
	svc.Enqueue(probeFrame)
	select {
	case <-probeHandled:
	case <-time.After(2 * time.Second):
		cancel()
		wait()
		t.Fatal("synchronously enqueued probe frame was dropped before worker saw it")
	}
	cancel()
	wait()
	if _, active := svc.IngressUsage(); active {
		t.Fatal("stopped peer service left stale queues installed")
	}
}
