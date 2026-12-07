package http

import (
	"context"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func guidanceServer(t *testing.T) (*Server, *pane) {
	t.Helper()
	p := waitingPane("%4", "")
	p.s.ConversationID = "native-one"
	p.s.State = session.StateIdle
	s := paneServer(t, p)
	s.cfg.Dir = t.TempDir()
	if _, err := nextconfig.Open(s.cfg.Dir).Set(map[string]any{"codegraph_enabled": true}); err != nil {
		t.Fatal(err)
	}
	return s, p
}
func RunCodegraphGuidanceHTTPOnceCommandsReplaysAndConversationChange(t *testing.T, mount func(*Server, config.Config)) {
	s, p := guidanceServer(t)
	mount(s, s.cfg)
	choice := `{"conversation":"native-one","revision":0,"enabled":true,"again":false,"language":"en"}`
	enabled := act(t, s, "codegraph-guidance", "%4", "pref-one", choice)
	if enabled.Code != 200 {
		t.Fatal(enabled.Code, enabled.Body)
	}
	if len(p.done()) != 0 {
		t.Fatal("preference typed without a user message")
	}
	for i, body := range []string{`{"text":"/compact","conversation":"native-one"}`, `{"text":"","conversation":"native-one"}`, `{"text":"first","conversation":"native-one"}`, `{"text":"second","conversation":"native-one"}`} {
		rec := act(t, s, "send", "%4", []string{"command", "empty", "first", "second"}[i], body)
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
	done := p.done()
	if len(done) != 3 || done[0] != "send:/compact" || !strings.Contains(done[1], "clawdline codegraph query") || done[2] != "send:second" {
		t.Fatalf("typed=%q", done)
	}
	replay := act(t, s, "send", "%4", "first", `{"text":"first","conversation":"native-one"}`)
	if replay.Code != 200 || len(p.done()) != 3 || !strings.Contains(replay.Body.String(), "codegraph_suffix") {
		t.Fatal("replay lost exact answer", replay.Body)
	}
	g, found, err := s.store.CodegraphGuidance(context.Background(), string(p.s.Assistant)+":"+p.s.ConversationID)
	if err != nil || !found || g.State != "provided" {
		t.Fatal(g, err)
	}
	p.s.ConversationID = "native-two"
	moved := act(t, s, "send", "%4", "stale-conversation", `{"text":"must not type","conversation":"native-one"}`)
	if moved.Code != 409 || len(p.done()) != 3 {
		t.Fatal("stale target typed", moved.Code, moved.Body)
	}
	if _, found, _ := s.store.CodegraphGuidance(context.Background(), string(p.s.Assistant)+":"+p.s.ConversationID); found {
		t.Fatal("terminal reuse inherited preference")
	}
}
