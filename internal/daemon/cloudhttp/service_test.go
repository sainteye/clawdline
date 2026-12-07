package cloudhttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/auth"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type routeHarness struct {
	service           *Service
	handler           http.Handler
	dir, local, phone string
}

func newRouteHarness(t *testing.T, service *Service) *routeHarness {
	t.Helper()
	cfg := config.Config{Dir: service.stateDir, Host: "127.0.0.1", Port: 7757}
	handler, gate, err := daemonports.NewRouter(cfg, service)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	t.Cleanup(func() { _ = service.Close() })
	local, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	_, phone, err := gate.Authority().AddDevice("paired", auth.NewCaps(auth.Read, auth.Send), false)
	if err != nil {
		t.Fatal(err)
	}
	return &routeHarness{service: service, handler: handler, dir: cfg.Dir, local: local, phone: phone}
}

func (h *routeHarness) do(method, path, token, body string) *httptest.ResponseRecorder {
	return h.request(method, path, token, body, "")
}

func (h *routeHarness) request(method, path, token, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1:7757"+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if method == http.MethodPost || method == http.MethodPut || method == http.MethodDelete {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func (h *routeHarness) token(local bool) string {
	if local {
		return h.local
	}
	return h.phone
}

func refusalCode(rec *httptest.ResponseRecorder) string {
	return httptransport.ExtractRefusalCode(rec.Body.Bytes())
}
