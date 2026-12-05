package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/config"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type probeRegistrar struct{}

func (probeRegistrar) Routes() []httptransport.RouteBinding {
	return []httptransport.RouteBinding{
		{
			Route: httptransport.Route{Method: http.MethodGet, Pattern: "/v1/_test/registrar-probe"},
			Handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
			},
		},
	}
}

func TestDaemonNewWiresProductionPortsAndExtensions(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(t.TempDir(), "state")
	cfg := config.Config{Dir: dir, Host: "127.0.0.1", Port: 7799}
	called := make(chan struct{}, 1)
	srv, err := daemon.New(cfg,
		httptransport.WithRouteRegistrar(probeRegistrar{}),
		httptransport.WithCapacityMeasures("daemon", func() map[string]func() capacity.Reading {
			select {
			case called <- struct{}{}:
			default:
			}
			return map[string]func() capacity.Reading{}
		}),
	)
	if err != nil {
		t.Fatalf("daemon.New: %v", err)
	}
	t.Cleanup(func() {
		_ = srv.StopCodeGraph(context.Background())
		_ = srv.CloseTaskResources()
		_ = srv.CloseComputer()
		srv.StopGitHub()
	})
	srv.SetVersion("dev-test")

	token, _, err := srv.CloudCredentials()
	if err != nil {
		t.Fatalf("CloudCredentials: %v", err)
	}
	h := srv.Handler()

	// Verify Doctor port wired by daemon.New responds 200 with contract shape.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7799/v1/doctor", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var doc contract.DoctorReport
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &doc) != nil || doc.Version != "dev-test" {
		t.Fatalf("/v1/doctor: %d %s", rec.Code, rec.Body.String())
	}

	// Verify Jira port wired by daemon.New responds disconnected cleanly.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7799/v1/integrations/jira", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
		t.Fatalf("/v1/integrations/jira: %d %s", rec.Code, rec.Body.String())
	}

	// Verify Capacity beat invokes registered area measures and /v1/capacity answers 200.
	capCtx, cancelCap := context.WithCancel(context.Background())
	srv.StartCapacity(capCtx)
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		cancelCap()
		t.Fatal("expected WithCapacityMeasures provider to be invoked")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7799/v1/capacity", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			cancelCap()
			t.Fatalf("/v1/capacity: %d %s", rec.Code, rec.Body.String())
		}
		var panel contract.CapacityPanel
		if err := json.Unmarshal(rec.Body.Bytes(), &panel); err == nil && panel.Capacity.Beat.Passes >= 1 {
			break
		}
		if time.Now().After(deadline) {
			cancelCap()
			t.Fatal("timed out waiting for first capacity pass to settle")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancelCap()

	// Verify RouteRegistrar plugin route is registered and reachable behind the gate.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7799/v1/_test/registrar-probe", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("registered route: %d %s", rec.Code, rec.Body.String())
	}
}
