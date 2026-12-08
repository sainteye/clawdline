package daemon

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	domaincloud "github.com/sainteye/clawdline/internal/domain/cloud"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	adaptercloud "github.com/sainteye/clawdline/internal/adapters/cloud"
	"github.com/sainteye/clawdline/internal/adapters/planner"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/sessionfeatures"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
	"github.com/sainteye/clawdline/internal/domain/session"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func intProvSyntheticViewerPin(t *testing.T) *adaptercloud.PinnedStore {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pins := adaptercloud.NewPinnedStore(filepath.Join(t.TempDir(), "pins"))
	if err := pins.Pin("synthetic-account", domaincloud.PinnedDevice{DeviceID: "viewer", PublicKey: base64.StdEncoding.EncodeToString(pub)}); err != nil {
		t.Fatal(err)
	}
	return pins
}

func TestCloudQueuedSendRechecksOriginalViewerAfterTheLaneWait(t *testing.T) {
	p := intProvWaitingPane("%4", "")
	s := intProvPaneServer(t, p)
	h := s.Handler()
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	pins := intProvSyntheticViewerPin(t)
	b := cloudops.Bridge{MachineID: "machine", AllowCommands: func() bool { return true }, Router: cloudtransport.Router{Handler: h, Authorize: cloudtransport.LocalAuthorizer(local, machine)}}
	b.Authority = func(_ context.Context, sender string, _ ed25519.PublicKey, write bool) cloudops.Authority {
		scope, err := pins.ViewerScope(sender)
		return cloudops.Authority{ClockReady: true, RosterReadable: err == nil, RosterAllowsSender: err == nil, WriteGateAllows: true, ViewerReadOnly: write && scope == domaincloud.ScopeReadOnly}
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
	if err := pins.SetScope("viewer", domaincloud.ScopeReadOnly); err != nil {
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
	for _, effect := range p.intProvDone() {
		if effect == "send:never typed" {
			t.Fatal("downgraded send reached the host")
		}
	}
}

// TestTwoCloudViewersDoNotShareReceipts is the receipt half of the same rule.
// A page picks its own request ids, so two phones can name the same one; a
// receipt is keyed by who asked as well as by the key, and two viewers asking
// are two askers — not a replay of each other, and not a key "reused for a
// different request".
func TestTwoCloudViewersDoNotShareReceipts(t *testing.T) {
	s := intProvCloudStandIn(t)
	s.bridge.AllowCommands = func() bool { return true }
	runs := 0
	features := intProvMountSessionFeatures(t, s.server, sessionfeatures.Options{PlanIntent: func(_ context.Context, text string, _ []planner.Place, _ []string) (contract.IntentDraft, error) {
		runs++
		return contract.IntentDraft{Instructions: text, Kind: "session", Days: []string{}}, nil
	}})
	local, machine, err := s.server.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	handler, gate, err := httptransport.NewRouter(s.server.cfg, httptransport.GateOptions{}, features)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	s.bridge.Router = cloudtransport.Router{Handler: handler, Authorize: cloudtransport.LocalAuthorizer(local, machine)}
	askAs := func(sender string, seq uint64, body map[string]any) (cloudops.Answer, map[string]any) {
		t.Helper()
		plaintext, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		answer := s.bridge.Handle(t.Context(), cloudops.Command{
			Channel: "ctl/mac-01", Class: cloudops.ClassCtl, Sender: sender, Sequence: seq, Plaintext: plaintext,
		})
		var payload map[string]any
		if len(answer.Payload) > 0 && json.Unmarshal(answer.Payload, &payload) != nil {
			t.Fatalf("invalid payload: %s", answer.Payload)
		}
		return answer, payload
	}
	for i, viewer := range []struct{ sender, text string }{
		{"web_viewer-a", "review the login page"},
		{"web_viewer-b", "write the release notes"},
	} {
		answer, payload := askAs(viewer.sender, uint64(i+1), map[string]any{"type": "intents",
			"session": cloudops.MachineReplySession, "request": "same-request-id", "text": viewer.text})
		if !answer.OK() {
			t.Fatalf("%s was answered %d/%q %s", viewer.sender, answer.Status, answer.Code, answer.Payload)
		}
		draft, _ := intProvBodyOf(t, payload)["draft"].(map[string]any)
		if draft["instructions"] != viewer.text {
			t.Fatalf("%s was answered another viewer's draft: %v", viewer.sender, draft)
		}
	}
	if runs != 2 {
		t.Fatalf("the planner ran %d times for two viewers, want 2", runs)
	}
	// And the same viewer asking again is still a replay.
	answer, _ := askAs("web_viewer-a", 3, map[string]any{"type": "intents",
		"session": cloudops.MachineReplySession, "request": "same-request-id", "text": "review the login page"})
	if !answer.OK() || runs != 2 {
		t.Fatalf("a retry from the same viewer was %d/%q and ran the planner %d times", answer.Status, answer.Code, runs)
	}
}

// TestTheActorHeaderClosesTheLocalDoorToo is the same property where the gate
// decides it, for every route that asks whether the caller is this machine
// rather than a person. `/v1/settings` is that question in its narrowest form:
// the hotkey is a global keyboard grab, so only this machine's own token
// changes it.
func TestTheActorHeaderClosesTheLocalDoorToo(t *testing.T) {
	s := intProvNew(t, config.Config{})
	h := s.Handler()
	local, _, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	sender := intProvDevice(t, s, auth.NewCaps(auth.Read, auth.Send))
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    int
	}{{
		name: "this machine's own token changes this machine's settings",
		headers: map[string]string{"Authorization": "Bearer " + local,
			"Content-Type": "application/json"},
		want: http.StatusOK,
	}, {
		name: "and changes nothing once it says it is a device",
		headers: map[string]string{"Authorization": "Bearer " + local,
			cloudvocab.ActorHeader: cloudvocab.ActorDevice, "Content-Type": "application/json"},
		want: http.StatusForbidden,
	}, {
		name: "a paired device that may send was never this machine",
		headers: map[string]string{"Authorization": "Bearer " + sender,
			"Content-Type": "application/json"},
		want: http.StatusForbidden,
	}} {
		rec := intProvCall{path: "/v1/settings", body: `{}`, headers: tc.headers}.intProvDo(h)
		if rec.Code != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.name, rec.Code, rec.Body, tc.want)
		}
	}
}
