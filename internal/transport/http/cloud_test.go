package http

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"path/filepath"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/domain/session"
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
