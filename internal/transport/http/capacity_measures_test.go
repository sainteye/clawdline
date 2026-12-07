package http

import (
	"testing"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// Each capacity_measures_<area>.go measures only rows its register area
// declares, so a measure cannot drift away from the bound it reads, and no
// row is measured by two files, where the merge would keep only one.
func RunEveryMeasureIsInItsBoundsArea(t *testing.T, mount MountBrowser) {
	s := capacityServer(t)
	mount(s, s.cfg)
	rt := s.capacityFixture()
	registered := map[string]bool{}
	for _, e := range capacity.Register() {
		registered[e.Name] = true
	}
	measuredIn := map[string]string{}
	for _, area := range capacity.Areas() {
		for name := range rt.MeasuresFor(area) {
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
