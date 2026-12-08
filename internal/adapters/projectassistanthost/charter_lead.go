package projectassistanthost

import (
	"context"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (w NativeWork) LeadCharterAvailable(ctx context.Context) error {
	if !w.caps.leadCharter || w.scope == nil {
		return failure(pa.ScopeDenied, "lead_user_turn")
	}
	s := w.scope
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return err
	}
	defer done()
	return charterStore(s.h).RequireLeadCharter(ctx, s.q.Binding.Fence, s.turnID)
}

func (w NativeWork) ManageProjectCharter(ctx context.Context, q app.LeadCharterRequest) (app.LeadCharterResult, error) {
	if !w.caps.leadCharter || w.scope == nil {
		return app.LeadCharterResult{}, failure(pa.ScopeDenied, "lead_user_turn")
	}
	s := w.scope
	store, fence, turnID := charterStore(s.h), s.q.Binding.Fence, s.turnID
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return app.LeadCharterResult{}, err
	}
	stop := context.AfterFunc(s.life.sealed, done)
	defer func() { stop(); done() }()
	if err := store.RequireLeadCharter(ctx, fence, turnID); err != nil {
		return app.LeadCharterResult{}, err
	}
	if err := q.Validate(); err != nil {
		return app.LeadCharterResult{}, err
	}
	q.Project, err = resolveLeadCharterProject(ctx, s.h.o.Projects, fence.Key.MachineID, q.Project)
	if err != nil {
		return app.LeadCharterResult{}, err
	}
	if err := s.journal(ctx, "manageProjectCharter"); err != nil {
		return app.LeadCharterResult{}, err
	}
	if q.Action == "read" {
		v, err := store.ReadLeadCharter(ctx, fence, turnID, q.Project)
		if err != nil {
			return app.LeadCharterResult{}, err
		}
		return leadCharterSnapshot(q, v)
	}
	if q.Action == "list_proposals" || q.Action == "dismiss_proposal" {
		state := "pending"
		if q.Action == "dismiss_proposal" {
			if err := store.DismissLeadCharterProposal(ctx, fence, turnID, q.Project, q.ProposalID); err != nil {
				return app.LeadCharterResult{}, err
			}
			state = "dismissed"
		}
		pending, err := store.LeadCharterProposals(ctx, fence, turnID, q.Project)
		if err != nil {
			return app.LeadCharterResult{}, err
		}
		v, err := store.ReadLeadCharter(ctx, fence, turnID, q.Project)
		if err != nil {
			return app.LeadCharterResult{}, err
		}
		return leadCharterProposals(q.Project, v.Version, state, pending), nil
	}
	v, err := store.SaveLeadCharter(ctx, fence, turnID, q, s.h.o.Clock())
	return app.LeadCharterResult{ProjectID: q.Project, Version: v.Version, State: "saved"}, err
}

// LeadProjectMemoryAvailable is LeadCharterAvailable for a turn whose Host
// was given the shared memory store.
func (w NativeWork) LeadProjectMemoryAvailable(ctx context.Context) error {
	if !w.caps.leadProjectMemory || w.scope == nil {
		return failure(pa.ScopeDenied, "lead_user_turn")
	}
	return w.LeadCharterAvailable(ctx)
}

func (w NativeWork) ManageProjectMemory(ctx context.Context, q app.LeadProjectMemoryRequest) (app.LeadProjectMemoryResult, error) {
	if !w.caps.leadProjectMemory || w.scope == nil {
		return app.LeadProjectMemoryResult{}, failure(pa.ScopeDenied, "lead_user_turn")
	}
	s := w.scope
	shared := s.h.o.ProjectMemory.SharedProjectMemory
	if shared == nil {
		return app.LeadProjectMemoryResult{}, failure(pa.ScopeDenied, "lead_user_turn")
	}
	store, fence, turnID := charterStore(s.h), s.q.Binding.Fence, s.turnID
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return app.LeadProjectMemoryResult{}, err
	}
	stop := context.AfterFunc(s.life.sealed, done)
	defer func() { stop(); done() }()
	if err := store.RequireLeadCharter(ctx, fence, turnID); err != nil {
		return app.LeadProjectMemoryResult{}, err
	}
	if err := q.Validate(); err != nil {
		return app.LeadProjectMemoryResult{}, err
	}
	id, resolved, err := resolveLeadProject(ctx, s.h.o.Projects, fence.Key.MachineID, q.Project, "project_memory_project")
	if err != nil {
		return app.LeadProjectMemoryResult{}, err
	}
	if err := s.journal(ctx, "manageProjectMemory"); err != nil {
		return app.LeadProjectMemoryResult{}, err
	}
	return leadProjectMemory(shared, id, resolved.Directory, q)
}

func (s *toolScope) bindLeadCharterTools(tools *NativeWork) {
	if !s.q.Bot.Lead || s.taskOwner.BotID != "" || !pa.DirectUserTurn(s.turn) {
		return
	}
	tools.caps.leadCharter = true
	if s.h.o.ProjectMemory.SharedProjectMemory != nil {
		tools.caps.leadProjectMemory = true
	}
}

func resolveLeadCharterProject(ctx context.Context, projects app.ProjectResolver, machine, project string) (string, error) {
	id, _, err := resolveLeadProject(ctx, projects, machine, project, "charter_project")
	return id, err
}

// resolveLeadProject is the registered Project the Lead named by ID, unique
// folder name or path. A personal workspace is refused under field.
func resolveLeadProject(ctx context.Context, projects app.ProjectResolver, machine, project, field string) (string, pa.ProjectResolution, error) {
	target := pa.ProjectSelection{MachineID: machine, ProjectID: project}
	resolved, err := projects.Resolve(ctx, target)
	if pa.Code(err) == pa.NotFound {
		if folders, ok := projects.(app.TeamProjectResolver); ok {
			resolved, err = folders.ResolveTeamFolder(ctx, machine, project)
			target.ProjectID = resolved.Scope.ProjectID
		}
	}
	if err != nil {
		return "", resolved, err
	}
	if err := pa.ValidateTarget(target, resolved); err != nil {
		return "", resolved, err
	}
	if resolved.Scope.Kind == pa.PersonalWorkspace {
		return "", resolved, failure(pa.ScopeDenied, field)
	}
	if err := pa.ValidateCharterProject(target.ProjectID); err != nil {
		return "", resolved, err
	}
	return target.ProjectID, resolved, nil
}

func leadCharterSnapshot(q app.LeadCharterRequest, v pa.CharterVersion) (app.LeadCharterResult, error) {
	result := app.LeadCharterResult{ProjectID: q.Project, Version: v.Version, State: "current"}
	if q.PlaybookID != "" {
		for _, p := range v.Playbooks {
			if p.ID == q.PlaybookID {
				result.Playbooks = []pa.CharterPlaybook{p}
				return result, nil
			}
		}
		return app.LeadCharterResult{}, failure(pa.NotFound, "charter_playbook")
	}
	result.Text, result.Workflow = &v.Text, v.Workflow
	for _, p := range v.Playbooks {
		result.Playbooks = append(result.Playbooks, pa.CharterPlaybook{ID: p.ID, Title: p.Title})
	}
	return result, nil
}

func leadCharterProposals(project string, version int64, state string, pending []pa.CharterProposal) app.LeadCharterResult {
	list := make([]app.LeadCharterProposal, 0, len(pending))
	for _, p := range pending {
		list = append(list, app.LeadCharterProposal{ID: p.ID, Kind: p.Kind, BaseVersion: p.BaseVersion, Summary: p.Summary, BotID: p.BotID, CreatedAt: p.CreatedAt})
	}
	return app.LeadCharterResult{ProjectID: project, Version: version, State: state, Proposals: &list}
}
