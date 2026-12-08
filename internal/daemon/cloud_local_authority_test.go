package daemon

import ()

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/board"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/cloudvocab"
	"github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestACloudViewerManagesTheBoardOnPurpose(t *testing.T) {
	srv := intSessNew(t)
	local, machine := intSessCredentials(t, srv)
	_, lan := intSessDevice(t, srv, "LAN sender", true)
	handler := srv.Handler()
	rec := httptest.NewRecorder()
	srv.intSessReadRoute(rec, intSessRequest(http.MethodGet, "/v1/board", "", ""))
	var before struct{ Board board.Envelope }
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &before) != nil {
		t.Fatalf("board before Cloud consent: %d %s", rec.Code, rec.Body)
	}

	bridge := cloudops.Bridge{MachineID: "mac-01", AllowCommands: func() bool { return true },
		Router: cloud.Router{Handler: handler, Authorize: cloud.LocalAuthorizer(local, machine)}}
	answer := askBridge(t, bridge, 1, map[string]any{
		"type": "board-command", "session": cloudops.MachineReplySession, "request": "board-consent",
		"command": map[string]any{
			"operation": "set_ai_consent", "provider": "codex", "enabled": true,
			"policy": "board-reading-v1", "expectedRevision": before.Board.Revision, "requestId": "board-consent",
		},
	})
	if !answer.OK() {
		t.Fatalf("Cloud viewer could not give AI reading consent: %d %s %s", answer.Status, answer.Code, answer.Payload)
	}
	var reply struct {
		Body struct{ Board board.Envelope }
	}
	if err := json.Unmarshal(answer.Payload, &reply); err != nil || !reply.Body.Board.Viewer.CanManage {
		t.Fatalf("Cloud board reply lacked manage access: %s (%v)", answer.Payload, err)
	}
	after, err := Store(srv).Work.Board.BoardSettings(t.Context())
	if err != nil || after.Revision != before.Board.Revision+1 || after.NarrativeConsent == nil || *after.NarrativeConsent != "codex" {
		t.Fatalf("Cloud consent did not persist: before revision %d, after %+v (%v)", before.Board.Revision, after, err)
	}

	body := `{"operation":"set_enabled","requestId":"board-lan","expectedRevision":` +
		strconv.FormatInt(after.Revision, 10) + `,"enabled":false}`
	req := intSessRequest(http.MethodPost, "/v1/board", body, "board-lan")
	req.Header.Set("Authorization", "Bearer "+lan)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("LAN-paired sender managed the board: %d %s", rec.Code, rec.Body)
	}
	final, err := Store(srv).Work.Board.BoardSettings(t.Context())
	if err != nil || final.Revision != after.Revision || final.Enabled != after.Enabled {
		t.Fatalf("refused LAN command changed board settings: %+v (%v)", final, err)
	}
}

// askContentRail is the same plaintext on the `r/` rail, where the Session
// content reads are answered.
func askContentRail(t *testing.T, b cloudops.Bridge, seq uint64, body map[string]any) cloudops.Answer {
	t.Helper()
	plaintext, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return b.Handle(context.Background(), cloudops.Command{
		Channel: "r/mac-01", Class: cloudops.ClassCtl, Sender: "web_viewer-01",
		Sequence: seq, Plaintext: plaintext})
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

// TestEveryLocalWordThatNeedsThisMachineSaysSo is the guard on the one way a
// Cloud viewer wears this machine's own exemption.
//
// A word routed as Local reaches its route holding this machine's token with
// `Local` set, so a route that answers only this machine (`requireLocal`, the
// gate's Local-only writes) lets it through. That is right for exactly the
// words the table flags `local_exemption` — the assistant-run pairing offer
// and its status, plus the operation-gated same-network opt-in — and wrong
// for any other: a new Local word on such a route
// would hand every viewer on the account this machine's own hand, silently.
//
// Each Local word's own decoder builds its own request from the table's own
// example, and the route is asked as a device paired on this machine's own
// network would ask it — the same capabilities, the machine door still open,
// only `Local` missing. A 403 there is a route that tells this machine apart,
// and the word must carry the flag; a flagged word whose route does not is a
// flag that no longer says anything.
func TestEveryLocalWordThatNeedsThisMachineSaysSo(t *testing.T) {
	ops, err := cloudvocab.Operations()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Dir: t.TempDir(), Host: "127.0.0.1", Port: 7757}
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Store(srv).Close() })
	t.Cleanup(func() { _ = srv.Close() })
	_, gate, err := daemonports.NewRouter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	_, lan, err := gate.Authority().AddDevice("paired", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	local, machine, err := srv.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	handler := srv.Handler()
	stamp := cloud.LocalAuthorizer(local, machine)
	// The status the route itself wrote, not the bridge's answer: the bridge
	// refuses some words on some rails before any route is asked, and that
	// refusal says nothing about the route.
	routed := 0
	// This stand-in wires no broker, tmux or Cloud link, so a route that got
	// past its checks may dereference what is not there, or wait for a
	// producer that never runs. Every Local-only check stands first in its
	// handler and answers at once, so a route that panicked or is still
	// waiting was not refused.
	reached := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Exercise the intent route's credential check without invoking a model.
		if httptransport.RoutePath(r) == "/v1/intents" {
			r.Body = io.NopCloser(strings.NewReader(`{"text":""}`))
			r.ContentLength = int64(len(`{"text":""}`))
		}
		rec := httptest.NewRecorder()
		done := make(chan int, 1)
		go func() {
			defer func() {
				if recover() != nil {
					done <- http.StatusInternalServerError
				}
			}()
			handler.ServeHTTP(rec, r)
			done <- rec.Code
		}()
		select {
		case routed = <-done:
		case <-time.After(2 * time.Second):
			routed = http.StatusGatewayTimeout
		}
		w.WriteHeader(routed)
		if routed != http.StatusGatewayTimeout {
			_, _ = w.Write(rec.Body.Bytes())
		}
	})
	asLANDevice := cloudops.Bridge{MachineID: "mac-01", AllowCommands: func() bool { return true },
		Router: cloud.Router{Handler: reached, Authorize: func(r *http.Request) {
			stamp(r)
			r.Header.Set("Authorization", "Bearer "+lan)
		}}}

	// A Session content read is answered on the `r/` rail and refused on
	// `ctl/`; the rail checks the viewer's `read_transcript` before the route.
	asLANDevice.TranscriptAuthority = func(context.Context, string, ed25519.PublicKey) cloudops.Authority {
		return cloudops.Authority{ClockReady: true, RosterReadable: true, RosterAllowsSender: true,
			WriteGateAllows: true, ReadTranscriptAllows: true}
	}

	checked, exempt := 0, 0
	var seq uint64
	for _, o := range ops {
		if o.Local == nil || o.Local.Device {
			continue
		}
		// Exercise the credential boundary with the optional feature enabled.
		// Its default-off refusal is tested separately by codegraph_test.go.
		if o.Op == "project-codegraph" || o.Op == "session-codegraph" {
			if _, err := nextconfig.Open(cfg.Dir).Set(map[string]any{"codegraph_enabled": true}); err != nil {
				t.Fatal(err)
			}
		}
		reachedOnce := false
		for _, shape := range o.Shapes {
			example := o.Example
			if shape.Example != nil {
				example = shape.Example
			}
			body := map[string]any{"type": o.Op}
			for _, field := range shape.Body {
				body[field] = example[field]
			}
			routed = 0
			seq++
			answer := askBridge(t, asLANDevice, seq, body)
			if routed == 0 {
				body["machine_id"] = "mac-01"
				seq++
				answer = askContentRail(t, asLANDevice, seq, body)
			}
			if routed == 0 {
				// The bridge refused this shape itself (a menu answer that
				// names no question, say): it asks no route at all.
				continue
			}
			checked++
			reachedOnce = true
			onlyThisMachine := routed == http.StatusForbidden
			switch {
			case onlyThisMachine && !o.Local.LocalExemption:
				t.Errorf("%s %v runs as this machine on a route only this machine may use "+
					"(%d %s %s): send it as the device, or flag it `local_exemption` in "+
					"internal/domain/cloudvocab/vocabulary.json if every Cloud viewer is meant to "+
					"have this machine's own exemption there",
					o.Op, shape.Body, routed, answer.Code, answer.Payload)
			case !onlyThisMachine && o.Local.LocalExemption:
				t.Errorf("%s %v is flagged `local_exemption` and its route answers a paired "+
					"device %d: the flag no longer marks anything", o.Op, shape.Body, routed)
			case onlyThisMachine:
				exempt++
			}
		}
		if !reachedOnce {
			t.Errorf("%s reaches its route in none of its %d shapes on either rail, so "+
				"nothing here says whether that route is only this machine's", o.Op, len(o.Shapes))
		}
	}
	if checked == 0 || exempt == 0 {
		t.Fatalf("checked %d Local shapes, %d exempt: the guard is no longer looking at anything", checked, exempt)
	}
	t.Logf("checked %d Local shapes; %d deliberately need this machine", checked, exempt)
}
