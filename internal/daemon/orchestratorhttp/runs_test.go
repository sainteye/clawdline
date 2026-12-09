package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func TestSessionRunReadsOnlyTheRunOfTheNamedSession(t *testing.T) {
	broker := moduleBroker(t)
	runs := &app.Runs{Store: broker.Ledger.Store.Events.(*store.Store)}
	handler, local, machine := moduleRouter(t, broker.Ledger.Dir, New(Runtime{Store: broker.Ledger.Store.Events.(*store.Store), Runs: runs}))
	const path = "/v1/orchestrator/sessions/conversation/run"
	if rec := serve(t, handler, http.MethodGet, path, local, "", false); rec.Code != http.StatusForbidden {
		t.Fatalf("local request: %d %s", rec.Code, rec.Body)
	}
	if rec := serve(t, handler, http.MethodGet, path, machine, "", true); rec.Code != http.StatusNotFound ||
		!strings.Contains(rec.Body.String(), "no_run") {
		t.Fatalf("empty history: %d %s", rec.Code, rec.Body)
	}
	row := session.Session{ID: "%19", ConversationID: "conversation"}
	first, err := runs.Issue(context.Background(), row, "local", "Prepare a review")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runs.Issue(context.Background(), session.Session{ID: "%20", ConversationID: "elsewhere"}, "local", "Do another task"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, "/v1/orchestrator/sessions/%2519/run"} {
		rec := serve(t, handler, http.MethodGet, p, machine, "", true)
		var got runOneWire
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK ||
			!got.OK || got.Run.ID != first.ID || got.Run.Excerpt != "Prepare a review" {
			t.Fatalf("GET %s: %d %s (%v)", p, rec.Code, rec.Body, err)
		}
	}
}
