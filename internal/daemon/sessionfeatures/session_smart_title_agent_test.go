package sessionfeatures

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// `clawdline session smart-title` runs with this machine's orchestrator token.
// On 2026-11-13 it was first sent to /v1/sessions/<id>/smart-title, which
// answered 403 to that token: the command could never rename anything.
func TestAnAgentSmartNamesItsSessionThroughTheOrchestratorRoute(t *testing.T) {
	item := session.Session{ID: "%19", Backend: session.BackendTmux,
		Assistant: session.AssistantClaude, State: session.StateIdle}
	s, router := serviceForTitle(t, item)
	s.firstSessionRequest = func(session.Session) (string, error) { return "Swap the API and finish the UI", nil }
	s.nameSession = func(context.Context, string, string) (string, error) { return "Swap the API and finish the UI", nil }
	ask := func(path, key string) *httptest.ResponseRecorder {
		return router.call(http.MethodPost, path, "", key, router.machine)
	}
	if rec := ask("/v1/sessions/%2519/smart-title", "k1"); rec.Code != http.StatusForbidden {
		t.Fatalf("the paired-device route answered the agent token %d %s", rec.Code, rec.Body)
	}
	if rec := ask("/v1/orchestrator/sessions/%2519/smart-title", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("a smart-title without its key answered %d %s", rec.Code, rec.Body)
	}
	rec := ask("/v1/orchestrator/sessions/%2519/smart-title", "k2")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Swap the API and finish the UI") {
		t.Fatalf("the agent route did not name the Session: %d %s", rec.Code, rec.Body)
	}
}
