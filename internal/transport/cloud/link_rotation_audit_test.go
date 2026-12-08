package cloud

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
)

type rotationAuditBackend struct {
	testLinkBackend
	mu           sync.Mutex
	epoch        int
	fingerprint  string
	newTransport func(cloudport.TransportOptions) cloudport.WireTransport
}

func (b *rotationAuditBackend) LoadIdentity(string) (cloudport.Identity, bool, error) {
	return cloudport.Identity{AccountID: "account", MachineID: "machine", MachineCredential: "fixture"}, true, nil
}

func (b *rotationAuditBackend) CheckEnvironment(cloudport.Identity, cloudport.Settings) error {
	return nil
}

func (b *rotationAuditBackend) NewRoster(string, string, func() time.Time) cloudport.Roster {
	return rotationAuditRoster{}
}

func (b *rotationAuditBackend) NewTransport(opts cloudport.TransportOptions) (cloudport.WireTransport, error) {
	return b.newTransport(opts), nil
}

func (b *rotationAuditBackend) RotateMachineKey(_ context.Context, _, _, _ string, _ ed25519.PublicKey, fingerprint string) (cloudport.RotatedMachineKey, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.epoch++
	b.fingerprint = fingerprint
	return cloudport.RotatedMachineKey{KeyEpoch: b.epoch}, nil
}

type rotationAuditRoster struct{ cloudport.Roster }

func (rotationAuditRoster) Refresh(context.Context) error    { return nil }
func (rotationAuditRoster) Readable() (bool, error)          { return true, nil }
func (rotationAuditRoster) Devices() []cloudport.RosterEntry { return nil }

type rotationAuditTransport struct {
	cloudport.WireTransport
	signer  string
	epoch   *domaincloud.KeyEpoch
	started chan struct{}
	ready   chan struct{}
	stopped chan struct{}
}

func newRotationAuditTransport(opts cloudport.TransportOptions) *rotationAuditTransport {
	return &rotationAuditTransport{
		signer:  opts.Signer.Fingerprint(),
		epoch:   opts.KeyEpoch,
		started: make(chan struct{}),
		ready:   make(chan struct{}),
		stopped: make(chan struct{}),
	}
}

func (t *rotationAuditTransport) Ready() <-chan struct{} { return t.ready }
func (t *rotationAuditTransport) Raw() any               { return t }
func (t *rotationAuditTransport) State() string          { return cloudport.StateIdle }
func (t *rotationAuditTransport) Status() cloudport.TransportStatus {
	return cloudport.TransportStatus{}
}
func (t *rotationAuditTransport) Run(ctx context.Context) error {
	close(t.started)
	defer close(t.stopped)
	<-ctx.Done()
	return ctx.Err()
}

type rotationAuditKeys struct {
	cloudport.KeyStore
	mu         sync.Mutex
	beforeSave func() error
}

func (k *rotationAuditKeys) SaveDeviceKey(key domaincloud.DeviceKey) error {
	k.mu.Lock()
	hook := k.beforeSave
	k.mu.Unlock()
	if hook != nil {
		if err := hook(); err != nil {
			return err
		}
	}
	return k.KeyStore.SaveDeviceKey(key)
}

func rotationAuditSettings(string, ...string) cloudport.SettingsReader {
	return func() (cloudport.Settings, error) {
		return cloudport.Settings{Enabled: true, APIBase: "https://api.example", RelayURL: "wss://relay.example"}, nil
	}
}

func openRotationAuditLink(t *testing.T, b *rotationAuditBackend, mutate func(*LinkOptions)) (*Link, *rotationAuditKeys) {
	t.Helper()
	dir := t.TempDir()
	store, err := testOpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	keys := &rotationAuditKeys{KeyStore: store}
	opts := LinkOptions{
		Dir:          dir,
		Backend:      b,
		OpenSettings: rotationAuditSettings,
		OpenKeys:     func(string, ...string) (cloudport.KeyStore, error) { return keys, nil },
	}
	if mutate != nil {
		mutate(&opts)
	}
	link, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := link.OpenFailure(); err != nil {
		t.Fatal(err)
	}
	return link, keys
}

func TestTwoConfirmedRotationsPreserveNewestDiskKey(t *testing.T) {
	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			return newRotationAuditTransport(opts)
		},
	}
	link, keys := openRotationAuditLink(t, b, nil)

	firstSaveWaiting := make(chan struct{})
	continueFirstSave := make(chan struct{})
	resume := sync.OnceFunc(func() { close(continueFirstSave) })
	defer resume()

	var entry sync.Mutex
	blocked := false
	keys.beforeSave = func() error {
		entry.Lock()
		shouldWait := !blocked
		blocked = true
		entry.Unlock()
		if shouldWait {
			close(firstSaveWaiting)
			<-continueFirstSave
		}
		return nil
	}

	type rotRes struct {
		out RotationOutcome
		err error
	}
	firstResult := make(chan rotRes, 1)
	go func() {
		out, err := link.RotateSigningKey(context.Background(), true)
		firstResult <- rotRes{out, err}
	}()
	<-firstSaveWaiting

	secondResult := make(chan rotRes, 1)
	go func() {
		out, err := link.RotateSigningKey(context.Background(), true)
		secondResult <- rotRes{out, err}
	}()

	// Let the second rotation queue on rotateMu, then release the first save.
	time.Sleep(15 * time.Millisecond)
	resume()

	first := <-firstResult
	if first.err != nil {
		t.Fatalf("first rotation failed: %v", first.err)
	}
	second := <-secondResult
	if second.err != nil {
		t.Fatalf("second rotation failed: %v", second.err)
	}
	if first.out.KeyEpoch != 2 || second.out.KeyEpoch != 3 {
		t.Fatalf("unexpected epochs: first=%d second=%d", first.out.KeyEpoch, second.out.KeyEpoch)
	}
	if second.out.Previous != first.out.Fingerprint {
		t.Fatalf("second.Previous=%q want first.Fingerprint=%q", second.out.Previous, first.out.Fingerprint)
	}
	key, found, err := keys.DeviceKey()
	if err != nil || !found {
		t.Fatalf("disk key: found=%t err=%v", found, err)
	}
	b.mu.Lock()
	latestFP := b.fingerprint
	b.mu.Unlock()
	if key.Fingerprint() != second.out.Fingerprint || key.Fingerprint() != latestFP {
		t.Fatalf("disk key %q != latest account key %q (second=%q)", key.Fingerprint(), latestFP, second.out.Fingerprint)
	}

	// Verify a persistence failure after control-plane CAS surfaces in Status().LastError.
	keys.mu.Lock()
	keys.beforeSave = func() error { return errors.New("disk read-only") }
	keys.mu.Unlock()
	if _, err := link.RotateSigningKey(context.Background(), true); err == nil {
		t.Fatal("expected SaveDeviceKey error")
	}
	if got := link.Status().LastError; !strings.Contains(got, "disk read-only") {
		t.Fatalf("Status().LastError = %q, want disk read-only surfaced", got)
	}
}

func TestRewireKeepsLatestConfirmedSigner(t *testing.T) {
	var mu sync.Mutex
	var sockets []*rotationAuditTransport
	rebuildLoaded := make(chan struct{})
	continueRebuild := make(chan struct{})
	thirdCreated := make(chan *rotationAuditTransport, 1)
	resume := sync.OnceFunc(func() { close(continueRebuild) })
	defer resume()

	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			tr := newRotationAuditTransport(opts)
			mu.Lock()
			sockets = append(sockets, tr)
			n := len(sockets)
			mu.Unlock()
			switch n {
			case 2:
				close(rebuildLoaded)
				<-continueRebuild
			case 3:
				thirdCreated <- tr
			}
			return tr
		},
	}
	link, _ := openRotationAuditLink(t, b, nil)
	initial := sockets[0]

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- link.Run(ctx) }()
	<-initial.started

	first, err := link.RotateSigningKey(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if !first.Reconnected {
		t.Fatal("first rotation while running should report Reconnected=true")
	}
	<-rebuildLoaded

	// Second rotation completes while wire() is mid-flight building generation 2.
	second, err := link.RotateSigningKey(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if !second.Reconnected {
		t.Fatal("second rotation during rewire should report Reconnected=true")
	}
	resume()

	var latest *rotationAuditTransport
	select {
	case latest = <-thirdCreated:
	case <-time.After(3 * time.Second):
		t.Fatal("wire did not rebuild for the second confirmed rotation")
	}
	select {
	case <-latest.started:
	case <-time.After(3 * time.Second):
		t.Fatal("latest transport never started")
	}
	if got := link.Fingerprint(); got != second.Fingerprint {
		t.Fatalf("installed signer %q != second rotation %q (first=%q)", got, second.Fingerprint, first.Fingerprint)
	}
	if latest.signer != second.Fingerprint {
		t.Fatalf("running transport signer %q != second rotation %q", latest.signer, second.Fingerprint)
	}
	select {
	case <-sockets[1].started:
		t.Fatal("stale generation 2 transport should never have started")
	default:
	}

	cancel()
	<-done
}

func TestSigningRewirePreservesAdvancedContentKeyEpoch(t *testing.T) {
	var mu sync.Mutex
	var sockets []*rotationAuditTransport
	rebuildPaused := make(chan struct{})
	resumeRebuild := make(chan struct{})
	resume := sync.OnceFunc(func() { close(resumeRebuild) })
	defer resume()

	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			tr := newRotationAuditTransport(opts)
			mu.Lock()
			sockets = append(sockets, tr)
			n := len(sockets)
			mu.Unlock()
			if n == 2 {
				close(rebuildPaused)
				<-resumeRebuild
			}
			return tr
		},
	}

	rekey := &enrollment.RekeyController{RosterDeadline: time.Second}
	var bindHost sync.Once
	link, keys := openRotationAuditLink(t, b, func(o *LinkOptions) {
		o.ContentKeyRuntime = true
		o.OnContentEpoch = func(host cloudport.RekeyHost) (func([]byte) error, func(domaincloud.RevocationIntent) error, *sync.Mutex) {
			bindHost.Do(func() { rekey.Host = host })
			return rekey.EnqueueRekey, rekey.ResumeRevocation, &rekey.Mu
		}
	})

	// Pin an active viewer so RevokeViewer rotates the content-key epoch from 1 -> 2.
	viewerPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := link.pinned.Pin(link.identity.AccountID, domaincloud.PinnedDevice{
		DeviceID: "dev_viewer_1", PublicKey: base64.StdEncoding.EncodeToString(viewerPub),
		Fingerprint: "fp-viewer", PairedAt: time.Now().Unix(), Scope: domaincloud.ScopeOperate,
	}); err != nil {
		t.Fatal(err)
	}

	// Start a signing-key rewire in the background and pause inside NewTransport.
	wireErr := make(chan error, 1)
	go func() { wireErr <- link.wire() }()
	<-rebuildPaused

	// Complete a content-key revocation while signing-key rewire is in flight.
	changed, err := rekey.RevokeViewer("dev_viewer_1")
	if err != nil || !changed {
		t.Fatalf("RevokeViewer changed=%t err=%v", changed, err)
	}
	resume()
	if err := <-wireErr; err != nil {
		t.Fatalf("wire failed: %v", err)
	}

	diskState, err := keys.RecoverContentKey()
	if err != nil {
		t.Fatal(err)
	}
	gen := link.currentGeneration()
	liveState, err := gen.contentEpoch.Current()
	if err != nil {
		t.Fatal(err)
	}
	if liveState.Epoch != diskState.Epoch || liveState.Epoch < 2 {
		t.Fatalf("live content epoch=%d disk=%d (expected >=2 and equal)", liveState.Epoch, diskState.Epoch)
	}
	trState, err := sockets[1].epoch.Current()
	if err != nil || trState.Epoch != diskState.Epoch {
		t.Fatalf("transport content epoch=%d err=%v want %d", trState.Epoch, err, diskState.Epoch)
	}
}

func TestPublishSpecReadWhileWireWritesAndFailedRecoveryLeavesGenIntact(t *testing.T) {
	b := &rotationAuditBackend{
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			return newRotationAuditTransport(opts)
		},
	}
	link, _ := openRotationAuditLink(t, b, nil)

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				if spec, ok := link.PublishSpec(); !ok || !spec.ReadContentV1 {
					t.Errorf("PublishSpec returned ok=%t readContent=%t", ok, spec.ReadContentV1)
					return
				}
				runtime.Gosched()
			}
		}
	}()
	for i := 0; i < 10; i++ {
		if err := link.wire(); err != nil {
			close(stop)
			<-done
			t.Fatal(err)
		}
	}
	close(stop)
	<-done

	// Failed recovery during wire() must never publish a partial generation.
	var failResume bool
	b2 := &rotationAuditBackend{
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			return newRotationAuditTransport(opts)
		},
	}
	var mu sync.Mutex
	link2, keys2 := openRotationAuditLink(t, b2, func(o *LinkOptions) {
		o.ContentKeyRuntime = true
		o.OnContentEpoch = func(cloudport.RekeyHost) (func([]byte) error, func(domaincloud.RevocationIntent) error, *sync.Mutex) {
			return nil, func(domaincloud.RevocationIntent) error {
				if failResume {
					return errors.New("resume failed")
				}
				return nil
			}, &mu
		}
	})
	before := link2.currentGeneration()
	if _, err := keys2.BeginRevocation("dev_stuck", 1); err != nil {
		t.Fatal(err)
	}
	failResume = true
	if err := link2.wire(); err == nil {
		t.Fatal("expected wire to fail when pending revocation recovery fails")
	}
	after := link2.currentGeneration()
	if after.transport != before.transport || after.relay != before.relay || after.peerGen != before.peerGen {
		t.Fatal("failed wire mutated active linkGeneration")
	}
}

func TestSigningKeyRotationRebindsTransportGenerationHook(t *testing.T) {
	var mu sync.Mutex
	var sockets []*rotationAuditTransport
	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			tr := newRotationAuditTransport(opts)
			mu.Lock()
			sockets = append(sockets, tr)
			mu.Unlock()
			return tr
		},
	}

	type genEvent struct {
		tr        *rotationAuditTransport
		prevDone  bool
		workerEnd chan struct{}
	}
	events := make(chan genEvent, 4)
	var prevEnded sync.Mutex
	firstEnded := false

	link, _ := openRotationAuditLink(t, b, func(o *LinkOptions) {
		o.OnTransportGeneration = func(ctx context.Context, raw any) <-chan struct{} {
			tr := raw.(*rotationAuditTransport)
			done := make(chan struct{})
			prevEnded.Lock()
			wasEnded := firstEnded
			prevEnded.Unlock()
			events <- genEvent{tr: tr, prevDone: wasEnded, workerEnd: done}
			go func() {
				<-ctx.Done()
				prevEnded.Lock()
				firstEnded = true
				prevEnded.Unlock()
				close(done)
			}()
			return done
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()

	ev1 := <-events
	<-ev1.tr.started

	rotated, err := link.RotateSigningKey(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case ev2 := <-events:
		if !ev2.prevDone {
			t.Fatal("generation 2 transport hook started before generation 1 worker finished")
		}
		if ev2.tr == ev1.tr || ev2.tr.signer != rotated.Fingerprint {
			t.Fatalf("generation 2 did not receive rotated transport: signer=%q want=%q", ev2.tr.signer, rotated.Fingerprint)
		}
		<-ev2.tr.started
	case <-time.After(3 * time.Second):
		t.Fatal("generation 2 transport hook was not invoked after signing-key rotation")
	}

	cancel()
	<-runDone
}

func TestTypedNilBackendAndDependenciesReturnCleanFailure(t *testing.T) {
	var typedNilBackend *testLinkBackend
	defer func() {
		if p := recover(); p != nil {
			t.Fatalf("Open panicked on typed-nil backend: %v", p)
		}
	}()
	link, err := Open(LinkOptions{
		Dir:          t.TempDir(),
		Backend:      typedNilBackend,
		OpenSettings: rotationAuditSettings,
		OpenKeys:     testOpenKeys,
	})
	if err == nil && (link == nil || link.OpenFailure() == nil) {
		t.Fatal("typed-nil backend did not yield an open failure")
	}

	var typedNilTr *rotationAuditTransport
	b := &rotationAuditBackend{
		newTransport: func(cloudport.TransportOptions) cloudport.WireTransport { return typedNilTr },
	}
	link2, err := Open(LinkOptions{
		Dir:          t.TempDir(),
		Backend:      b,
		OpenSettings: rotationAuditSettings,
		OpenKeys:     testOpenKeys,
	})
	if err == nil && (link2 == nil || link2.OpenFailure() == nil) {
		t.Fatal("typed-nil transport did not yield an open failure")
	}
}
