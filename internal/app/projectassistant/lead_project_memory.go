package projectassistant

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// LeadProjectMemoryTools lets the current Lead change a Project's shared
// memory (docs/project-memory.md) on the person's direct request, the same
// entries `clawdline memory` and the app's Project memory page change.
type LeadProjectMemoryTools interface {
	LeadProjectMemoryAvailable(context.Context) error
	ManageProjectMemory(context.Context, LeadProjectMemoryRequest) (LeadProjectMemoryResult, error)
}

// LeadProjectMemoryRequest is one manage_project_memory call. An update
// keeps every field it leaves out; an empty enforced_by or needs_judgment
// clears that classification.
type LeadProjectMemoryRequest struct {
	Action        string  `json:"action"`
	Project       string  `json:"project"`
	Name          string  `json:"name,omitempty"`
	Query         string  `json:"query,omitempty"`
	Group         *string `json:"group,omitempty"`
	Description   *string `json:"description,omitempty"`
	Type          *string `json:"type,omitempty"`
	Body          *string `json:"body,omitempty"`
	EnforcedBy    *string `json:"enforced_by,omitempty"`
	NeedsJudgment *string `json:"needs_judgment,omitempty"`
}

func (q LeadProjectMemoryRequest) writes() bool {
	return q.Description != nil || q.Type != nil || q.Body != nil || q.EnforcedBy != nil || q.NeedsJudgment != nil
}

func (q LeadProjectMemoryRequest) Validate() error {
	invalid := &pa.Failure{Code: pa.Invalid, Field: "project_memory_arguments"}
	if q.Project == "" {
		return &pa.Failure{Code: pa.Invalid, Field: "project"}
	}
	switch q.Action {
	case "list":
		if q.Name != "" || q.writes() || q.Query != "" && q.Group != nil {
			return invalid
		}
		return nil
	case "show", "forget":
		if q.Query != "" || q.Group != nil || q.writes() {
			return invalid
		}
	case "add":
		if q.Query != "" || q.Description == nil || q.Type == nil || q.Body == nil {
			return invalid
		}
	case "update":
		if q.Query != "" || !q.writes() && q.Group == nil {
			return invalid
		}
	default:
		return &pa.Failure{Code: pa.Invalid, Field: "action"}
	}
	if q.Name == "" {
		return &pa.Failure{Code: pa.Invalid, Field: "name"}
	}
	return nil
}

type LeadProjectMemoryResult struct {
	ProjectID string `json:"project_id"`
	// State is current for a read, or what a write did: created, updated,
	// unchanged or forgotten.
	State   string                      `json:"state"`
	Entries *[]LeadProjectMemorySummary `json:"entries,omitempty"`
	Groups  *[]LeadProjectMemoryGroup   `json:"groups,omitempty"`
	Entry   *LeadProjectMemoryEntry     `json:"entry,omitempty"`
}

type LeadProjectMemorySummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
	Group       string `json:"group,omitempty"`
	Pending     bool   `json:"pending,omitempty"`
}

type LeadProjectMemoryGroup struct {
	Slug        string `json:"slug"`
	Description string `json:"description"`
	Entries     int    `json:"entries"`
}

type LeadProjectMemoryEntry struct {
	LeadProjectMemorySummary
	Body          string `json:"body"`
	EnforcedBy    string `json:"enforced_by,omitempty"`
	NeedsJudgment string `json:"needs_judgment,omitempty"`
}
