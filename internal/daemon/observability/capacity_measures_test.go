package observability

import (
	"testing"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func TestWithCapacityAreaOverridesAreaMeasurements(t *testing.T) {
	s := capacityServer(t)
	s.owner.WithCapacityArea("update", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{
			capacity.UpdateRefreshSeconds: func() capacity.Reading {
				return capacity.Reading{Known: true, Used: 42, Note: "injected override"}
			},
		}
	})
	s.owner.WithCapacityArea("custom_area", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{
			"custom.row": func() capacity.Reading {
				return capacity.Reading{Known: true, Used: 7, Note: "extra area"}
			},
		}
	})
	all := s.Measures()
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
	// Extra registered areas are included in Measures().
	extra := all["custom.row"]
	if extra == nil {
		t.Fatal("extra registered area missing")
	}
	if got := extra(); got.Used != 7 {
		t.Fatalf("extra registered area got %+v, want Used=7", got)
	}
}
