package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// The server list is a read, and nothing else is: a POST is refused by name.
func TestTheServerListRunsNothing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := &Server{inventory: app.Inventory{Process: todoProcesses{session.Inventory{Provenance: "ps", Complete: true}}}}
	rec := httptest.NewRecorder()
	s.devStacksRoute(rec, httptest.NewRequest(http.MethodPost, "/v1/devstacks", strings.NewReader(`{}`)))
	if rec.Code != http.StatusMethodNotAllowed || !strings.Contains(rec.Body.String(), `"method_not_allowed"`) {
		t.Fatalf("a POST: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	s.devStacksRoute(rec, httptest.NewRequest(http.MethodGet, "/v1/devstacks", nil))
	var reply contract.DevStacksReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("a GET on an empty machine: %d %s", rec.Code, rec.Body)
	}
	if reply.Stacks == nil || len(reply.Stacks) != 0 || reply.ObservedAt == 0 {
		t.Fatalf("answer %s", rec.Body)
	}
}
