package daemonports

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/config"
)

func TestDaemonGateAppliesTailscaleSettingsToStandaloneRoutes(t *testing.T) {
	cfg := config.Config{Dir: t.TempDir()}
	const host = "machine.tailnet-example.ts.net"
	if _, err := SettingsFile(cfg.Dir).Set(map[string]any{"remote": true, "tailscale_hostname": host}); err != nil {
		t.Fatal(err)
	}
	handler, gate, err := NewRouter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gate.Close)
	token, err := gate.LocalToken()
	if err != nil {
		t.Fatal(err)
	}
	core := NewHTTPServer(cfg)
	check := func(host string, status int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/v1/auth/status", nil)
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("host %q returned %d, want %d: %s", host, w.Code, status, w.Body)
		}
	}
	// NewRouter has no auth route mounted. The no-such-route answer shows the
	// host passed the gate, which refuses unknown hosts before route lookup.
	check(host, http.StatusNotImplemented)
	UpdateTailscale(core, nextconfig.Values{Raw: map[string]json.RawMessage{
		"remote": json.RawMessage("true"), "tailscale_hostname": json.RawMessage(`"unrelated.example.com"`),
	}})
	check("unrelated.example.com", http.StatusForbidden)
	check(host, http.StatusForbidden)
	core.UpdateTailscaleHost(true, host)
	check(host, http.StatusNotImplemented)
	core.UpdateTailscaleHost(false, host)
	check(host, http.StatusForbidden)
	check("localhost", http.StatusNotImplemented)
}
