package capacityprobe

import (
	"testing"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func TestStatelessAreasCoverEveryRegisteredRow(t *testing.T) {
	areas := map[string]func() map[string]func() capacity.Reading{
		"callback": CallbackMeasures,
		"console":  ConsoleMeasures,
		"release":  ReleaseMeasures,
		"update":   UpdateMeasures,
	}
	registeredByArea := map[string]map[string]bool{}
	for _, row := range capacity.Register() {
		area := capacity.AreaOf(row.Name)
		if _, tracked := areas[area]; !tracked {
			continue
		}
		if registeredByArea[area] == nil {
			registeredByArea[area] = map[string]bool{}
		}
		registeredByArea[area][row.Name] = true
	}
	for area, fn := range areas {
		got := fn()
		want := registeredByArea[area]
		for name := range want {
			if got[name] == nil {
				t.Errorf("area %q missing measure for %s", area, name)
			}
		}
		for name := range got {
			if !want[name] {
				t.Errorf("area %q measures unregistered or wrong-area row %s", area, name)
			}
		}
	}
}

func TestPerformanceMeasuresAreRegistered(t *testing.T) {
	registered := map[string]bool{}
	for _, row := range capacity.Register() {
		registered[row.Name] = true
	}
	perf := PerformanceMeasures()
	if len(perf) == 0 {
		t.Fatal("PerformanceMeasures returned empty map")
	}
	for name, fn := range perf {
		if !registered[name] {
			t.Errorf("PerformanceMeasures contains unregistered row %s", name)
		}
		if r := fn(); !r.Known || r.Note == "" {
			t.Errorf("PerformanceMeasures[%s] = %+v, want Known=true with Note", name, r)
		}
	}
}
