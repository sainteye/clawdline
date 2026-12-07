package capacityprobe

import (
	"slices"
	"testing"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func TestRegistryCollectAndPartialOverride(t *testing.T) {
	r := NewRegistry()
	r.Register("alpha", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{
			"alpha.one": func() capacity.Reading { return capacity.Reading{Known: true, Used: 1} },
			"alpha.two": func() capacity.Reading { return capacity.Reading{Known: true, Used: 2} },
		}
	})
	r.Register("beta", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{
			"beta.one": func() capacity.Reading { return capacity.Reading{Known: true, Used: 3} },
		}
	})
	r.Override("alpha", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{
			"alpha.one": func() capacity.Reading { return capacity.Reading{Known: true, Used: 99, Note: "overridden"} },
		}
	})
	r.Override("extra", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{
			"extra.row": func() capacity.Reading { return capacity.Reading{Known: true, Used: 7} },
		}
	})

	if got := r.Areas(); !slices.Equal(got, []string{"alpha", "beta"}) {
		t.Fatalf("Areas() = %v, want [alpha beta]", got)
	}
	all := r.Collect()
	if got := all["alpha.one"](); got.Used != 99 || got.Note != "overridden" {
		t.Fatalf("alpha.one = %+v, want Used=99 overridden", got)
	}
	if got := all["alpha.two"](); got.Used != 2 {
		t.Fatalf("partial override dropped sibling alpha.two: %+v", got)
	}
	if got := all["beta.one"](); got.Used != 3 {
		t.Fatalf("beta.one = %+v, want Used=3", got)
	}
	if got := all["extra.row"](); got.Used != 7 {
		t.Fatalf("extra.row = %+v, want Used=7", got)
	}
}

func TestRegistryZeroValueNilOverrideAndClonedMap(t *testing.T) {
	var r Registry
	shared := map[string]func() capacity.Reading{
		"alpha.one": func() capacity.Reading { return capacity.Reading{Known: true, Used: 5} },
	}
	r.Register("alpha", func() map[string]func() capacity.Reading { return shared })
	r.Override("alpha", func() map[string]func() capacity.Reading {
		return map[string]func() capacity.Reading{"alpha.one": nil}
	})

	got := r.MeasuresFor("alpha")
	if got["alpha.one"] == nil || got["alpha.one"]().Used != 5 {
		t.Fatalf("nil override clobbered valid base callback: %+v", got)
	}
	got["injected"] = func() capacity.Reading { return capacity.Reading{Known: true, Used: 99} }
	if _, leaked := shared["injected"]; leaked {
		t.Fatal("MeasuresFor returned backing map without cloning")
	}
}
