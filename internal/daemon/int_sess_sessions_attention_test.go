package daemon

import ()

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func intSessAttentionWire(t *testing.T, s *Server, items ...session.Session) []map[string]any {
	t.Helper()
	snapshot := sessionsPayloadFrom(s, t.Context(), session.Inventory{Complete: true, Provenance: "test", Sessions: items})
	out := make([]map[string]any, len(snapshot.Sessions))
	for i, row := range snapshot.Sessions {
		data, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &out[i]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestIntSessSessionAttentionCountsFollowNoteActionsAndDistinguishZero(t *testing.T) {
	s, source, target := intSessHumanInterventionServer(t)
	row := session.Session{ID: "pane-target", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: target, Binding: session.BindingCommandLine, State: session.StateIdle}
	if count := intSessAttentionWire(t, s, row)[0]["attention_count"]; count != float64(0) {
		t.Fatalf("successful empty count = %v, want JSON zero", count)
	}
	create := httptest.NewRecorder()
	s.intSessWorkRoute(create, intSessRequest(http.MethodPost, "/v1/work/v2/agent/human-interventions", intSessHumanInterventionBody(source), "attention-create"))
	if create.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", create.Code, create.Body)
	}
	var result struct {
		Note intSessHumanInterventionWire `json:"note"`
	}
	if err := json.Unmarshal(create.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if count := intSessAttentionWire(t, s, row)[0]["attention_count"]; count != float64(1) {
		t.Fatalf("open count = %v", count)
	}
	path := "/v1/work/v2/human-interventions/conversation:" + target + "/" + result.Note.ID
	resolve := httptest.NewRecorder()
	s.intSessWorkRoute(resolve, intSessRequest(http.MethodPost, path+"/resolve", fmt.Sprintf(`{"expected_version":%d}`, result.Note.Version), "attention-resolve"))
	if resolve.Code != http.StatusOK {
		t.Fatalf("resolve: %d %s", resolve.Code, resolve.Body)
	}
	if err := json.Unmarshal(resolve.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if count := intSessAttentionWire(t, s, row)[0]["attention_count"]; count != float64(0) {
		t.Fatalf("resolved count = %v", count)
	}
	reopen := httptest.NewRecorder()
	s.intSessWorkRoute(reopen, intSessRequest(http.MethodPost, path+"/reopen", fmt.Sprintf(`{"expected_version":%d}`, result.Note.Version), "attention-reopen"))
	if reopen.Code != http.StatusOK {
		t.Fatalf("reopen: %d %s", reopen.Code, reopen.Body)
	}
	if count := intSessAttentionWire(t, s, row)[0]["attention_count"]; count != float64(1) {
		t.Fatalf("reopened count = %v", count)
	}
}

func TestIntSessSessionAttentionDoesNotClaimAmbiguousOrStaleIdentity(t *testing.T) {
	s, _, target := intSessHumanInterventionServer(t)
	base := session.Session{ID: "a", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: target, Binding: session.BindingCommandLine, State: session.StateIdle}
	withoutCount := func(label string, items ...session.Session) {
		t.Helper()
		for _, row := range intSessAttentionWire(t, s, items...) {
			if _, ok := row["attention_count"]; ok {
				t.Fatalf("%s claimed a count: %v", label, row)
			}
		}
	}
	otherAssistant := base
	otherAssistant.ID = "b"
	otherAssistant.Assistant = session.AssistantCodex
	withoutCount("cross-assistant duplicate", base, otherAssistant)
	sameAssistant := base
	sameAssistant.ID = "c"
	withoutCount("same-assistant duplicate", base, sameAssistant)
	unbound := base
	unbound.ConversationID = ""
	unbound.Binding = session.BindingNoRecord
	withoutCount("unbound", unbound)
	unverified := base
	unverified.Observation = session.Observation{Freshness: session.FreshnessUnverified}
	withoutCount("unverified", unverified)
	missing := base
	missing.Observation = session.Observation{Freshness: session.FreshnessMissing}
	withoutCount("missing", missing)
	if err := s.store.Close(); err != nil {
		t.Fatal(err)
	}
	withoutCount("failed note read", base)
}

type intSessHumanInterventionWire struct {
	ID                 string `json:"id"`
	Kind               string `json:"kind"`
	SourceConversation string `json:"source_conversation"`
	SourceLabel        string `json:"source_label"`
	TargetConversation string `json:"target_conversation"`
	ResolvedAt         *int64 `json:"resolved_at"`
	SecretReceived     bool   `json:"secret_received"`
	Version            int64  `json:"version"`
}

func intSessHumanInterventionServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	source := session.Session{ID: "pane-source", Backend: session.BackendTmux, Assistant: session.AssistantCodex,
		ConversationID: "10000000-0000-4000-8000-000000000001", State: session.StateWorking, Label: "Manager"}
	target := session.Session{ID: "pane-target", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000002", State: session.StateWorking, Label: "Delivery"}
	p := &intSessPane{s: target}
	s := intSessPaneServer(t, p)
	s.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{source, target} }
	s.intSessConfigureInventory(app.Inventory{Terminals: []ports.TerminalHost{p}, Process: intSessFixedInventory{inv: session.Inventory{Complete: true, Sessions: []session.Session{source, target}}}})
	return s, source.ConversationID, target.ConversationID
}
func intSessHumanInterventionBody(source string) string {
	b, _ := json.Marshal(map[string]any{"source_conversation": source, "target_session": "pane-target", "kind": "answer",
		"title": "Choose a date", "summary": "The schedule needs a date.", "action": "Choose one date before the release continues.",
		"reason": "Only the person knows the preferred date.", "options": []map[string]string{{"label": "Tuesday", "draft": "Tuesday works."}, {"label": "Wednesday", "draft": "Wednesday works."}}})
	return string(b)
}
