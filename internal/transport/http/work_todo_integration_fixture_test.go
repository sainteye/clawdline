package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/auth"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// ownTodoServer is a daemon whose live registry holds one assistant Session,
// the one a Session writing its own to-dos resolves to.
func ownTodoServer(t *testing.T) (*Server, *pane) {
	t.Helper()
	p := &pane{s: session.Session{ID: "pane-4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000004", State: session.StateWorking}}
	s := paneServer(t, p)
	s.broker.Live = func(context.Context) []session.Session { return []session.Session{p.s} }
	return s, p
}

func agentWorkV2Request(method, path, body, key string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	return req.WithContext(context.WithValue(req.Context(), accessKey{}, access{
		machine: true, verdict: auth.Verdict{Allowed: true},
	}))
}

func todoBatch(texts ...string) string {
	rows := make([]map[string]string, 0, len(texts))
	for _, t := range texts {
		rows = append(rows, map[string]string{"text": t})
	}
	b, _ := json.Marshal(map[string]any{"todos": rows})
	return string(b)
}

func ownTodoRows(t *testing.T, s *Server, conversation string) []directTodoV2Wire {
	t.Helper()
	rec := httptest.NewRecorder()
	s.workV2Route(rec, personWorkV2Request(http.MethodGet, "/v1/work/v2/session-todos/pane-4", "", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("person read: %d %s", rec.Code, rec.Body)
	}
	var page struct {
		Direct []directTodoV2Wire `json:"direct_todos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page.Direct
}
