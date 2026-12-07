package http

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/terminals"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/terminal"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
)

func syntheticViewerPin(t *testing.T) *adaptercloud.PinnedStore {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pins := adaptercloud.NewPinnedStore(filepath.Join(t.TempDir(), "pins"))
	if err := pins.Pin("synthetic-account", adaptercloud.PinnedDevice{DeviceID: "viewer", PublicKey: base64.StdEncoding.EncodeToString(pub)}); err != nil {
		t.Fatal(err)
	}
	return pins
}

func TestCloudQueuedSendRechecksOriginalViewerAfterTheLaneWait(t *testing.T) {
	p := waitingPane("%4", "")
	s, h, _, _ := wholeServer(t, touchPane{p}, touchPane{p})
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	pins := syntheticViewerPin(t)
	b := cloudops.Bridge{MachineID: "machine", AllowCommands: func() bool { return true }, Router: cloudtransport.Router{Handler: h, Authorize: cloudtransport.LocalAuthorizer(local, machine)}}
	b.Authority = func(_ context.Context, sender string, _ ed25519.PublicKey, write bool) cloudops.Authority {
		scope, err := pins.ViewerScope(sender)
		return cloudops.Authority{ClockReady: true, RosterReadable: err == nil, RosterAllowsSender: err == nil, WriteGateAllows: true, ViewerReadOnly: write && scope == adaptercloud.ScopeReadOnly}
	}
	lanes := app.TerminalLanes()
	release, err := lanes.Acquire(context.Background(), lane.TerminalKey(string(session.BackendTmux), "%4"))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	admitted := lanes.Stats().Admitted
	done := make(chan cloudops.Answer, 1)
	go func() {
		done <- b.Handle(context.Background(), cloudops.Command{Channel: "ctl/machine", Class: cloudops.ClassCtl, Sender: "viewer", Sequence: 1, Plaintext: []byte(`{"type":"send","session":"%4","request":"queued-downgrade","text":"never typed","images":[]}`)})
	}()
	deadline := time.Now().Add(time.Second)
	for lanes.Stats().Admitted <= admitted && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if lanes.Stats().Admitted <= admitted {
		t.Fatal("send did not queue")
	}
	if err := pins.SetScope("viewer", adaptercloud.ScopeReadOnly); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case a := <-done:
		if a.Status != 403 || a.Code != "viewer_read_only" {
			t.Fatalf("queued downgrade: %d %s %s", a.Status, a.Code, a.Payload)
		}
	case <-time.After(time.Second):
		t.Fatal("queued send did not finish")
	}
	for _, effect := range p.done() {
		if effect == "send:never typed" {
			t.Fatal("downgraded send reached the host")
		}
	}
}

type scopeTerminalLine struct {
	pairingOnlyLine
	pins *adaptercloud.PinnedStore
}

func (l scopeTerminalLine) PinnedTerminalViewer(string) (string, bool) { return "synthetic", true }
func (l scopeTerminalLine) TerminalViewerAccess(string) error          { return nil }
func (l scopeTerminalLine) TerminalViewerOperate(device string) error {
	scope, err := l.pins.ViewerScope(device)
	if err != nil || scope != adaptercloud.ScopeOperate {
		return terminal.Refuse(terminal.RefusalCode("viewer_read_only"), "This device may read, and not send.")
	}
	return nil
}

func TestCloudDowngradeVoidsTerminalLeaseAndPreservesReads(t *testing.T) {
	f := newTermFixture(t, newFakeTerms())
	id := terminal.ID(f.open(f.local).ID)
	pins := syntheticViewerPin(t)
	pair := &cloudtransport.Pairing{Pinned: pins}
	SetCloudLine(f.dir, scopeTerminalLine{pairingOnlyLine: pairingOnlyLine{pair}, pins: pins})
	t.Cleanup(func() { SetCloudLine(f.dir, nil) })
	svc, err := f.s.CloudTerminalService()
	if err != nil {
		t.Fatal(err)
	}
	pair.OnScopeChange = func(string) error { svc.Revalidate(); return nil }
	p := terminals.Principal{Cloud: true, Device: "viewer"}
	lease, err := svc.SetControl(context.Background(), p, id, "tab", terminals.Acquire)
	if err != nil {
		t.Fatal(err)
	}
	watch, err := svc.Watch(context.Background(), p, id, "tab")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Stop()
	if err := pair.SetViewerScope("viewer", adaptercloud.ScopeReadOnly); err != nil {
		t.Fatal(err)
	}
	if svc.Control(id).Held {
		t.Fatal("downgrade retained lease")
	}
	if _, err := svc.List(context.Background(), p, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Find(context.Background(), p, id); err != nil {
		t.Fatal(err)
	}
	for _, effect := range []func() error{
		func() error {
			_, _, err := svc.Input(context.Background(), p, id, "tab", lease.Epoch, 1, []byte("forbidden"))
			return err
		},
		func() error { return svc.Resize(context.Background(), p, id, "tab", lease.Epoch, 80, 24) },
		func() error { return svc.Close(context.Background(), p, id, "tab", lease.Epoch) },
		func() error {
			_, err := svc.SetControl(context.Background(), p, id, "tab", terminals.Acquire)
			return err
		},
	} {
		if code, _ := terminal.CodeOf(effect()); code != "viewer_read_only" {
			t.Fatalf("effect: %s", code)
		}
	}
	// The stream's next event must remain readable after the lease notification.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stop := errors.New("frame observed")
	frames := 0
	err = watch.Run(ctx, func(event terminals.Event) error {
		if event.Kind == terminals.EventRefusal {
			encoded, _ := json.Marshal(event)
			t.Fatalf("downgrade closed read stream: %s", encoded)
		}
		if event.Kind == terminals.EventFrame {
			frames++
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || frames != 1 {
		t.Fatalf("readonly stream: frames=%d err=%v", frames, err)
	}
}

func TestReadonlyCloudPushRegistrationKeepsItsReadLevelContract(t *testing.T) {
	s := newPushStandIn(t)
	s.bridge.Authority = func(_ context.Context, _ string, _ ed25519.PublicKey, write bool) cloudops.Authority {
		return cloudops.Authority{ClockReady: true, RosterReadable: true, RosterAllowsSender: true,
			WriteGateAllows: !write, ViewerReadOnly: write}
	}
	a, payload := s.ask(t, 1, map[string]any{"type": "push-subscribe", "session": cloudops.MachineReplySession,
		"request": "synthetic-readonly-push", "subscription": cloudSubscription(t, "https://fcm.googleapis.com/fcm/send/synthetic-readonly")})
	if !a.OK() {
		t.Fatalf("readonly subscribe: %d %s %s", a.Status, a.Code, a.Payload)
	}
	id, _ := bodyOf(t, payload)["id"].(string)
	if id == "" {
		t.Fatal("readonly subscription has no id")
	}
}
