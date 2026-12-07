package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func intProvGuidanceServer(t *testing.T) (*Server, *intProvPane) {
	t.Helper()
	p := intProvWaitingPane("%4", "")
	p.s.ConversationID = "native-one"
	p.s.State = session.StateIdle
	s := intProvPaneServer(t, p)
	if _, err := nextconfig.Open(s.cfg.Dir).Set(map[string]any{"codegraph_enabled": true}); err != nil {
		t.Fatal(err)
	}
	return s, p
}
func TestCodegraphGuidanceHTTPOnceCommandsReplaysAndConversationChange(t *testing.T) {
	s, p := intProvGuidanceServer(t)
	choice := `{"conversation":"native-one","revision":0,"enabled":true,"again":false,"language":"en"}`
	enabled := intProvAct(t, s, "codegraph-guidance", "%4", "pref-one", choice)
	if enabled.Code != 200 {
		t.Fatal(enabled.Code, enabled.Body)
	}
	if len(p.intProvDone()) != 0 {
		t.Fatal("preference typed without a user message")
	}
	for i, body := range []string{`{"text":"/compact","conversation":"native-one"}`, `{"text":"","conversation":"native-one"}`, `{"text":"first","conversation":"native-one"}`, `{"text":"second","conversation":"native-one"}`} {
		rec := intProvAct(t, s, "send", "%4", []string{"command", "empty", "first", "second"}[i], body)
		if i == 1 {
			if rec.Code != 400 {
				t.Fatal("empty message sent", rec.Body)
			}
			continue
		}
		if rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	done := p.intProvDone()
	if len(done) != 3 || done[0] != "send:/compact" || !strings.Contains(done[1], "clawdline codegraph query") || done[2] != "send:second" {
		t.Fatalf("typed=%q", done)
	}
	replay := intProvAct(t, s, "send", "%4", "first", `{"text":"first","conversation":"native-one"}`)
	if replay.Code != 200 || len(p.intProvDone()) != 3 || !strings.Contains(replay.Body.String(), "codegraph_suffix") {
		t.Fatal("replay lost exact answer", replay.Body)
	}
	g, found, err := sessionstore.New(s.store.DB()).CodegraphGuidance(context.Background(), string(p.s.Assistant)+":"+p.s.ConversationID)
	if err != nil || !found || g.State != "provided" {
		t.Fatal(g, err)
	}
	p.mu.Lock()
	p.s.ConversationID = "native-two"
	p.mu.Unlock()
	moved := intProvAct(t, s, "send", "%4", "stale-conversation", `{"text":"must not type","conversation":"native-one"}`)
	if moved.Code != 409 || len(p.intProvDone()) != 3 {
		t.Fatal("stale target typed", moved.Code, moved.Body)
	}
	if _, found, _ := sessionstore.New(s.store.DB()).CodegraphGuidance(context.Background(), string(p.s.Assistant)+":"+p.s.ConversationID); found {
		t.Fatal("terminal reuse inherited preference")
	}
}
