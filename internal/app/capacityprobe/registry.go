package capacityprobe

import (
	"slices"
	"sync"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// AreaProvider builds the per-row capacity measurement callbacks for one area.
type AreaProvider func() map[string]func() capacity.Reading

// Registry collects capacity measurement providers by area and merges partial
// or full area overrides without losing sibling rows in the same area.
// The zero value is ready to use and safe for concurrent access.
type Registry struct {
	mu        sync.RWMutex
	order     []string
	providers map[string]AreaProvider
	overrides map[string]AreaProvider
}

// NewRegistry constructs an empty capacity measurement registry.
func NewRegistry() *Registry {
	return &Registry{
		providers: map[string]AreaProvider{},
		overrides: map[string]AreaProvider{},
	}
}

// Register binds the default provider for area, preserving first registration order.
func (r *Registry) Register(area string, provider AreaProvider) {
	if area == "" || provider == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.providers == nil {
		r.providers = map[string]AreaProvider{}
	}
	if _, exists := r.providers[area]; !exists {
		r.order = append(r.order, area)
	}
	r.providers[area] = provider
}

// Override replaces or partially overlays measurements for area. If area has no
// base registration, its overridden rows are still included by Collect.
func (r *Registry) Override(area string, provider AreaProvider) {
	if area == "" || provider == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.overrides == nil {
		r.overrides = map[string]AreaProvider{}
	}
	r.overrides[area] = provider
}

// Areas returns the registered base area names in registration order.
func (r *Registry) Areas() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// MeasuresFor returns a fresh merged measurement map for one area.
func (r *Registry) MeasuresFor(area string) map[string]func() capacity.Reading {
	r.mu.RLock()
	provider := r.providers[area]
	override := r.overrides[area]
	r.mu.RUnlock()

	var base map[string]func() capacity.Reading
	if provider != nil {
		base = provider()
	}
	var extra map[string]func() capacity.Reading
	if override != nil {
		extra = override()
	}
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	merged := make(map[string]func() capacity.Reading, len(base)+len(extra))
	for name, m := range base {
		if m != nil {
			merged[name] = m
		}
	}
	for name, m := range extra {
		if m != nil {
			merged[name] = m
		}
	}
	return merged
}

// Collect gathers every registered area and any extra overridden areas into one map.
func (r *Registry) Collect() map[string]func() capacity.Reading {
	r.mu.RLock()
	order := append([]string(nil), r.order...)
	seen := make(map[string]bool, len(order))
	for _, area := range order {
		seen[area] = true
	}
	var extras []string
	for area := range r.overrides {
		if !seen[area] {
			extras = append(extras, area)
		}
	}
	r.mu.RUnlock()

	slices.Sort(extras)
	measures := map[string]func() capacity.Reading{}
	for _, area := range append(order, extras...) {
		for name, m := range r.MeasuresFor(area) {
			measures[name] = m
		}
	}
	return measures
}
