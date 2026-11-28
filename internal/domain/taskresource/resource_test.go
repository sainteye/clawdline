package taskresource

import (
	"testing"
	"time"
)

func TestCleanupRequiresIndependentPositiveEvidence(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	r := Resource{ID: "synthetic-resource", Class: Scratch, Manifest: "sealed"}
	f := Facts{ScopeAllowed: true, PathOwned: true, IdentityMatches: true, OwnerComplete: true,
		CompletedAt: now.Add(-25 * time.Hour).Unix(), OwnerPresence: "absent", UsePresence: "absent", OutputsSaved: true, ManifestMatches: true}
	p := DefaultPolicy()
	if got := Evaluate(r, p, f, now); got.Outcome != "eligible" {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		name, reason string
		change       func(*Resource, *Facts)
	}{
		{"artifact", "protected_class", func(r *Resource, _ *Facts) { r.Class = Artifact }},
		{"evidence", "protected_class", func(r *Resource, _ *Facts) { r.Class = Evidence }},
		{"removed lifecycle", "already_removed", func(r *Resource, _ *Facts) { r.LastOutcome = "removed" }},
		{"future lifecycle", "lifecycle_unknown", func(r *Resource, _ *Facts) { r.LastOutcome = "future_hold" }},
		{"pin", "pinned", func(r *Resource, _ *Facts) { r.Pinned = true }},
		{"scope", "scope_not_allowed", func(_ *Resource, f *Facts) { f.ScopeAllowed = false }},
		{"foreign", "path_not_owned", func(_ *Resource, f *Facts) { f.PathOwned = false }},
		{"reused directory", "identity_changed", func(_ *Resource, f *Facts) { f.IdentityMatches = false }},
		{"unfinished", "completion_missing", func(_ *Resource, f *Facts) { f.OwnerComplete = false }},
		{"missing completion time", "completion_missing", func(_ *Resource, f *Facts) { f.CompletedAt = 0 }},
		{"owner unknown", "owner_unknown", func(_ *Resource, f *Facts) { f.OwnerPresence = "unknown" }},
		{"owner live", "owner_present", func(_ *Resource, f *Facts) { f.OwnerPresence = "present" }},
		{"reader unknown", "use_unknown", func(_ *Resource, f *Facts) { f.UsePresence = "" }},
		{"reader live", "use_present", func(_ *Resource, f *Facts) { f.UsePresence = "present" }},
		{"no publication", "outputs_unsealed", func(_ *Resource, f *Facts) { f.OutputsSaved = false }},
		{"no manifest", "outputs_unsealed", func(r *Resource, _ *Facts) { r.Manifest = "" }},
		{"changed output", "outputs_changed", func(_ *Resource, f *Facts) { f.ManifestMatches = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr, ff := r, f
			tc.change(&rr, &ff)
			if got := Evaluate(rr, p, ff, now); got.Outcome != "kept" || got.Reason != tc.reason {
				t.Fatal(got)
			}
			if ff.CompletedAt > 0 {
				ff.CompletedAt = now.Add(-time.Hour).Unix()
			}
			if got := EvaluateScratchPressure(rr, p, ff, now); got.Outcome != "kept" || got.Reason != tc.reason {
				t.Fatalf("scratch pressure changed a safety decision: %+v", got)
			}
		})
	}
}

func TestScratchBudgetPressureOnlyWaivesScratchAge(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	f := Facts{ScopeAllowed: true, PathOwned: true, IdentityMatches: true, OwnerComplete: true,
		CompletedAt: now.Add(-time.Hour).Unix(), OwnerPresence: "absent", UsePresence: "absent",
		OutputsSaved: true, ManifestMatches: true}
	r := Resource{ID: "synthetic", Class: Scratch, Manifest: "sealed"}
	p := DefaultPolicy()
	if got := EvaluateScratchPressure(r, p, f, now); got.Outcome != "eligible" || got.Reason != ScratchBudgetPressure {
		t.Fatalf("over-budget recent scratch was not eligible for early cleanup: %+v", got)
	}
	r.Class = Log
	if got := EvaluateScratchPressure(r, p, f, now); got.Reason != "within_retention" {
		t.Fatalf("scratch pressure changed log retention: %+v", got)
	}
	r.Class = Scratch
	for _, when := range []struct{ created, completed int64 }{
		{now.Add(time.Second).Unix(), f.CompletedAt},
		{r.CreatedAt, now.Add(time.Second).Unix()},
	} {
		r.CreatedAt, f.CompletedAt = when.created, when.completed
		if got := EvaluateScratchPressure(r, p, f, now); got.Reason != "within_retention" {
			t.Fatalf("scratch pressure accepted future timestamps: %+v", got)
		}
	}
}

func TestScratchKeepsOneDayLogsOneWeekAndIdleCachesHaveNoTimeFloor(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	f := Facts{ScopeAllowed: true, PathOwned: true, IdentityMatches: true, OwnerComplete: true,
		OwnerPresence: "absent", UsePresence: "absent", OutputsSaved: true, ManifestMatches: true}
	for _, class := range []Class{Scratch, Cache, Log} {
		duration := 24 * time.Hour
		if class == Cache {
			duration = 0
		}
		if class == Log {
			duration = 7 * 24 * time.Hour
		}
		for _, delta := range []time.Duration{-time.Second, 0, time.Second} {
			f.CompletedAt = now.Add(-duration - delta).Unix()
			got := Evaluate(Resource{ID: "synthetic", Class: class, Manifest: "sealed"}, DefaultPolicy(), f, now)
			if (got.Outcome == "eligible") != (delta >= 0) {
				t.Fatalf("%s at %v: %+v", class, delta, got)
			}
		}
	}
}

func TestStoragePressureRefusesNewWorkWithoutRelaxingProtection(t *testing.T) {
	p := DefaultPolicy()
	u := Usage{Known: true, LargestCache: p.CacheBytes, CacheTotal: p.CacheTotal, ScratchTotal: p.ScratchTotal, Available: p.DiskReserve}
	if reason := Admission(p, u); reason != "" {
		t.Fatal(reason)
	}
	for _, tc := range []struct {
		reason string
		change func(*Usage)
	}{
		{"storage_unknown", func(u *Usage) { u.Known = false }},
		{"disk_reserve_unavailable", func(u *Usage) { u.Available-- }},
		{"storage_unknown", func(u *Usage) { u.CacheTotal = -1 }},
		{"storage_unknown", func(u *Usage) { u.ScratchTotal = -1 }},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			v := u
			tc.change(&v)
			if got := Admission(p, v); got != tc.reason {
				t.Fatal(got)
			}
		})
	}
}

func TestManagedTotalsOverTargetDoNotRefuseWork(t *testing.T) {
	p := DefaultPolicy()
	for name, u := range map[string]Usage{
		"scratch": {Known: true, ScratchTotal: p.ScratchTotal + 1, Available: p.DiskReserve},
		"cache":   {Known: true, CacheTotal: p.CacheTotal + 1, Available: p.DiskReserve},
	} {
		t.Run(name, func(t *testing.T) {
			if reason := Admission(p, u); reason != "" {
				t.Fatalf("managed usage blocked work with sufficient disk space: %s", reason)
			}
		})
	}
}

func TestIndividualCacheTargetDoesNotRefuseWorkWithinTotalBudget(t *testing.T) {
	p := DefaultPolicy()
	u := Usage{Known: true, LargestCache: p.CacheBytes + 1, CacheTotal: p.CacheBytes + 1, Available: p.DiskReserve}
	if reason := Admission(p, u); reason != "" {
		t.Fatalf("an individual eviction target blocked useful work: %s", reason)
	}
}
