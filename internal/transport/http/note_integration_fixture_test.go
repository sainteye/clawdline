package http

import (
	"context"
	"encoding/json"

	"testing"

	"github.com/sainteye/clawdline/internal/domain/session"
)

type humanInterventionWire struct {
	ID                 string `json:"id"`
	Kind               string `json:"kind"`
	SourceConversation string `json:"source_conversation"`
	SourceLabel        string `json:"source_label"`
	TargetConversation string `json:"target_conversation"`
	ResolvedAt         *int64 `json:"resolved_at"`
	SecretReceived     bool   `json:"secret_received"`
	Version            int64  `json:"version"`
}

func humanInterventionTestServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	source := session.Session{ID: "pane-source", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		ConversationID: "10000000-0000-4000-8000-000000000001", State: session.StateWorking, Label: "Manager"}
	target := session.Session{ID: "pane-target", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000002", State: session.StateWorking, Label: "Delivery"}
	p := &pane{s: target}
	s := paneServer(t, p)
	s.broker.Live = func(context.Context) []session.Session { return []session.Session{source, target} }
	bindTestWorkModule(s)
	return s, source.ConversationID, target.ConversationID
}

func humanInterventionBody(source string) string {
	b, _ := json.Marshal(map[string]any{"source_conversation": source, "target_session": "pane-target", "kind": "answer",
		"title": "Choose a date", "summary": "The schedule needs a date.", "action": "Choose one date before the release continues.",
		"reason": "Only the person knows the preferred date.", "options": []map[string]string{{"label": "Tuesday", "draft": "Tuesday works."}, {"label": "Wednesday", "draft": "Wednesday works."}}})
	return string(b)
}
