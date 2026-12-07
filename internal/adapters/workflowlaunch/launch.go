// Package workflowlaunch freezes optional methods without changing provider permissions.
package workflowlaunch

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/codegraph"
	"github.com/sainteye/clawdline/internal/adapters/nextconfig"
	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/workflow"
)

type Service struct {
	Store   *store.Store
	Dir     string
	Resolve func(string, bool) (workflow.Snapshot, error)
}
type Prepared = workflow.Prepared

// Prepare preserves workflow inheritance for interactive Root launches.
// Image-review consent is sampled for each new execution and never for a resume.
func (s Service) Prepare(ctx context.Context, root, resume, parent string) (Prepared, error) {
	return s.PrepareForAudience(ctx, root, resume, parent, projects.AudienceRoot)
}

// PrepareForAudience prepares workflow and optional integration instructions
// tailored to the Session audience. Bounded children never receive interactive
// tool-library suggestions, and gate checkers omit image/browser/tool opt-ins.
func (s Service) PrepareForAudience(ctx context.Context, root, resume, parent string, audience projects.LaunchAudience) (Prepared, error) {
	if s.Store == nil {
		return Prepared{}, errors.New("workflow_store_unavailable")
	}
	if !audience.Valid() {
		return Prepared{}, errors.New("invalid_launch_audience")
	}
	var snap workflow.Snapshot
	var err error
	var values nextconfig.Values
	if resume == "" {
		values, err = nextconfig.Open(s.Dir).Read()
		if err != nil {
			return Prepared{}, err
		}
	}
	inherited := resume
	if inherited == "" {
		inherited = parent
	}
	if inherited != "" {
		var found bool
		snap, found, err = s.Store.Work.Workflow.WorkflowSnapshotForConversation(ctx, inherited)
		if err != nil || !found {
			if err != nil || resume != "" {
				return Prepared{}, err
			}
		}
	} else {
		graph, _ := values.Bool("codegraph_enabled")
		profile, profileErr := nextconfig.WorkflowProfile(values)
		if profileErr != nil {
			return Prepared{}, profileErr
		}
		if s.Resolve == nil {
			return Prepared{}, errors.New("workflow_content_unavailable")
		}
		snap, err = s.Resolve(profile, graph)
		if err != nil {
			return Prepared{}, err
		}
	}
	if resume == "" {
		on, _ := values.Bool("space_saving_images")
		browser, _ := values.Bool("browser_enabled")
		tools, _ := values.Bool("tool_library_suggestions_enabled")
		if _, configured := values.Raw["browser_policy"]; configured {
			// Ordered policy also teaches native-first and explicit Session choices.
			// It grants no browser permission by itself.
			if _, err := values.BrowserPolicy(); err != nil {
				return Prepared{}, err
			}
			browser = true
		}
		switch audience {
		case projects.AudienceChild:
			tools = false
		case projects.AudienceGateChecker:
			on, browser, tools = false, false, false
		}
		if snap.ProfileID == "" {
			// Legacy parents still cannot acquire today's workflow choice.
			if !on && !browser && !tools {
				return Prepared{}, nil
			}
			snap, err = workflow.Seal(workflow.Snapshot{ProfileID: "clawdline", Version: "1", Source: "Clawdline"})
			if err != nil {
				return Prepared{}, err
			}
		}
		if snap.SpaceSavingImages != on || snap.BrowserUse != browser || snap.ToolLibrarySuggestions != tools {
			snap.SpaceSavingImages = on
			snap.BrowserUse = browser
			snap.ToolLibrarySuggestions = tools
			// Historical schema 1 cannot encode new opt-ins.
			snap.Schema = 2
			snap, err = workflow.Seal(snap)
			if err != nil {
				return Prepared{}, err
			}
		}
	}
	text := ""
	if resume == "" {
		var parts []string
		if snap.Instructions != "" {
			parts = append(parts, snap.Instructions)
		}
		if snap.CodeGraphEnabled {
			graph, err := codegraph.LaunchInstructions(ctx, root)
			if err != nil {
				return Prepared{}, err
			}
			parts = append(parts, graph)
		}
		if snap.SpaceSavingImages {
			parts = append(parts, workflow.SpaceSavingImageInstructions())
		}
		if snap.BrowserUse {
			parts = append(parts, workflow.BrowserUseInstructions())
		}
		if snap.ToolLibrarySuggestions {
			parts = append(parts, workflow.ToolLibrarySuggestionInstructions())
		}
		if audience != projects.AudienceGateChecker && computerEnabled(s.Dir) {
			parts = append(parts, workflow.ComputerUseInstructions())
		}
		text = strings.Join(parts, "\n\n")
	}
	launch, err := s.Store.Work.Workflow.PrepareWorkflowLaunch(ctx, snap)
	if err != nil {
		return Prepared{}, err
	}
	return workflow.NewPrepared(launch.ID, text, &s.Store.Work.Workflow), nil
}

// computerEnabled reads the computer bridge's saved grant. Unreadable or
// absent is off: the instructions are only for a grant the person made.
func computerEnabled(dir string) bool {
	if dir == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(dir, "computer", "computer-settings.json"))
	if err != nil || len(raw) > 64<<10 {
		return false
	}
	var set struct {
		Enabled bool `json:"enabled"`
		Stopped bool `json:"stopped"`
	}
	return json.Unmarshal(raw, &set) == nil && set.Enabled && !set.Stopped
}
