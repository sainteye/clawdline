package cloud

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"github.com/sainteye/clawdline/internal/transport/cloud/cloudport"
	"github.com/sainteye/clawdline/internal/transport/cloud/enrollment"
)

func (b *rotationAuditBackend) CurrentMachineKey(_ context.Context, _, _, _ string) (string, int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.fingerprint, b.epoch, nil
}

func TestOpenFailureDoesNotExposeEnrollmentOrPanicOnRevoke(t *testing.T) {
	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(cloudport.TransportOptions) cloudport.WireTransport {
			return nil // triggers wire() failure -> OpenFailure != nil
		},
	}
	dir := t.TempDir()
	link, err := Open(LinkOptions{
		Dir:               dir,
		ContentKeyRuntime: true,
		Backend:           b,
		OpenSettings:      rotationAuditSettings,
		OpenKeys:          testOpenKeys,
	})
	if err != nil {
		t.Fatal(err)
	}
	if link.OpenFailure() == nil {
		t.Fatal("expected OpenFailure when NewTransport returns nil")
	}
	if _, ok := link.EnrollmentInfo(); ok {
		t.Fatal("EnrollmentInfo must return false when OpenFailure != nil")
	}
	if _, _, err := link.PairingKeys(); !errors.Is(err, domaincloud.ErrPairingUnavailable) {
		t.Fatalf("PairingKeys under ContentKeyRuntime with nil epoch = %v, want ErrPairingUnavailable", err)
	}
	rc := &enrollment.RekeyController{Host: link.RekeyHost()}
	if _, err := rc.RevokeViewer("dev_1"); !errors.Is(err, domaincloud.ErrPairingUnavailable) {
		t.Fatalf("RevokeViewer with unwired epoch = %v, want ErrPairingUnavailable", err)
	}
	nilHostRC := &enrollment.RekeyController{}
	if _, err := nilHostRC.RevokeViewer("dev_1"); !errors.Is(err, domaincloud.ErrPairingUnavailable) {
		t.Fatalf("RevokeViewer with nil Host = %v, want ErrPairingUnavailable", err)
	}
}

func TestRotateSigningKeyClearsRelayAndUpdatesFingerprintImmediately(t *testing.T) {
	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			return newRotationAuditTransport(opts)
		},
	}
	link, _ := openRotationAuditLink(t, b, nil)
	before := link.Fingerprint()

	out, err := link.RotateSigningKey(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if out.Fingerprint == before {
		t.Fatal("rotated fingerprint did not change")
	}
	if got := link.Fingerprint(); got != out.Fingerprint {
		t.Fatalf("Fingerprint()=%q want %q", got, out.Fingerprint)
	}
	if got := link.Status().Fingerprint; got != out.Fingerprint {
		t.Fatalf("Status().Fingerprint=%q want %q", got, out.Fingerprint)
	}
	if got := link.PeerRuntime().Snapshot().Fingerprint; got != out.Fingerprint {
		t.Fatalf("PeerRuntime().Snapshot().Fingerprint=%q want %q", got, out.Fingerprint)
	}
	if err := link.PublishHost().PublishSnapshot(context.Background(), cloudport.SnapshotFrame{Channel: "s/m/1", Class: "status"}); err == nil {
		t.Fatal("PublishSnapshot succeeded against cleared pre-rotation relay")
	}
}

func TestBoundedBotStopTimeoutDoesNotBlockRotationRewire(t *testing.T) {
	var mu sync.Mutex
	var sockets []*rotationAuditTransport
	secondStarted := make(chan *rotationAuditTransport, 1)

	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			tr := newRotationAuditTransport(opts)
			mu.Lock()
			sockets = append(sockets, tr)
			n := len(sockets)
			mu.Unlock()
			if n == 2 {
				secondStarted <- tr
			}
			return tr
		},
	}
	stuckBot := make(chan struct{}) // intentionally never closes for generation 1
	var hookCalls atomic.Int32
	link, _ := openRotationAuditLink(t, b, func(o *LinkOptions) {
		o.BotStopTimeout = 30 * time.Millisecond
		o.OnTransportGeneration = func(ctx context.Context, _ any) <-chan struct{} {
			if hookCalls.Add(1) == 1 {
				return stuckBot
			}
			done := make(chan struct{})
			go func() { <-ctx.Done(); close(done) }()
			return done
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- link.Run(ctx) }()
	<-sockets[0].started

	out, err := link.RotateSigningKey(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case tr2 := <-secondStarted:
		<-tr2.started
		if tr2.signer != out.Fingerprint {
			t.Fatalf("second transport signer=%q want %q", tr2.signer, out.Fingerprint)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stuck Bot worker blocked rotation rewire")
	}
	if !strings.Contains(link.Status().LastError, "Bot network worker did not stop") {
		t.Fatalf("Status().LastError=%q want Bot worker timeout", link.Status().LastError)
	}
	cancel()
	<-runDone
}

func TestIdentityRedactsMachineCredentialAndRawRekeyFencesStaleGeneration(t *testing.T) {
	id := cloudport.Identity{
		AccountID: "acct_1", MachineID: "mac_1", MachineCredential: "super-secret-bearer-token",
		Name: "host", RelayURL: "wss://relay.example", APIBase: "https://api.example",
	}
	rawJSON, err := json.Marshal(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, rendered := range []string{string(rawJSON), id.String(), fmt.Sprintf("%+v", id), fmt.Sprintf("%#v", id)} {
		if strings.Contains(rendered, "super-secret-bearer-token") {
			t.Fatalf("Identity leaked MachineCredential in %q", rendered)
		}
	}

	var mu sync.Mutex
	var callbacks []func([]byte) error
	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			mu.Lock()
			callbacks = append(callbacks, opts.RawRekeyOffer)
			mu.Unlock()
			return newRotationAuditTransport(opts)
		},
	}
	var gotCtxErr atomic.Bool
	link, _ := openRotationAuditLink(t, b, func(o *LinkOptions) {
		o.ContentKeyRuntime = true
		o.RawRekeyContext = func(ctx context.Context, _ []byte, _ func([]byte) error) error {
			if ctx.Err() != nil {
				gotCtxErr.Store(true)
				return ctx.Err()
			}
			return nil
		}
	})
	if err := link.wire(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	staleCallback := callbacks[0]
	mu.Unlock()
	if err := staleCallback([]byte(`{}`)); err == nil {
		t.Fatal("stale generation RawRekeyOffer callback should have been rejected")
	}
}

func TestRetireWaitsForInFlightRotationAndBlocksLateCalls(t *testing.T) {
	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			return newRotationAuditTransport(opts)
		},
	}
	old, keys := openRotationAuditLink(t, b, nil)
	accepted, persist := make(chan struct{}), make(chan struct{})
	keys.beforeSave = func() error {
		close(accepted)
		<-persist
		return nil
	}
	rotDone := make(chan error, 1)
	go func() {
		_, err := old.RotateSigningKey(context.Background(), true)
		rotDone <- err
	}()
	<-accepted

	retireDone := make(chan struct{})
	go func() {
		old.Retire()
		close(retireDone)
	}()
	select {
	case <-retireDone:
		t.Fatal("Retire returned before in-flight rotation finished persisting")
	case <-time.After(25 * time.Millisecond):
	}

	close(persist)
	<-retireDone
	if err := <-rotDone; err != nil {
		t.Fatal(err)
	}

	// Replacement Link opened after Retire must read the newly persisted signer.
	opts := old.opts
	opts.OpenKeys = testOpenKeys
	next, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.OpenFailure(); err != nil {
		t.Fatal(err)
	}
	disk, found, err := keys.DeviceKey()
	if err != nil || !found {
		t.Fatalf("disk key: found=%t err=%v", found, err)
	}
	if next.Fingerprint() != disk.Fingerprint() {
		t.Fatalf("replacement Link signer=%q want disk signer=%q", next.Fingerprint(), disk.Fingerprint())
	}
	if _, err := old.RotateSigningKey(context.Background(), true); !errors.Is(err, ErrLinkRetired) {
		t.Fatalf("late RotateSigningKey on retired Link = %v, want ErrLinkRetired", err)
	}
}

func TestSigningRotationTransientSaveAndCrashRecoveryFromPending(t *testing.T) {
	// Part A: Transient local write error recovers on immediate retry.
	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			return newRotationAuditTransport(opts)
		},
	}
	link, keys := openRotationAuditLink(t, b, nil)
	injected := errors.New("transient disk write failure")
	var attempts atomic.Int32
	keys.beforeSave = func() error {
		if attempts.Add(1) == 1 {
			return injected
		}
		return nil
	}
	if _, err := link.RotateSigningKey(context.Background(), true); err != nil {
		t.Fatalf("transient single save error should recover: %v", err)
	}
	disk, found, err := keys.DeviceKey()
	if err != nil || !found {
		t.Fatalf("disk key: found=%t err=%v", found, err)
	}
	b.mu.Lock()
	remoteFP := b.fingerprint
	b.mu.Unlock()
	if disk.Fingerprint() != remoteFP || link.Fingerprint() != remoteFP {
		t.Fatalf("disk=%q link=%q want remote=%q", disk.Fingerprint(), link.Fingerprint(), remoteFP)
	}

	// Part B: Crash recovery using staged PendingDeviceKeyStore reconciled on restart.
	dir := t.TempDir()
	realKeys, err := testOpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	pendingStore, ok := realKeys.(cloudport.PendingDeviceKeyStore)
	if !ok {
		t.Fatal("cloudkeys store does not implement PendingDeviceKeyStore")
	}
	oldKey, err := domaincloud.LoadOrCreateDeviceKey(realKeys, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	acceptedKey, err := domaincloud.NewDeviceKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := pendingStore.SavePendingDeviceKey(acceptedKey); err != nil {
		t.Fatal(err)
	}
	b2 := &rotationAuditBackend{
		epoch:       2,
		fingerprint: acceptedKey.Fingerprint(),
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			return newRotationAuditTransport(opts)
		},
	}
	reopened, err := Open(LinkOptions{
		Dir:          dir,
		Backend:      b2,
		OpenSettings: rotationAuditSettings,
		OpenKeys:     testOpenKeys,
	})
	if err != nil || reopened.OpenFailure() != nil {
		t.Fatalf("Open err=%v openFailure=%v", err, reopened.OpenFailure())
	}
	if reopened.Fingerprint() != acceptedKey.Fingerprint() || reopened.Fingerprint() == oldKey.Fingerprint() {
		t.Fatalf("reopened Link did not promote accepted pending key: got=%q want=%q", reopened.Fingerprint(), acceptedKey.Fingerprint())
	}
	if _, stillPending, err := pendingStore.PendingDeviceKey(); err != nil || stillPending {
		t.Fatalf("pending key should be cleared after promotion: stillPending=%t err=%v", stillPending, err)
	}
}

func TestSigningRotationTransientRewireRetriesWithBackoff(t *testing.T) {
	builds := make(chan *rotationAuditTransport, 4)
	var attempt atomic.Int32
	b := &rotationAuditBackend{
		epoch: 1,
		newTransport: func(opts cloudport.TransportOptions) cloudport.WireTransport {
			if attempt.Add(1) == 2 {
				return nil // transient failure on first rewire attempt
			}
			tr := newRotationAuditTransport(opts)
			builds <- tr
			return tr
		},
	}
	link, _ := openRotationAuditLink(t, b, func(o *LinkOptions) {
		o.RewireRetryDelay = func(int) time.Duration { return 10 * time.Millisecond }
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	old := <-builds
	done := make(chan error, 1)
	go func() { done <- link.Run(ctx) }()
	<-old.started

	out, err := link.RotateSigningKey(ctx, true)
	if err != nil || !out.Reconnected {
		t.Fatalf("rotate outcome reconnected=%t err=%v", out.Reconnected, err)
	}
	select {
	case replacement := <-builds:
		if replacement.signer != out.Fingerprint {
			t.Fatalf("retry built wrong signer %q want %q", replacement.signer, out.Fingerprint)
		}
		<-replacement.started
		cancel()
		<-done
	case err := <-done:
		t.Fatalf("Run exited on transient rewire failure instead of retrying: %v", err)
	case <-ctx.Done():
		t.Fatal("timed out waiting for rewire retry")
	}
}
