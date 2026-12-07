package sessions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func newSessionRouter(t *testing.T, cfg config.Config, svc *Service, runtime Runtime) (http.Handler, *httptransport.GateHandle) {
	t.Helper()
	h, gate, err := daemonports.NewRouter(cfg, svc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	runtime.Authority = gate.Authority
	svc.BindRuntime(runtime)
	t.Cleanup(func() { _ = svc.Close() })
	return h, gate
}

func withBearer(r *http.Request, token string) *http.Request {
	r.Host = "127.0.0.1:7757"
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func TestFocusUsesTheDecodedSessionIDAndRequiresSend(t *testing.T) {
	dir := t.TempDir()
	var focused []string
	h, gate := newSessionRouter(t, config.Config{Dir: dir}, New(Options{StateDir: dir}), Runtime{
		Focus: func(_ context.Context, id string) (session.Session, error) {
			focused = append(focused, id)
			return session.Session{}, nil
		},
	})
	_, reader, err := gate.Authority().AddDeviceWithPermission("reader", true)
	if err != nil {
		t.Fatal(err)
	}
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	focus := func(token string) *httptest.ResponseRecorder {
		req := withBearer(httptest.NewRequest(http.MethodPost, "/v1/sessions/%254/focus", nil), token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := focus(reader); rec.Code != http.StatusForbidden || len(focused) != 0 {
		t.Fatalf("read-only focus: %d %s, focused %q", rec.Code, rec.Body, focused)
	}
	rec := focus(local)
	var reply contract.FocusResult
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK || !reply.OK || reply.ID != "%4" {
		t.Fatalf("local focus: %d %s (%v)", rec.Code, rec.Body, err)
	}
	if len(focused) != 1 || focused[0] != "%4" {
		t.Fatalf("focused %q, want one call for %%4", focused)
	}
}
