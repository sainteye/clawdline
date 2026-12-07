package squadhttp

import (
	"context"
	"encoding/json"
	"github.com/sainteye/clawdline/internal/adapters/store"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/workflow"
)

func TestWorkflowCapacityMeasuresStoredUsageAndReadFailures(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	core := &httptransport.SquadCore{Store: st}
	s := New(Options{Core: core})
	for _, name := range []string{capacity.WorkflowSnapshotBytes} {
		if r := s.squadCapacityMeasures()[name](); !r.Known || r.Used != 0 {
			t.Fatalf("fresh %s: %+v", name, r)
		}
	}
	snapshot, err := workflow.Seal(workflow.Snapshot{ProfileID: "clawdline", Version: "1", Source: "builtin"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.PrepareWorkflowLaunch(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	document, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int64{capacity.WorkflowSnapshotBytes: int64(len(document))} {
		if r := s.squadCapacityMeasures()[name](); !r.Known || r.Used != want {
			t.Fatalf("stored %s: %+v want %d", name, r, want)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{capacity.WorkflowSnapshotBytes} {
		if r := s.squadCapacityMeasures()[name](); r.Known || r.Err == "" {
			t.Fatalf("closed %s reported zero: %+v", name, r)
		}
	}
	core.Store = nil
	for _, name := range []string{capacity.WorkflowSnapshotBytes} {
		if r := s.squadCapacityMeasures()[name](); !r.Known || r.Used != 0 || r.Note != "no store attached" {
			t.Fatalf("detached %s: %+v", name, r)
		}
	}
}
