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
