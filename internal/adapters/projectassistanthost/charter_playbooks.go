package projectassistanthost

import (
	"context"
	"strings"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *toolScope) bindPlaybookTools(tools *NativeWork) {
	if s.turn.Origin != pa.BotRequestOrigin && (s.taskOwner.BotID != "" || !pa.DirectUserTurn(s.turn)) {
		return
	}
	tools.caps.playbooks = true
}

func (s *toolScope) resolveBotCharterProject(ctx context.Context, project string) (string, error) {
	project = strings.TrimSpace(project)
	if project == "" {
		if s.q.Binding.Fence.Project.Kind == pa.PersonalWorkspace {
			return "", failure(pa.ScopeDenied, "charter_project")
		}
		return s.q.Binding.Fence.Project.ProjectID, nil
	}
	if s.q.Binding.Fence.Project.Kind != pa.PersonalWorkspace && project == s.q.Binding.Fence.Project.ProjectID {
		return project, nil
	}
	if s.h.o.Projects == nil {
		return "", failure(pa.ScopeDenied, "charter_project")
	}
	return resolveLeadCharterProject(ctx, s.h.o.Projects, s.q.Binding.Fence.Key.MachineID, project)
}

func (w NativeWork) PlaybooksAvailable(ctx context.Context) error {
	if !w.caps.playbooks || w.scope == nil {
		return failure(pa.ScopeDenied, "charter_project")
	}
	return w.CharterProposalAvailable(ctx)
}

func (w NativeWork) ReadCharter(ctx context.Context, project string) (app.CharterRead, error) {
	if !w.caps.playbooks || w.scope == nil {
		return app.CharterRead{}, failure(pa.ScopeDenied, "charter_project")
	}
	s := w.scope
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return app.CharterRead{}, err
	}
	defer done()
	projectID, err := s.resolveBotCharterProject(ctx, project)
	if err != nil {
		return app.CharterRead{}, err
	}
	v, err := charterStore(s.h).ReadBotCharter(ctx, s.q.Binding.Fence, s.turnID, projectID)
	return app.CharterRead{ProjectID: projectID, Version: v.Version, Text: v.Text, Workflow: v.Workflow}, err
}

func (w NativeWork) ReadPlaybooks(ctx context.Context, project, id string) (app.PlaybookRead, error) {
	if !w.caps.playbooks || w.scope == nil {
		return app.PlaybookRead{}, failure(pa.ScopeDenied, "charter_project")
	}
	s := w.scope
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return app.PlaybookRead{}, err
	}
	defer done()
	projectID, err := s.resolveBotCharterProject(ctx, project)
	if err != nil {
		return app.PlaybookRead{}, err
	}
	v, err := charterStore(s.h).ReadBotCharter(ctx, s.q.Binding.Fence, s.turnID, projectID)
	if err != nil {
		return app.PlaybookRead{}, err
	}
	result := app.PlaybookRead{ProjectID: projectID, Version: v.Version, Playbooks: []pa.CharterPlaybook{}}
	for _, p := range v.Playbooks {
		if id == p.ID {
			result.Playbooks = append(result.Playbooks, p)
			return result, nil
		}
		if id == "" {
			result.Playbooks = append(result.Playbooks, pa.CharterPlaybook{ID: p.ID, Title: p.Title})
		}
	}
	if id != "" {
		return app.PlaybookRead{}, failure(pa.NotFound, "charter_playbook")
	}
	return result, nil
}
