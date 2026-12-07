package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
)

// W8: the routes the Swift app's sessions still call, as this daemon answers
// them before that app is stopped.

func w8Server(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return &Server{broker: &orchestrator.Broker{Store: st, Tasks: taskdir.New(dir), Dir: dir}, store: st}
}

func w8Request(method, target, body string, machine bool, header map[string]string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return req.WithContext(context.WithValue(req.Context(), accessKey{}, access{machine: machine}))
}

// The address book is the orchestrator token's.
func TestTheAddressBookIsRefusedByName(t *testing.T) {
	s := w8Server(t)
	rec := httptest.NewRecorder()
	orchestratorTestHandler(t, s, "/v1/orchestrator/sessions")(rec, w8Request(http.MethodGet, "/v1/orchestrator/sessions", "", false, nil))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "a wait can name") {
		t.Fatalf("address book without the token: %d %s", rec.Code, rec.Body)
	}
}
