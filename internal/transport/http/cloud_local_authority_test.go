package http

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/icon"
	"github.com/sainteye/clawdline/internal/transport/cloud"
)

// What a Cloud viewer is when it reaches this machine's routes, measured at
// the routes rather than reasoned about from the headers.
//
// Every in-process Cloud request carries this machine's own local token
// (`cloud.LocalAuthorizer`). A word sent with `X-Clawdline-Actor: device` is
// that token minus `Local` and minus the machine door; a word sent without it
// is this machine. These tests pin both halves where they matter: the words
// that deliberately keep this machine's exemption, and the one capability the
// device header deliberately leaves in place.

// localAuthorityStandIn is this daemon's own handler over a fresh state
// directory and the two credentials the comparison needs: this machine's own
// token, which every Cloud request arrives holding, and a device paired on
// this machine's own network that may read and send — every paired device's
// capabilities since 2026-10-08.
type localAuthorityStandIn struct {
	server  *Server
	handler http.Handler
	local   string
	machine string
	lan     string
}

func newLocalAuthorityStandIn(t *testing.T) *localAuthorityStandIn {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clawdline-next")
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &Server{cfg: config.Config{Dir: dir, Port: 7757}, store: st, icons: &icon.Registry{}}
	handler := s.Handler()
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	_, lan, err := s.gate().auth.AddDevice("lan-phone", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	return &localAuthorityStandIn{server: s, handler: handler, local: local, machine: machine, lan: lan}
}

// bridge answers a Cloud viewer through handler, stamped by authorize.
func (s *localAuthorityStandIn) bridge(handler http.Handler, authorize func(*http.Request)) cloudops.Bridge {
	return cloudops.Bridge{MachineID: "mac-01",
		Router:        cloud.Router{Handler: handler, Authorize: authorize},
		AllowCommands: func() bool { return true }}
}

func askBridge(t *testing.T, b cloudops.Bridge, seq uint64, body map[string]any) cloudops.Answer {
	t.Helper()
	plaintext, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return b.Handle(context.Background(), cloudops.Command{
		Channel: "ctl/mac-01", Class: cloudops.ClassCtl, Sender: "web_viewer-01",
		Sequence: seq, Plaintext: plaintext})
}

// TestACloudViewerManagesTheBoardOnPurpose pins a decision the person made on
// 2026-10-19: a Cloud viewer may manage the board — turn it on and off, and
// give or withdraw AI reading consent — while a device paired on this
// machine's own network may not.
//
// `board-command` is sent as the device, and the header takes away `Local`
// and the machine door and nothing else. The capabilities stay this machine's
// own, Admin among them, and `boardViewer` grants manage from Admin. So this
// is measured three ways: the verdict the route sees, the board actually
// changing, and the LAN device being refused the same change.
func TestACloudViewerManagesTheBoardOnPurpose(t *testing.T) {
	s := newLocalAuthorityStandIn(t)
	cloudViewer := cloud.LocalAuthorizer(s.local, s.machine)

	// The verdict, as the gate hands it to the route.
	var seen access
	var manage bool
	probe := s.server.gate().wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = accessOf(r)
		manage = boardViewer(r).CanManage
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	command := func(requestID string, revision int64) map[string]any {
		return map[string]any{"type": "board-command", "session": cloudops.MachineReplySession,
			"request": requestID, "command": map[string]any{
				"operation": "set_ai_consent", "provider": "codex", "enabled": true,
				"policy": "board-reading-v1", "expectedRevision": revision, "requestId": requestID}}
	}
	if answer := askBridge(t, s.bridge(probe, cloudViewer), 1, command("board-probe", 0)); !answer.OK() {
		t.Fatalf("the probe was not reached: %+v", answer)
	}
	v := seen.verdict
	if !v.Allowed || v.Local || seen.machine {
		t.Fatalf("a device-header Cloud request is judged allowed=%v local=%v machine=%v; "+
			"want allowed, not Local, not the machine", v.Allowed, v.Local, seen.machine)
	}
	if !v.Caps.Has(auth.Admin) || !v.Caps.Has(auth.Send) {
		t.Fatalf("a device-header Cloud request holds %v; the header takes away Local and the "+
			"machine door only, so Admin and Send stay", v.Caps)
	}
	if !manage {
		t.Fatal("a Cloud viewer may not manage the board; that is not the decision this test pins")
	}

	// The board, really changed through the real route.
	ctx := context.Background()
	before, err := s.server.boardSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	answer := askBridge(t, s.bridge(s.handler, cloudViewer), 2, command("board-consent", before.Revision))
	if !answer.OK() {
		t.Fatalf("a Cloud viewer could not give AI reading consent: %d %s %s",
			answer.Status, answer.Code, answer.Payload)
	}
	after, err := s.server.boardSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != before.Revision+1 || after.NarrativeConsent == nil || *after.NarrativeConsent != "codex" {
		t.Fatalf("the board did not change: before %+v after %+v", before, after)
	}

	// And a LAN-paired device, which may send, still may not manage.
	rec := call{path: "/v1/board", headers: map[string]string{
		"Authorization": "Bearer " + s.lan, "Content-Type": "application/json",
		"Idempotency-Key": "board-lan"},
		body: `{"operation":"set_enabled","requestId":"board-lan","expectedRevision":` +
			strconv.FormatInt(after.Revision, 10) + `,"enabled":false}`}.do(s.handler)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a LAN-paired device managed the board: %d %s", rec.Code, rec.Body)
	}
}
