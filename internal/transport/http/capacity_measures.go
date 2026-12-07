package http

import (
	"github.com/sainteye/clawdline/internal/app/capacityprobe"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// capacityMeasureAreas is one entry per register area (capacity.Areas), each
// measuring the rows declared in the capacity package's register_<area>.go.
// Stateless areas live in internal/app/capacityprobe; callers may also override
// or register areas via WithCapacityArea.
var capacityMeasureAreas = []struct {
	area     string
	measures func(*Server) map[string]func() capacity.Reading
}{
	{"antigravity", func(*Server) map[string]func() capacity.Reading { return nil }}, // Provided by the antigravity module.
	{"artifacts", func(*Server) map[string]func() capacity.Reading { return nil }},   // Provided by sessions and voicecopilot.
	{"board", func(*Server) map[string]func() capacity.Reading { return nil }},       // Provided by the workv2 module.
	{"broker", func(*Server) map[string]func() capacity.Reading { return nil }},      // Provided by the orchestrator module.
	{"browser", func(*Server) map[string]func() capacity.Reading { return nil }},     // Provided by the browser module.
	{"cache", (*Server).cacheCapacityMeasures},
	{"callback", func(*Server) map[string]func() capacity.Reading { return capacityprobe.CallbackMeasures() }},
	{"cloud", func(*Server) map[string]func() capacity.Reading { return nil }},    // Provided by cloudhttp and observability modules.
	{"computer", func(*Server) map[string]func() capacity.Reading { return nil }}, // Provided by the computer module.
	{"console", func(*Server) map[string]func() capacity.Reading { return capacityprobe.ConsoleMeasures() }},
	{"daemon", (*Server).daemonCapacityMeasures},
	{"intent", func(*Server) map[string]func() capacity.Reading { return nil }},       // Provided by the sessionfeatures module.
	{"iterm", func(*Server) map[string]func() capacity.Reading { return nil }},        // Provided by the sessions module.
	{"memory", func(*Server) map[string]func() capacity.Reading { return nil }},       // Provided by the projectsops module.
	{"places", func(*Server) map[string]func() capacity.Reading { return nil }},       // Provided by the projectsops module.
	{"projectfiles", func(*Server) map[string]func() capacity.Reading { return nil }}, // Provided by the projectsops module.
	{"projectsync", func(*Server) map[string]func() capacity.Reading { return nil }},  // Provided by the projectsops module.
	{"release", func(*Server) map[string]func() capacity.Reading { return capacityprobe.ReleaseMeasures() }},
	{"resources", func(*Server) map[string]func() capacity.Reading { return nil }}, // Provided by the orchestrator module.
	{"session", func(*Server) map[string]func() capacity.Reading { return nil }},   // Provided by the sessions module.
	{"sessions", func(*Server) map[string]func() capacity.Reading { return nil }},  // Provided by the sessions module.
	{"store", (*Server).storeCapacityMeasures},
	{"toollibrary", func(*Server) map[string]func() capacity.Reading { return nil }}, // Provided by the configuration module.
	{"terminal", func(*Server) map[string]func() capacity.Reading { return nil }},    // Provided by the sessions module.
	{"update", func(*Server) map[string]func() capacity.Reading { return capacityprobe.UpdateMeasures() }},
	{"work", func(*Server) map[string]func() capacity.Reading { return nil }},
	{"work_gate", func(*Server) map[string]func() capacity.Reading { return nil }},
}

func (s *Server) capacityRegistry() *capacityprobe.Registry {
	reg := capacityprobe.NewRegistry()
	for _, entry := range capacityMeasureAreas {
		area := entry.area
		fn := entry.measures
		reg.Register(area, func() map[string]func() capacity.Reading {
			return fn(s)
		})
	}
	if s != nil {
		for area, fn := range s.capacityAreaOverrides {
			reg.Override(area, fn)
		}
	}
	return reg
}

func noteReading(note string) func() capacity.Reading {
	return func() capacity.Reading { return capacity.Reading{Known: true, Note: note} }
}
