package capacityprobe

import (
	"slices"

	"github.com/sainteye/clawdline/internal/domain/capacity"
)

// AreaProvider builds the per-row capacity measurement callbacks for one area.
type AreaProvider func() map[string]func() capacity.Reading

// Registry collects capacity measurement providers by area and merges partial
// or full area overrides without losing sibling rows in the same area.
type Registry struct {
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
	r.overrides[area] = provider
}

// Areas returns the registered base area names in registration order.
func (r *Registry) Areas() []string {
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// MeasuresFor returns the merged measurement map for one area.
func (r *Registry) MeasuresFor(area string) map[string]func() capacity.Reading {
	var base map[string]func() capacity.Reading
	if provider := r.providers[area]; provider != nil {
		base = provider()
	}
	override := r.overrides[area]
	if override == nil {
		return base
	}
	merged := make(map[string]func() capacity.Reading, len(base))
	for name, m := range base {
		merged[name] = m
	}
	for name, m := range override() {
		merged[name] = m
	}
	return merged
}

// Collect gathers every registered area and any extra overridden areas into one map.
func (r *Registry) Collect() map[string]func() capacity.Reading {
	measures := map[string]func() capacity.Reading{}
	seen := make(map[string]bool, len(r.order))
	for _, area := range r.order {
		seen[area] = true
		for name, m := range r.MeasuresFor(area) {
			measures[name] = m
		}
	}
	var extras []string
	for area := range r.overrides {
		if !seen[area] {
			extras = append(extras, area)
		}
	}
	slices.Sort(extras)
	for _, area := range extras {
		for name, m := range r.overrides[area]() {
			measures[name] = m
		}
	}
	return measures
}
