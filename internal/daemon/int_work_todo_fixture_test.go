package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// intWorkOwnTodoServer is a daemon whose live registry holds one assistant Session,
// the one a Session writing its own to-dos resolves to.
func intWorkOwnTodoServer(t *testing.T) (*intWorkFixture, *intWorkPane) {
	t.Helper()
	p := &intWorkPane{s: session.Session{ID: "pane-4", Backend: session.BackendTmux, Assistant: session.AssistantClaude,
		ConversationID: "10000000-0000-4000-8000-000000000004", State: session.StateWorking}}
	s := intWorkPaneServer(t, p)
	s.broker.Host.Live = func(context.Context) []session.Session { return []session.Session{p.s} }
	return s, p
}

func (s *intWorkFixture) intWorkAgentRequest(method, path, body, key string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	s.intWorkAuthorizeMachine(req)
	return req
}

func intWorkOwnTodoRows(t *testing.T, s *intWorkFixture) []intWorkTodoWire {
	t.Helper()
	rec := httptest.NewRecorder()
	s.intWorkServe(rec, intWorkPersonRequest(http.MethodGet, "/v1/work/v2/session-todos/pane-4", "", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("person read: %d %s", rec.Code, rec.Body)
	}
	var page struct {
		Direct []intWorkTodoWire `json:"direct_todos"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page.Direct
}
