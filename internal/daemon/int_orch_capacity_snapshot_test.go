package daemon

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

var intOrchUpdateCapacitySnapshot = flag.Bool("update", false, "rewrite testdata/capacity_measures.golden.json from capacityMeasures")

// intOrchMeasureShape is what one measure answers on a fresh directory, without its
// live numbers or its words: which fields of the reading it fills. Used,
// OldestAt and the counters are left out: whether they are zero is a live
// number too, and some come from caches this package's other tests fill.
type intOrchMeasureShape struct {
	Name string
	// HostDependent is a measure that reads this machine rather than the
	// state directory; only its presence is pinned.
	HostDependent   bool `json:",omitempty"`
	Known           bool `json:",omitempty"`
	Err             bool `json:",omitempty"`
	Note            bool `json:",omitempty"`
	HasDiskFree     bool `json:",omitempty"`
	WindowSeconds   bool `json:",omitempty"`
	DurableCounters bool `json:",omitempty"`
	Failing         bool `json:",omitempty"`
}

// intOrchHostDependentMeasures answer from the machine the test runs on: whether
// tmux is installed, and how long its temporary directory's path is.
var intOrchHostDependentMeasures = map[string]bool{
	capacity.TerminalCount:         true,
	"resources.disk_reserve_bytes": true,
}

func intOrchRenderMeasures(t *testing.T, s *Server, preserved []intOrchMeasureShape) []byte {
	t.Helper()
	measures := intOrchCapacity(s).Measures()
	shapes := preserved
	for name, m := range measures {
		if capacity.AreaOf(name) == "cloud" {
			continue // Checked on the assembled daemon.
		}
		if intOrchHostDependentMeasures[name] {
			shapes = append(shapes, intOrchMeasureShape{Name: name, HostDependent: true})
			continue
		}
		r := m()
		// Keep the disk reading's shape pinned without depending on free space.
		failing := r.Failing && name != capacity.MachineDiskLow
		shapes = append(shapes, intOrchMeasureShape{
			Name: name, Known: r.Known, Err: r.Err != "", Note: r.Note != "",
			HasDiskFree:     r.HasDiskFree,
			WindowSeconds:   r.WindowSeconds != 0,
			DurableCounters: r.DurableCounters,
			Failing:         failing,
		})
	}
	sort.Slice(shapes, func(i, j int) bool { return shapes[i].Name < shapes[j].Name })
	out, err := json.MarshalIndent(shapes, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(out, '\n')
}

// The shared snapshot was taken with partial transport fixtures. The daemon's
// production readers provide retention windows and replace the fixture's
// unavailable-port notes with counts. Pin those assembled shapes explicitly.
func intOrchAssembledCapacityShape(row intOrchMeasureShape) intOrchMeasureShape {
	switch row.Name {
	case "cache.pinned_read", "cache.session_inventory", "cache.source_answer":
		row.WindowSeconds = true
	case "cache.session_links", "cache.session_skills", "cache.terminal_screens",
		"icons.saved", "projectsync.clones", "projectsync.mirrored",
		"session.secret_handoff_pending", "sessions.activity_reads":
		row.Note = false
	}
	return row
}

func TestCapacityMeasuresMatchTheirSnapshot(t *testing.T) {
	path := filepath.Join("..", "transport", "http", "testdata", "capacity_measures.golden.json")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var wantShapes []intOrchMeasureShape
	if err := json.Unmarshal(want, &wantShapes); err != nil {
		t.Fatalf("%s is not a measure snapshot: %v", path, err)
	}
	var preserved []intOrchMeasureShape
	for i, shape := range wantShapes {
		if capacity.AreaOf(shape.Name) == "cloud" {
			preserved = append(preserved, shape)
		} else {
			wantShapes[i] = intOrchAssembledCapacityShape(shape)
		}
	}
	s := intOrchCapacityServer(t)
	inventory := *s.Inventory()
	inventory.Process = nil
	inventory.Terminals = nil
	inventory.DiscoverExternal = nil
	s.ConfigureInventory(inventory)
	got := intOrchRenderMeasures(t, s, preserved)
	if *intOrchUpdateCapacitySnapshot {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err = json.MarshalIndent(wantShapes, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got, append(want, '\n')) {
		return
	}
	var gotShapes []intOrchMeasureShape
	if err := json.Unmarshal(got, &gotShapes); err != nil {
		t.Fatal(err)
	}
	g, w := map[string]intOrchMeasureShape{}, map[string]intOrchMeasureShape{}
	for _, x := range gotShapes {
		g[x.Name] = x
	}
	for _, x := range wantShapes {
		w[x.Name] = x
	}
	for _, x := range wantShapes {
		if gv, ok := g[x.Name]; !ok {
			t.Errorf("%s is in the snapshot and nothing measures it", x.Name)
		} else if gv != x {
			t.Errorf("%s reads differently:\n got  %+v\n want %+v", x.Name, gv, x)
		}
	}
	for _, x := range gotShapes {
		if _, ok := w[x.Name]; !ok {
			t.Errorf("%s is measured and not in the snapshot", x.Name)
		}
	}
	if !t.Failed() {
		t.Errorf("%s differs from the measures in order or formatting; regenerate it with -update", path)
	}
}
