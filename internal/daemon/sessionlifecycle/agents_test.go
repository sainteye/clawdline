package sessionlifecycle

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/subagents"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestAgentTranscriptPathSplitsBeforeItDecodes(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/v1/sessions/%25fixture/agents/agent_fixture?limit=40", nil)
	sessionID, agentID, ok := agentPath(request)
	if !ok || sessionID != "%fixture" || agentID != "agent_fixture" {
		t.Fatalf("got session=%q agent=%q ok=%v", sessionID, agentID, ok)
	}
	svc := New()
	handler, gate := mountRoute(t, "/v1/sessions/", httptransport.PolicySessions, func(w http.ResponseWriter, r *http.Request) {
		if !svc.HandleSessionRoute(w, r) {
			httptransport.WriteNoSuchRoute(w, r)
		}
	})
	token, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/v1/sessions/root/agents/../other",
		"/v1/sessions/root/agents/agent%2Fother",
		"/v1/sessions/root/agents/",
	} {
		req := localRequest(http.MethodGet, path, "")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code < 400 {
			t.Fatalf("unsafe path %q answered %d", path, w.Code)
		}
	}
}

func TestAgentTranscriptPageReadsAntigravitySubagent(t *testing.T) {
	home := t.TempDir()
	parentID := "40000000-0000-4000-8000-000000000001"
	subID := "40000000-0000-4000-8000-000000000002"
	parentPath, ok := transcript.AntigravityPathForApp(home, "antigravity-acp", parentID)
	if !ok {
		t.Fatal("failed to build parent path")
	}
	subPath, ok := transcript.AntigravityPathForApp(home, "antigravity-acp", subID)
	if !ok {
		t.Fatal("failed to build subagent path")
	}
	for _, p := range []string{parentPath, subPath} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	rowLine := func(step int, src, typ, content string, tools []map[string]any) string {
		m := map[string]any{
			"step_index": step,
			"source":     src,
			"type":       typ,
			"status":     "DONE",
			"created_at": time.Date(2026, 12, 2, 10, 0, step, 0, time.UTC).Format(time.RFC3339),
		}
		if content != "" {
			m["content"] = content
		}
		if len(tools) > 0 {
			m["tool_calls"] = tools
		}
		b, _ := json.Marshal(m)
		return string(b) + "\n"
	}
	parentBody := rowLine(0, "MODEL", "PLANNER_RESPONSE", "", []map[string]any{
		{"name": "invoke_subagent", "args": map[string]any{"Role": "Reviewer", "TypeName": "research"}},
	}) + rowLine(1, "MODEL", "GENERIC", "Created the following subagent:\n{\"conversationId\":\""+subID+"\"}\n", nil)
	if err := os.WriteFile(parentPath, []byte(parentBody), 0o600); err != nil {
		t.Fatal(err)
	}
	subBody := rowLine(0, "SYSTEM", "SYSTEM_MESSAGE",
		"The following is a <SYSTEM_MESSAGE>\n<SYSTEM_MESSAGE>\n[Message] timestamp=2026-12-02T10:00:00Z sender="+parentID+" priority=HIGH content=Check boundary invariants\n</SYSTEM_MESSAGE>", nil) +
		rowLine(1, "MODEL", "PLANNER_RESPONSE", "All boundary invariants hold.", nil)
	if err := os.WriteFile(subPath, []byte(subBody), 0o600); err != nil {
		t.Fatal(err)
	}

	item := session.Session{
		ID:             "owned:acp:test",
		Assistant:      session.AssistantAntigravity,
		Backend:        session.BackendOwned,
		ConversationID: parentID,
	}
	reader := subagents.New(home)
	svc := New()
	svc.BindRuntime(daemonports.SessionLifecycleRuntime{
		AgentPath: reader.AgentPath,
		Actions: func() daemonports.SessionLifecycleActions {
			return testActions{read: func(context.Context) session.Inventory {
				return session.Inventory{Complete: true, Sessions: []session.Session{item}}
			}}
		},
		TranscriptEntry: func(e transcript.Entry, _ time.Time) contract.TranscriptEntry {
			return contract.TranscriptEntry{Role: e.Kind, Text: e.Text}
		},
	})
	w := httptest.NewRecorder()
	if !svc.HandleSessionRoute(w, localRequest(http.MethodGet, "/v1/sessions/"+item.ID+"/agents/"+subID+"?limit=20", "")) {
		t.Fatal("agent transcript route was not handled")
	}
	var page contract.TranscriptPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != http.StatusOK {
		t.Fatalf("agent transcript: %d %s (%v)", w.Code, w.Body, err)
	}
	if page.Evidence != contract.EvidenceTranscript || len(page.Entries) != 2 {
		t.Fatalf("antigravity agent page=%+v", page)
	}
	if page.Entries[0].Role != "user" || page.Entries[0].Text != "Check boundary invariants" ||
		page.Entries[1].Role != "assistant" || page.Entries[1].Text != "All boundary invariants hold." {
		t.Fatalf("unexpected entries=%+v", page.Entries)
	}
}
