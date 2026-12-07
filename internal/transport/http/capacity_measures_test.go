package http

import (
	"maps"
	"slices"
	"sort"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// Each capacity_measures_<area>.go measures only rows its register area
// declares, so a measure cannot drift away from the bound it reads, and no
// row is measured by two files, where the merge would keep only one.
func RunEveryMeasureIsInItsBoundsArea(t *testing.T, mount MountBrowser) {
	s := capacityServer(t)
	mount(s, s.cfg)
	measureAreas := maps.Clone(s.capacityAreaOverrides)
	for _, a := range capacityMeasureAreas {
		if _, mounted := measureAreas[a.area]; !mounted {
			measureAreas[a.area] = func() map[string]func() capacity.Reading { return a.measures(s) }
		}
	}
	var areas []string
	for name := range measureAreas {
		areas = append(areas, name)
	}
	sort.Strings(areas)
	want := slices.Clone(capacity.Areas())
	sort.Strings(want)
	if !slices.Equal(areas, want) {
		t.Errorf("measure areas %v, register areas %v", areas, want)
	}
	registered := map[string]bool{}
	for _, e := range capacity.Register() {
		registered[e.Name] = true
	}
	measuredIn := map[string]string{}
	for area, measures := range measureAreas {
		for name := range measures() {
			if !registered[name] {
				t.Errorf("capacity_measures_%s.go measures %s, which is not a registered row", area, name)
			}
			if got := capacity.AreaOf(name); got != area {
				t.Errorf("%s is measured in capacity_measures_%s.go; its bound is in area %q", name, area, got)
			}
			if other, dup := measuredIn[name]; dup {
				t.Errorf("%s is measured in both %s and %s", name, other, area)
			}
			measuredIn[name] = area
		}
	}
}

func TestWithCapacityAreaOverridesAreaMeasurements(t *testing.T) {
	s := capacityServer(t)
	WithCapacityArea("update", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{
			capacity.UpdateRefreshSeconds: func() capacity.Reading {
				return capacity.Reading{Known: true, Used: 42, Note: "injected override"}
			},
		}
	})(s)
	WithCapacityArea("custom_area", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{
			"custom.row": func() capacity.Reading {
				return capacity.Reading{Known: true, Used: 7, Note: "extra area"}
			},
		}
	})(s)
	all := s.capacityMeasures()
	m := all[capacity.UpdateRefreshSeconds]
	if m == nil {
		t.Fatal("override measure missing")
	}
	got := m()
	if !got.Known || got.Used != 42 || got.Note != "injected override" {
		t.Fatalf("got %+v, want Used=42 Note='injected override'", got)
	}
	// Sibling rows in the same area remain intact on a partial override.
	if all[capacity.UpdateFetchTimeoutSeconds] == nil {
		t.Fatal("partial area override dropped sibling row update.fetch_timeout_seconds")
	}
	// Extra registered areas are included in capacityMeasures().
	extra := all["custom.row"]
	if extra == nil {
		t.Fatal("extra registered area missing")
	}
	if got := extra(); got.Used != 7 {
		t.Fatalf("extra registered area got %+v, want Used=7", got)
	}
}
