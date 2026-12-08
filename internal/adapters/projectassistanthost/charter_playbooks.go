package projectassistanthost

import (
	"context"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (s *toolScope) bindPlaybookTools(tools *NativeWork) {
	if s.turn.Origin != pa.BotRequestOrigin && (s.taskOwner.BotID != "" || !pa.DirectUserTurn(s.turn)) {
		return
	}
	tools.caps.playbooks = true
}

func (w NativeWork) PlaybooksAvailable(ctx context.Context) error {
	if !w.caps.playbooks || w.scope == nil {
		return failure(pa.ScopeDenied, "charter_project")
	}
	return w.CharterProposalAvailable(ctx)
}

func (w NativeWork) ReadCharter(ctx context.Context) (app.CharterRead, error) {
	if !w.caps.playbooks || w.scope == nil {
		return app.CharterRead{}, failure(pa.ScopeDenied, "charter_project")
	}
	s := w.scope
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return app.CharterRead{}, err
	}
	defer done()
	v, err := charterStore(s.h).ReadBotCharter(ctx, s.q.Binding.Fence, s.turnID)
	return app.CharterRead{ProjectID: s.q.Binding.Fence.Project.ProjectID, Version: v.Version, Text: v.Text, Workflow: v.Workflow}, err
}

func (w NativeWork) ReadPlaybooks(ctx context.Context, id string) (app.PlaybookRead, error) {
	if !w.caps.playbooks || w.scope == nil {
		return app.PlaybookRead{}, failure(pa.ScopeDenied, "charter_project")
	}
	s := w.scope
	ctx, done, err := s.bound(ctx)
	if err != nil {
		return app.PlaybookRead{}, err
	}
	defer done()
	v, err := charterStore(s.h).ReadBotCharter(ctx, s.q.Binding.Fence, s.turnID)
	if err != nil {
		return app.PlaybookRead{}, err
	}
	result := app.PlaybookRead{Version: v.Version, Playbooks: []pa.CharterPlaybook{}}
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
