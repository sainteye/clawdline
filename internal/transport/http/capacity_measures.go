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
	{"antigravity", (*Server).antigravityCapacityMeasures},
	{"artifacts", (*Server).artifactsCapacityMeasures},
	{"board", (*Server).boardCapacityMeasures},
	{"broker", (*Server).brokerCapacityMeasures},
	{"browser", (*Server).browserCapacityMeasures},
	{"cache", (*Server).cacheCapacityMeasures},
	{"callback", func(*Server) map[string]func() capacity.Reading { return capacityprobe.CallbackMeasures() }},
	{"cloud", (*Server).cloudCapacityMeasures},
	{"computer", (*Server).computerCapacityMeasures},
	{"console", func(*Server) map[string]func() capacity.Reading { return capacityprobe.ConsoleMeasures() }},
	{"daemon", (*Server).daemonCapacityMeasures},
	{"intent", (*Server).intentCapacityMeasures},
	{"iterm", (*Server).itermCapacityMeasures},
	{"memory", (*Server).memoryCapacityMeasures},
	{"places", (*Server).placesCapacityMeasures},
	{"projectassistant", (*Server).projectAssistantCapacityMeasures},
	{"projectfiles", (*Server).projectFilesCapacityMeasures},
	{"projectsync", (*Server).projectSyncCapacityMeasures},
	{"release", func(*Server) map[string]func() capacity.Reading { return capacityprobe.ReleaseMeasures() }},
	{"resources", (*Server).resourcesCapacityMeasures},
	{"session", (*Server).sessionCapacityMeasures},
	{"sessions", (*Server).sessionsCapacityMeasures},
	{"squad", (*Server).squadCapacityMeasures},
	{"squadpackage", (*Server).squadPackageCapacityMeasures},
	{"store", (*Server).storeCapacityMeasures},
	{"toollibrary", (*Server).toolLibraryCapacityMeasures},
	{"terminal", (*Server).terminalCapacityMeasures},
	{"update", func(*Server) map[string]func() capacity.Reading { return capacityprobe.UpdateMeasures() }},
	{"work", (*Server).workCapacityMeasures},
	{"work_gate", (*Server).workGateCapacityMeasures},
}

func (s *Server) measuresForArea(area string, fallback func(*Server) map[string]func() capacity.Reading) map[string]func() capacity.Reading {
	base := fallback(s)
	if s == nil || s.capacityAreaOverrides == nil {
		return base
	}
	fn := s.capacityAreaOverrides[area]
	if fn == nil {
		return base
	}
	merged := make(map[string]func() capacity.Reading, len(base))
	for name, m := range base {
		merged[name] = m
	}
	for name, m := range fn() {
		merged[name] = m
	}
	return merged
}
