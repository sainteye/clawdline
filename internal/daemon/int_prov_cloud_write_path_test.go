package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The whole Mac half of a Cloud write, in one process: the plaintext a hosted
// page seals (`web/console/src/cloud/relay-writer.ts` writes exactly these
// bodies, and its own tests assert them), decoded by the bridge, carried by
// the in-process router into this daemon's own route, down to the terminal.
// The router authenticates with the local bearer while the gate judges the
// request as a Cloud viewer.
func intProvCloudBridge(t *testing.T, s *Server) cloudops.Bridge {
	t.Helper()
	local, machine, err := s.CloudCredentials()
	if err != nil {
		t.Fatal(err)
	}
	return cloudops.Bridge{
		MachineID:     "mac-01",
		Router:        cloud.Router{Handler: s.Handler(), Authorize: cloud.LocalAuthorizer(local, machine)},
		AllowCommands: func() bool { return true },
	}
}

func intProvSealed(t *testing.T, seq uint64, body map[string]any) cloudops.Command {
	t.Helper()
	plaintext, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return cloudops.Command{Channel: "ctl/mac-01", Class: cloudops.ClassCtl, Sender: "web_viewer-01",
		Sequence: seq, Plaintext: plaintext}
}

func intProvPayloadError(t *testing.T, a cloudops.Answer) map[string]any {
	t.Helper()
	var out struct {
		Read  string         `json:"read"`
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(a.Payload, &out); err != nil {
		t.Fatalf("payload %s: %v", a.Payload, err)
	}
	return out.Error
}

func TestCloudCarriesOnlyKeysMarkedByTheLocalRefusalWriter(t *testing.T) {
	const detail = "That task already finished."
	const key = "http.ee71993f567fd4fe"
	for _, tc := range []struct {
		name    string
		handler http.Handler
		wantKey bool
	}{
		{"fixed writer", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			httptransport.WriteRefusal(w, http.StatusConflict, "task_finished", detail)
		}), true},
		{"nested auth writer", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			httptransport.WriteAuthRefusal(w, http.StatusConflict, "task_finished", detail)
		}), true},
		{"nested broker writer", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			httptransport.WriteBrokerRefusal(w, orchestrator.Refusal{
				Status: http.StatusConflict, Code: "task_finished", Message: detail,
			})
		}), true},
		{"raw writer with coincident text", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			httptransport.WriteRawRefusal(w, http.StatusConflict, "task_finished", detail)
		}), false},
		{"external JSON with copied valid key", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": "task_finished", "detail": detail, "detail_key": key,
			})
		}), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bridge := cloudops.Bridge{MachineID: "mac-01", Router: cloud.Router{Handler: tc.handler},
				AllowCommands: func() bool { return true }}
			got := intProvPayloadError(t, bridge.Handle(context.Background(), intProvSealed(t, 45, map[string]any{
				"type": "screen", "session": "%4"})))
			if got["code"] != "task_finished" || got["message"] != detail {
				t.Fatalf("route refusal changed: %#v", got)
			}
			if gotKey, ok := got["detail_key"].(string); ok != tc.wantKey || ok && gotKey != key {
				t.Fatalf("detail_key = %q, present=%t: %#v", gotKey, ok, got)
			}
		})
	}
}

// F1 end to end: the page answered the prompt for `rm -rf build`; by the time
// the envelope is opened on the Mac the prompt is for `rm -rf /`. The answer
// comes back as `menu_moved` on the channel the page is waiting on, and the
// terminal was not touched. The same answer against the question it names is
// typed and committed.
func TestACloudAnswerIsTypedOnlyAtTheQuestionItNames(t *testing.T) {
	p := intProvWaitingPane("%4", intProvPrompt("rm -rf /", 1))
	p.onKey = func(p *intProvPane, b []byte) {
		if string(b) == "1" {
			p.intProvShow(intProvPrompt("rm -rf build", 1))
		}
	}
	bridge := intProvCloudBridge(t, intProvPaneServer(t, p))
	expect := intProvFingerprintOf(t, intProvPrompt("rm -rf build", 1))
	answer := bridge.Handle(context.Background(), intProvSealed(t, 7, map[string]any{
		"type": "answer", "session": "%4", "request": "press-1", "answer": "1", "expect": expect}))
	if answer.Code != "menu_moved" || answer.Name != "action:press-1" || answer.Status != http.StatusConflict {
		t.Fatalf("answered %d/%q on %q", answer.Status, answer.Code, answer.Name)
	}
	if failure := intProvPayloadError(t, answer); failure["layer"] != "mac_route" {
		t.Fatalf("error %v", failure)
	}
	if got := p.intProvDone(); len(got) != 0 {
		t.Fatalf("typed %q at a question nobody saw", got)
	}

	p.intProvShow(intProvPrompt("rm -rf build", 1))
	answer = bridge.Handle(context.Background(), intProvSealed(t, 8, map[string]any{
		"type": "answer", "session": "%4", "request": "press-2", "answer": "1", "expect": expect}))
	if !answer.OK() {
		t.Fatalf("answered %d/%q: %s", answer.Status, answer.Code, answer.Payload)
	}
	if got := p.intProvDone(); len(got) != 2 || got[0] != "key:1" || got[1] != "key:\r" {
		t.Fatalf("typed %q", got)
	}
}

// F2 end to end: the page's card sends its words under one request id for
// every attempt. The Mac typed them the first time and the answer was lost;
// "try again" is a second envelope — a new sequence — under the same id, and
// is answered with the first answer. The words were typed once.
func TestACloudSendTriedAgainUnderItsRequestIsTypedOnce(t *testing.T) {
	p := intProvWaitingPane("%4", "")
	s := intProvPaneServer(t, p)
	bridge := intProvCloudBridge(t, s)
	body := map[string]any{"type": "send", "session": "%4", "request": "card-1",
		"text": "delete the build directory", "images": []any{}}
	first := bridge.Handle(context.Background(), intProvSealed(t, 21, body))
	again := bridge.Handle(context.Background(), intProvSealed(t, 22, body))
	if !first.OK() || !again.OK() || string(first.Payload) != string(again.Payload) {
		t.Fatalf("answers %d %s / %d %s", first.Status, first.Payload, again.Status, again.Payload)
	}
	if got := p.intProvDone(); len(got) != 1 {
		t.Fatalf("typed %q: the second attempt typed the words again", got)
	}
	// A menu answer and a close are carried the same way.
	p.intProvShow(intProvPrompt("rm -rf build", 1))
	press := map[string]any{"type": "answer", "session": "%4", "request": "press-9", "answer": "3",
		"expect": intProvFingerprintOf(t, intProvPrompt("rm -rf build", 1))}
	bridge.Handle(context.Background(), intProvSealed(t, 23, press))
	bridge.Handle(context.Background(), intProvSealed(t, 24, press))
	// The close now requires an idle, exactly identified Session with all work
	// settled; the preceding send and menu answer were the active part.
	p.mu.Lock()
	p.s.State = "idle"
	p.s.TTY = "ttys004"
	p.s.PID = os.Getpid()
	p.s.ConversationID = "00000000-0000-4000-8000-000000000004"
	p.mu.Unlock()
	p.intProvShow("")
	end := map[string]any{"type": "end", "session": "%4", "request": "end-1", "accept_loss": false,
		"expected_closeability_version": ""}
	bridge.Handle(context.Background(), intProvSealed(t, 25, end))
	bridge.Handle(context.Background(), intProvSealed(t, 26, end))
	keys, closes := 0, 0
	for _, a := range p.intProvDone()[1:] {
		switch a {
		case "key:3":
			keys++
		case "close":
			closes++
		}
	}
	if keys != 1 || closes != 1 {
		t.Fatalf("acts %q: a retried answer or close was carried out twice", p.intProvDone())
	}
}
