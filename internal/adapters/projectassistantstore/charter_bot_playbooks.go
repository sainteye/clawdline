package projectassistantstore

import (
	"context"
	"database/sql"
	"slices"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// A private worker proposes changes in its owner's name only while answering
// a request from the same Project.
func charterProposalActor(ctx context.Context, r reader, fence pa.Fence, turnID string) (pa.Bot, error) {
	a, err := load(ctx, r, fence.Key)
	if err != nil {
		return pa.Bot{}, err
	}
	turn, err := exchangeActive(a, fence, turnID)
	if err != nil {
		return pa.Bot{}, err
	}
	editor := a.Bot
	switch {
	case turn.Origin == pa.BotRequestOrigin:
		editor, _, err = sameProjectPeerActor(ctx, r, a, turn, "charter_request")
		if err != nil {
			return pa.Bot{}, err
		}
	case a.BackgroundOwner == nil && pa.DirectUserTurn(turn):
	default:
		return pa.Bot{}, failure(pa.ScopeDenied, "charter_turn")
	}
	if editor.Project != fence.Project {
		return pa.Bot{}, failure(pa.ScopeDenied, "charter_project")
	}
	return editor, nil
}

func (s *CharterStore) CharterProposalActor(ctx context.Context, fence pa.Fence, turnID string) (pa.Bot, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return pa.Bot{}, err
	}
	defer tx.Rollback()
	return charterProposalActor(ctx, tx, fence, turnID)
}

func (s *CharterStore) ReadBotCharter(ctx context.Context, fence pa.Fence, turnID, projectID string) (pa.CharterVersion, error) {
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return pa.CharterVersion{}, err
	}
	defer tx.Rollback()
	if _, err = charterProposalActor(ctx, tx, fence, turnID); err != nil {
		return pa.CharterVersion{}, err
	}
	if projectID == "" {
		if fence.Project.Kind == pa.PersonalWorkspace {
			return pa.CharterVersion{}, failure(pa.ScopeDenied, "charter_project")
		}
		projectID = fence.Project.ProjectID
	}
	return currentCharter(ctx, tx, fence.Project.MachineID, projectID)
}

func withProposedPlaybook(current pa.CharterVersion, proposed pa.CharterPlaybook) (charterBody, error) {
	body := bodyOf(current)
	for i, existing := range body.Playbooks {
		if existing.ID == proposed.ID {
			body.Playbooks = slices.Clone(body.Playbooks)
			proposed.BotIDs = existing.BotIDs
			body.Playbooks[i] = proposed
			return body, nil
		}
	}
	return charterBody{}, failure(pa.NotFound, "charter_playbook")
}
