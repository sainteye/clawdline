package projectassistanthost

import (
	"context"
	"path/filepath"
	"slices"
	"sort"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *toolScope) listProjects(ctx context.Context) ([]app.ListedProject, error) {
	ctx, cancel, e := s.bound(ctx)
	if e != nil {
		return nil, e
	}
	defer cancel()
	if s.turn.Origin == pa.NetworkRequestOrigin {
		return nil, failure(pa.ScopeDenied, "peer_dispatch")
	}
	if !s.c.DispatchAllowed && !s.c.ProjectDispatchAllowed && !s.c.ProjectDispatchAskable {
		return nil, failure(pa.ScopeDenied, "dispatch_policy")
	}
	if e = s.journal(ctx, "list_projects"); e != nil {
		return nil, e
	}
	exported, e := s.h.store.Export(ctx, s.q.Bot.Key)
	if e != nil {
		return nil, e
	}
	person := s.h.roomPersonAuthority(ctx, s.turn) || len(pa.PersonMessageIDs(s.turn, exported.Turns)) > 0
	approvedProject := ""
	if pa.DiscoveryHandoffWork(s.turn) != "" {
		proposal, _, err := s.h.discoveryHandoffProposal(ctx, s.turn)
		if err != nil {
			return nil, err
		}
		approvedProject = proposal.ProjectID
	}
	if approvedProject == "" && (s.c.ProjectDispatchAllowed || (s.c.ProjectDispatchAskable && person)) {
		if lister, ok := s.h.o.Projects.(app.RegisteredProjectLister); ok {
			return s.listAllRegisteredProjects(ctx, lister)
		}
	}
	return s.listSingleProject(ctx, approvedProject)
}

func (s *toolScope) listAllRegisteredProjects(ctx context.Context, lister app.RegisteredProjectLister) ([]app.ListedProject, error) {
	rows, err := lister.ListRegisteredProjects(ctx, s.q.Bot.Key.MachineID)
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(rows))
	for _, row := range rows {
		if row.Scope.Kind == pa.RepositoryProject && row.Directory != "" {
			counts[filepath.Base(row.Directory)]++
		}
	}
	out := make([]app.ListedProject, 0, len(rows))
	for _, row := range rows {
		if row.Scope.Kind != pa.RepositoryProject || row.Directory == "" {
			continue
		}
		name := filepath.Base(row.Directory)
		ambiguous := row.AmbiguousName || counts[name] > 1
		dispatchName := name
		if ambiguous {
			dispatchName = row.Directory
		}
		isCurrent := row.Scope == s.q.Binding.Fence.Project
		needsApproval := !isCurrent && !s.c.ProjectDispatchAllowed && !slices.Contains(s.c.ApprovedProjects, row.Scope.ProjectID)
		out = append(out, app.ListedProject{
			ID:               row.Scope.ProjectID,
			Name:             name,
			DispatchProject:  dispatchName,
			Current:          isCurrent,
			ApprovalRequired: needsApproval,
			AmbiguousName:    ambiguous,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Current != out[j].Current {
			return out[i].Current
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (s *toolScope) listSingleProject(ctx context.Context, approvedProject string) ([]app.ListedProject, error) {
	targetID := approvedProject
	if targetID == "" && s.c.DispatchAllowed && s.q.Binding.Fence.Project.Kind == pa.RepositoryProject {
		targetID = s.q.Binding.Fence.Project.ProjectID
	}
	if targetID == "" {
		return []app.ListedProject{}, nil
	}
	resolved, err := s.h.o.Projects.Resolve(ctx, pa.ProjectSelection{MachineID: s.q.Bot.Key.MachineID, ProjectID: targetID})
	if err != nil {
		return nil, err
	}
	if resolved.Scope.Kind != pa.RepositoryProject || resolved.Directory == "" {
		return []app.ListedProject{}, nil
	}
	name := filepath.Base(resolved.Directory)
	dispatchName := name
	if resolved.AmbiguousName {
		dispatchName = resolved.Directory
	}
	return []app.ListedProject{{
		ID:              resolved.Scope.ProjectID,
		Name:            name,
		DispatchProject: dispatchName,
		Current:         resolved.Scope == s.q.Binding.Fence.Project,
		AmbiguousName:   resolved.AmbiguousName,
	}}, nil
}
