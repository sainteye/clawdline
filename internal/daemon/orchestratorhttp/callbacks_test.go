//go:build darwin || linux

package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/git"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// POST /v1/orchestrator/callbacks (brokerCallback, orchestrator.StartCallback).
func TestTheCallbackRouteStartsACommandForTheOrchestratorTokenOnly(t *testing.T) {
	broker := moduleBroker(t)
	broker.Ledger.Resources.Git = git.New()
	caller := session.Session{ID: "pane-4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000004", State: session.StateWorking}
	broker.Host.Live = func(context.Context) []session.Session { return []session.Session{caller} }
	handler, local, machine := moduleRouter(t, broker.Ledger.Dir, New(Runtime{Broker: broker, Store: broker.Ledger.Store.Events.(*store.Store)}))
	dir := t.TempDir()
	body := func(extra string) string {
		return `{"task_id":"c5000000-0000-4000-8000-000000000001","title":"The deploy is live","argv":["true"],` +
			`"dir":"` + dir + `","root":{"session_id":"` + caller.ConversationID + `","assistant":"claude"}` + extra + `}`
	}
	send := func(method, body string, machineAuthed bool) *httptest.ResponseRecorder {
		token := local
		if machineAuthed {
			token = machine
		}
		return serve(t, handler, method, "/v1/orchestrator/callbacks", token, body, machineAuthed)
	}

	if rec := send(http.MethodGet, "", true); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: %d", rec.Code)
	}
	if rec := send(http.MethodPost, body(""), false); rec.Code != http.StatusForbidden {
		t.Fatalf("a paired device: %d %s", rec.Code, rec.Body)
	}
	// A field the route does not take — a credential passed as env among
	// them — is refused, not ignored.
	if rec := send(http.MethodPost, body(`,"secret_env":{"TOKEN":"x"}`), true); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown field: %d %s", rec.Code, rec.Body)
	}
	rec := send(http.MethodPost, body(""), true)
	var got contract.BrokerDispatchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Task.ID != "c5000000-0000-4000-8000-000000000001" {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	rec = send(http.MethodPost, body(""), true)
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Replayed {
		t.Fatalf("a resend was not a replay: %d %s", rec.Code, rec.Body)
	}
	// The callback writes its task directory after the route has returned.
	// Wait for that work to settle before TempDir removes the test server's state.
	deadline := time.Now().Add(5 * time.Second)
	for {
		record, _, err := broker.Ledger.Record(context.Background(), got.Task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if record.State.Terminal() {
			if record.State != model.StateSuccess {
				t.Fatalf("callback settled as %s: %s", record.State, record.Verdict)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("callback is still %s after 5s", record.State)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
