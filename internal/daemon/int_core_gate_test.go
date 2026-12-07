package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/transport/cloud"
)

// The open health says it is alive, and the two things about the door a page
// needs before it is let in (TestHealthAnswersTheDoor), and nothing else; the
// rest is behind this machine's own token.
func TestHealthAndDiagnostics(t *testing.T) {
	s := intSessNew(t)
	h := s.Handler()
	local, machine := intSessCredentials(t, s)
	_, send := intSessDevice(t, s, "sender", true)
	_, read := intSessDevice(t, s, "reader", false)
	dirJSON, err := json.Marshal(s.cfg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	dirField := `"dir":` + string(dirJSON)

	rec := intCoreCall{method: http.MethodGet, path: "/v1/health"}.do(h)
	var open map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &open); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("health: %d %s", rec.Code, rec.Body)
	}
	var keys []string
	for k := range open {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if strings.Join(keys, ",") != "api_level,at,authed,ok,password,served_by" || strings.Contains(rec.Body.String(), s.cfg.Dir) {
		t.Fatalf("the open health says more than it should: %s", rec.Body)
	}

	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    int
	}{
		{"no token", nil, http.StatusUnauthorized},
		{"an operating paired device", map[string]string{"Authorization": "Bearer " + send}, http.StatusForbidden},
		{"a read-only paired device", map[string]string{"Authorization": "Bearer " + read}, http.StatusForbidden},
		{"a device actor using the local token", map[string]string{"Authorization": "Bearer " + local, "X-Clawdline-Actor": "device"}, http.StatusForbidden},
		// A good machine token on a device's route: refused, and told it is the
		// wrong credential rather than a missing one.
		{"the machine token", map[string]string{"X-Clawdline-Orchestrator": machine}, http.StatusForbidden},
		{"this machine's token", map[string]string{"Authorization": "Bearer " + local}, http.StatusOK},
	} {
		health := intCoreCall{method: http.MethodGet, path: "/v1/health", headers: tc.headers}.do(h)
		var self contract.Health
		if err := json.Unmarshal(health.Body.Bytes(), &self); err != nil || health.Code != http.StatusOK ||
			self.LocalOwner != (tc.want == http.StatusOK) || health.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("health, %s: %d %s (decode: %v)", tc.name, health.Code, health.Body, err)
		}
		rec := intCoreCall{method: http.MethodGet, path: "/v1/diagnostics", headers: tc.headers}.do(h)
		if rec.Code != tc.want {
			t.Errorf("diagnostics, %s: %d %s", tc.name, rec.Code, rec.Body)
		}
		if tc.want != http.StatusOK && strings.Contains(rec.Body.String(), s.cfg.Dir) {
			t.Errorf("diagnostics, %s: the path leaked", tc.name)
		}
		if tc.want == http.StatusOK && !strings.Contains(rec.Body.String(), dirField) {
			t.Errorf("diagnostics: %s", rec.Body)
		}
	}

	router := cloud.Router{Handler: h, Host: "127.0.0.1:7757", Authorize: func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+local)
	}}
	reply, err := router.Do(context.Background(), cloudops.LocalRequest{Path: "/v1/health", Viewer: "paired-viewer"})
	if err != nil {
		t.Fatal(err)
	}
	var relayed contract.Health
	if err := json.Unmarshal(reply.Body, &relayed); err != nil || reply.Status != http.StatusOK || relayed.LocalOwner {
		t.Fatalf("Cloud viewer: %d %s (decode: %v)", reply.Status, reply.Body, err)
	}
}
