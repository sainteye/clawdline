package observability

import (
	"sync"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/capacityprobe"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type capacityState struct {
	owner            *Service
	capacityRuntime  httptransport.ObservabilityCapacityRuntime
	registry         *capacityprobe.Registry
	capacityBeatOnce sync.Once
	capacityBeat     *capacityBeat
}

// Capacity exposes the background capacity operations used by the transport.
func (s *Service) Capacity() httptransport.ObservabilityCapacity { return s.capacity }

// WithCapacityArea overlays one area's measurements onto the default providers.
func (s *Service) WithCapacityArea(area string, provider func() map[string]func() capacity.Reading) {
	s.capacity.registry.Override(area, provider)
}

// BindRuntime attaches the shared transport readings before startup.
func (s *capacityState) BindRuntime(rt httptransport.ObservabilityCapacityRuntime) {
	s.capacityRuntime = rt
}

func (s *capacityState) store() *store.Store { return s.owner.store() }

func (s *capacityState) registerDefaultAreas() {
	defaults := map[string]capacityprobe.AreaProvider{
		"cache":    s.cacheCapacityMeasures,
		"callback": capacityprobe.CallbackMeasures,
		"console":  capacityprobe.ConsoleMeasures,
		"daemon":   s.daemonCapacityMeasures,
		"release":  capacityprobe.ReleaseMeasures,
		"store":    s.storeCapacityMeasures,
		"update":   capacityprobe.UpdateMeasures,
	}
	s.registry = capacityprobe.NewRegistry()
	for _, area := range capacity.Areas() {
		provider := defaults[area]
		if provider == nil {
			provider = func() map[string]func() capacity.Reading { return nil }
		}
		s.registry.Register(area, provider)
	}
}

// Measures collects a fresh set of readers for one pass. Readers may share
// a sample within the pass, but a sample is never carried into the next one.
func (s *capacityState) Measures() map[string]func() capacity.Reading { return s.registry.Collect() }

// MeasuresFor returns the readers registered for a single area.
func (s *capacityState) MeasuresFor(area string) map[string]func() capacity.Reading {
	return s.registry.MeasuresFor(area)
}

func noteReading(note string) func() capacity.Reading {
	return func() capacity.Reading { return capacity.Reading{Known: true, Note: note} }
}

func readValue[T any](read func() T) T {
	if read != nil {
		return read()
	}
	var zero T
	return zero
}

func readOrUnavailable(read func() capacity.Reading, detail string) func() capacity.Reading {
	if read != nil {
		return read
	}
	return func() capacity.Reading { return capacity.Unmeasured(detail) }
}
