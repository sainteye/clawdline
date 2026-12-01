package projectassistanthost

import (
	"context"
	"errors"

	"github.com/sainteye/clawdline/internal/adapters/memory"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ProjectMemoryOptions are the Host's views of the Projects' shared memory.
type ProjectMemoryOptions struct {
	// ProjectMemory reads one Project's shared memory for a Bot's memory page.
	ProjectMemory func(context.Context, pa.ProjectResolution, string, app.ProjectMemoryPage) (pa.MemoryLayer, string, error)
	// SharedProjectMemory is the store `clawdline memory` writes; with it the
	// Lead's direct turn may change a Project's shared memory. Nil leaves
	// manage_project_memory refused.
	SharedProjectMemory *memory.Store
}

// leadProjectMemory carries out one manage_project_memory call on the store
// `clawdline memory` uses, for the Project whose directory is dir.
func leadProjectMemory(store *memory.Store, projectID, dir string, q app.LeadProjectMemoryRequest) (app.LeadProjectMemoryResult, error) {
	result := app.LeadProjectMemoryResult{ProjectID: projectID, State: "current"}
	key, ok := memory.KeyFor(dir)
	if !ok {
		return result, failure(pa.ScopeDenied, "project_memory_key")
	}
	switch q.Action {
	case "list":
		l, err := store.Listing(key)
		if err != nil {
			return result, projectMemoryFailure(err)
		}
		var names map[string]bool
		if q.Query != "" {
			found, err := store.Search(key, q.Query)
			if err != nil {
				return result, projectMemoryFailure(err)
			}
			names = map[string]bool{}
			for _, name := range found {
				names[name] = true
			}
		}
		group := ""
		if q.Group != nil {
			group = *q.Group
			known := group == ""
			for _, g := range l.Groups {
				known = known || g.Slug == group
			}
			if !known {
				return result, failure(pa.NotFound, "memory_group")
			}
		}
		entries := []app.LeadProjectMemorySummary{}
		for _, e := range l.Entries {
			if names != nil && !names[e.Name] || names == nil && e.Group != group {
				continue
			}
			entries = append(entries, leadMemorySummary(e))
		}
		result.Entries = &entries
		// Without a filter the answer is the index: resident entries and one
		// line per group, which the Lead lists with group.
		if names == nil && q.Group == nil {
			groups := []app.LeadProjectMemoryGroup{}
			for _, g := range l.Groups {
				groups = append(groups, app.LeadProjectMemoryGroup{Slug: g.Slug, Description: g.Description, Entries: g.Entries})
			}
			result.Groups = &groups
		}
		return result, nil
	case "show":
		e, err := store.Get(key, q.Name)
		if err != nil {
			return result, projectMemoryFailure(err)
		}
		result.Entry = leadMemoryEntry(e)
		return result, nil
	case "forget":
		outcome, err := store.Forget(key, q.Name)
		if err != nil {
			return result, projectMemoryFailure(err)
		}
		result.State = string(outcome)
		return result, nil
	}
	e := memory.Entry{Name: q.Name}
	if q.Action == "update" {
		var err error
		if e, err = store.Get(key, q.Name); err != nil {
			return result, projectMemoryFailure(err)
		}
	}
	for _, field := range []struct {
		to   *string
		from *string
	}{{&e.Description, q.Description}, {&e.Body, q.Body}, {&e.Group, q.Group}, {&e.EnforcedBy, q.EnforcedBy}, {&e.NeedsJudgment, q.NeedsJudgment}} {
		if field.from != nil {
			*field.to = *field.from
		}
	}
	if q.Type != nil {
		e.Type = memory.Type(*q.Type)
	}
	// Setting one classification replaces the other, as the CLI does.
	if q.EnforcedBy != nil && *q.EnforcedBy != "" && q.NeedsJudgment == nil {
		e.NeedsJudgment = ""
	}
	if q.NeedsJudgment != nil && *q.NeedsJudgment != "" && q.EnforcedBy == nil {
		e.EnforcedBy = ""
	}
	var outcome memory.Outcome
	var err error
	if q.Action == "add" {
		outcome, err = store.Add(key, e)
	} else {
		outcome, err = store.Update(key, e)
	}
	if err != nil {
		return result, projectMemoryFailure(err)
	}
	result.State = string(outcome)
	if saved, err := store.Get(key, e.Name); err == nil {
		result.Entry = leadMemoryEntry(saved)
	}
	return result, nil
}

func leadMemorySummary(e memory.Entry) app.LeadProjectMemorySummary {
	return app.LeadProjectMemorySummary{Name: e.Name, Description: e.Description, Type: string(e.Type), Group: e.Group, Pending: e.IsPending()}
}

func leadMemoryEntry(e memory.Entry) *app.LeadProjectMemoryEntry {
	return &app.LeadProjectMemoryEntry{LeadProjectMemorySummary: leadMemorySummary(e), Body: e.Body, EnforcedBy: e.EnforcedBy, NeedsJudgment: e.NeedsJudgment}
}

// projectMemoryFailure is the tool refusal for a store error. A refusal
// names its field; manage_project_memory's description states the rules.
func projectMemoryFailure(err error) error {
	switch {
	case errors.Is(err, memory.ErrNotFound):
		return failure(pa.NotFound, "memory_entry")
	case errors.Is(err, memory.ErrNoGroup):
		return failure(pa.NotFound, "memory_group")
	case errors.Is(err, memory.ErrDuplicate):
		return failure(pa.IdempotencyConflict, "memory_entry_exists")
	case errors.Is(err, memory.ErrFull):
		return failure(pa.CapacityFull, "project_memory")
	case errors.Is(err, memory.ErrInvalid):
		return failure(pa.Invalid, "memory_entry")
	case errors.Is(err, memory.ErrBadKey):
		return failure(pa.ScopeDenied, "project_memory_key")
	}
	return err
}
