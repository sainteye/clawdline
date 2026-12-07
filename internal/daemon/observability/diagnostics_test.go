package observability

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func TestAPairedDeviceReadsTheCapacityPanel(t *testing.T) {
	t.Setenv("CLAWDLINE_NEXT_TICK", "1h")
	f := newGateFixture(t)
	st, err := store.Open(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f.svc.BindRuntime(Runtime{Store: func() *store.Store { return st }})
	f.svc.capacity.BindRuntime(daemonports.ObservabilityCapacityRuntime{
		Diagnostics: func(_ context.Context, d *contract.Diagnostics) { d.Port = 7757 },
	})
	var samples atomic.Int64
	f.svc.WithCapacityArea("store", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{
			capacity.StoreDB: func() capacity.Reading {
				samples.Add(1)
				return capacity.Reading{Known: true, Used: httptransport.CapacityLimit(capacity.StoreDB)}
			},
		}
	})
	f.svc.capacity.StartCapacity(t.Context())
	var panel contract.CapacityPanel
	for deadline := time.Now().Add(3 * time.Second); panel.Capacity.Beat.Passes == 0; time.Sleep(time.Millisecond) {
		rec := f.do(http.MethodGet, capacityPath, f.read, "")
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &panel) != nil {
			t.Fatalf("paired reader: %d %s", rec.Code, rec.Body)
		}
		if strings.Contains(rec.Body.String(), f.dir) || strings.Contains(rec.Body.String(), `"dir"`) {
			t.Fatalf("the panel named this disk: %s", rec.Body)
		}
		if time.Now().After(deadline) {
			t.Fatal("capacity did not finish a pass")
		}
	}
	if panel.Completions == nil || panel.CompletionsError != "" {
		t.Fatalf("completion counts: %+v %q", panel.Completions, panel.CompletionsError)
	}
	if row := entry(t, panel.Capacity, capacity.StoreDB); row.State != contract.CapacityStateFull || !row.Exhausted {
		t.Fatalf("store.db = %+v", row)
	}
	rec := f.do(http.MethodGet, diagnosticsPath, f.local, "")
	var diagnostics contract.Diagnostics
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &diagnostics) != nil ||
		diagnostics.OK || diagnostics.Dir != f.dir || diagnostics.Port != 7757 ||
		diagnostics.Capacity.Beat.Passes != panel.Capacity.Beat.Passes {
		t.Fatalf("owner diagnostics: %d %s", rec.Code, rec.Body)
	}
	if rec := f.do(http.MethodGet, diagnosticsPath, f.read, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("the paired device read owner diagnostics: %d", rec.Code)
	}
	if rec := f.do(http.MethodGet, capacityPath, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated capacity request: %d", rec.Code)
	}
	if got := samples.Load(); got != 1 {
		t.Fatalf("HTTP reads started extra measurements: %d samples", got)
	}
}
