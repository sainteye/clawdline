package observability

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	adapter "github.com/sainteye/clawdline/internal/adapters/workmetrics"
	"github.com/sainteye/clawdline/internal/app/workmetrics"
)

func TestWorkMetricsUsageGateAndUnavailableStore(t *testing.T) {
	u := newUsageFixture(t)
	WithBotWorkMetrics(adapter.NewReader)(u.s)
	const path = workmetrics.Path
	for _, tc := range []struct {
		method, url string
		headers     map[string]string
		status      int
	}{
		{http.MethodGet, path, nil, http.StatusUnauthorized},
		{http.MethodGet, path, map[string]string{"Authorization": "Bearer " + u.f.read}, http.StatusForbidden},
		{http.MethodPost, path, map[string]string{machineHeader: u.f.machine}, http.StatusMethodNotAllowed},
	} {
		got := call{method: tc.method, path: tc.url, headers: tc.headers}.do(u.h)
		if got.Code != tc.status {
			t.Fatalf("%s: status %d, body %s", tc.method, got.Code, got.Body)
		}
	}
	status, body := u.get(path, nil)
	var refused struct{ Error string }
	if err := json.Unmarshal(body, &refused); err != nil || status != http.StatusServiceUnavailable || refused.Error != "work_metrics_unavailable" {
		t.Fatalf("missing source: %d %s", status, body)
	}
	if err := (projectassistantstore.Installer{}).Install(t.Context(), u.st.ProjectAssistantDatabase()); err != nil {
		t.Fatal(err)
	}
	status, body = u.get(path, nil)
	var report workmetrics.Report
	if err := json.Unmarshal(body, &report); err != nil || status != http.StatusOK ||
		report.Requests != 0 || report.Main.MedianSeconds != nil || report.ObservedAt.IsZero() {
		t.Fatalf("read with machine credential: %d %s", status, body)
	}
	status, body = u.get(path+"?days=7&days=28", nil)
	if err := json.Unmarshal(body, &refused); err != nil || status != http.StatusBadRequest || refused.Error != "bad_work_metrics_window" {
		t.Fatalf("invalid window: %d %s", status, body)
	}
}
