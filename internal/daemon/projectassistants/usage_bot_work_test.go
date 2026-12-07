package projectassistants

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/sainteye/clawdline/internal/adapters/projectassistantstore"
	"github.com/sainteye/clawdline/internal/app/workmetrics"
)

func TestWorkMetricsUsageGateAndUnavailableStore(t *testing.T) {
	f := newPAServerFixture(t, true)
	h := f.s.coreHandler()
	get := func(path string) (int, []byte) {
		w := (call{method: "GET", path: path, headers: map[string]string{machineHeader: f.machine}}).do(h)
		return w.Code, w.Body.Bytes()
	}
	const path = workmetrics.Path
	for _, tc := range []struct {
		method, url string
		headers     map[string]string
		status      int
	}{
		{http.MethodGet, path, nil, http.StatusUnauthorized},
		{http.MethodGet, path, map[string]string{"Authorization": "Bearer " + f.readonly}, http.StatusForbidden},
		{http.MethodPost, path, map[string]string{machineHeader: f.machine}, http.StatusMethodNotAllowed},
	} {
		got := call{method: tc.method, path: tc.url, headers: tc.headers}.do(h)
		if got.Code != tc.status {
			t.Fatalf("%s: status %d, body %s", tc.method, got.Code, got.Body)
		}
	}
	status, body := get(path)
	var refused struct{ Error string }
	if err := json.Unmarshal(body, &refused); err != nil || status != http.StatusServiceUnavailable || refused.Error != "work_metrics_unavailable" {
		t.Fatalf("missing source: %d %s", status, body)
	}
	if err := (projectassistantstore.Installer{}).Install(t.Context(), f.s.store.ProjectAssistantDatabase()); err != nil {
		t.Fatal(err)
	}
	status, body = get(path)
	var report workmetrics.Report
	if err := json.Unmarshal(body, &report); err != nil || status != http.StatusOK ||
		report.Requests != 0 || report.Main.MedianSeconds != nil || report.ObservedAt.IsZero() {
		t.Fatalf("read with machine credential: %d %s", status, body)
	}
	status, body = get(path + "?days=7&days=28")
	if err := json.Unmarshal(body, &refused); err != nil || status != http.StatusBadRequest || refused.Error != "bad_work_metrics_window" {
		t.Fatalf("invalid window: %d %s", status, body)
	}
}
