package app

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func (w *WorkSystemV2) Propose(ctx context.Context, p work.ProposalV2) (work.ProposalV2, error) {
	p.ID, p.Title, p.Description, p.Reason = newWorkID(), strings.TrimSpace(p.Title), strings.TrimSpace(p.Description), strings.TrimSpace(p.Reason)
	p.ProjectID, p.ProjectPath, p.SessionID = strings.TrimSpace(p.ProjectID), strings.TrimSpace(p.ProjectPath), strings.TrimSpace(p.SessionID)
	if !p.Kind.Valid() || p.ProjectID == "" || p.ProjectPath == "" || p.SessionID == "" || p.Title == "" || p.Description == "" || p.Reason == "" || strings.TrimSpace(p.SuggestedAcceptance) == "" {
		return p, workV2Error(http.StatusUnprocessableEntity, "invalid_proposal", "A proposal needs Project, kind, title, description, reason, suggested acceptance, and Session; explain the work for a person in plain language.")
	}
	if err := validateWorkV2Text(p.Title, p.Description); err != nil {
		return p, err
	}
	if len(p.Reason) > directTodoTextLimit {
		return p, workV2Error(http.StatusRequestEntityTooLarge, "proposal_too_large", "Proposal reason is at most 8 KiB.")
	}
	if err := validateWorkV2Acceptance(p.SuggestedAcceptance); err != nil {
		return p, err
	}
	if p.SourceWorkID == "" && p.SourceTodoID == "" {
		return p, workV2Error(http.StatusUnprocessableEntity, "proposal_source_required", "A proposal must name the item or direct to-do that revealed it.")
	}
	p.State, p.CreatedAt, p.Version = "pending", w.now(), 1
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		// The source may be any Session's item or to-do: it records what
		// revealed the work, not who may propose it (2026-11-29).
		if p.SourceWorkID != "" {
			if _, err := tx.Items().Item(p.SourceWorkID); err != nil {
				return work.RefuseV2("proposal_source_invalid", "The source item does not exist.")
			}
		}
		if p.SourceTodoID != "" {
			if _, err := tx.Todos().DirectTodo(p.SourceTodoID); err != nil {
				return work.RefuseV2("proposal_source_invalid", "The source to-do does not exist.")
			}
		}
		return tx.Proposals().CreateProposal(p)
	})
	return p, mapWorkV2Error(err)
}

func (w *WorkSystemV2) Proposals(ctx context.Context, state string) ([]work.ProposalV2, bool, error) {
	rows, truncated, err := w.Store.WorkV2Proposals(ctx, state, WorkV2PageSize)
	return rows, truncated, mapWorkV2Error(err)
}

type ProposalDecisionV2 struct {
	Decision            string
	Title               string
	Description         string
	SuggestedAcceptance string
}

func (w *WorkSystemV2) ResolveProposal(ctx context.Context, id, actor string, c ProposalDecisionV2, file WorkV2Filer) (WorkV2View, error) {
	var out WorkV2View
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		p, err := tx.Proposals().Proposal(id)
		if err != nil {
			return work.RefuseV2("proposal_not_found", "No proposal has that id.")
		}
		discovery, err := tx.Discovery().IsDiscoveryProposal(id)
		if err != nil {
			return err
		}
		if discovery {
			return work.RefuseV2("proposal_not_found", "No Board proposal has that id.")
		}
		if p.State != "pending" {
			return work.RefuseV2("proposal_resolved", "This proposal was already resolved.")
		}
		now := w.now()
		if c.Decision == "reject" {
			if err := tx.Proposals().ResolveProposal(p, "rejected", "", now); err != nil {
				return err
			}
			return nil
		}
		if c.Decision != "accept" {
			return work.RefuseV2("invalid_decision", "Choose accept or reject.")
		}
		out, err = acceptProposal(tx, p, actor, c, now)
		if err != nil {
			return err
		}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return out, mapWorkV2Error(err)
}

func acceptProposal(tx *store.WorkV2Tx, p work.ProposalV2, actor string, c ProposalDecisionV2, now time.Time) (WorkV2View, error) {
	if strings.TrimSpace(c.Title) != "" {
		p.Title = strings.TrimSpace(c.Title)
	}
	if strings.TrimSpace(c.Description) != "" {
		p.Description = strings.TrimSpace(c.Description)
	}
	if c.SuggestedAcceptance != "" {
		p.SuggestedAcceptance = c.SuggestedAcceptance
	}
	if err := validateWorkV2Text(p.Title, p.Description); err != nil {
		return WorkV2View{}, err
	}
	if err := validateWorkV2Acceptance(p.SuggestedAcceptance); err != nil {
		return WorkV2View{}, err
	}
	i := work.ItemV2{ID: newWorkID(), ProjectID: p.ProjectID, ProjectPath: p.ProjectPath, Kind: p.Kind, Title: p.Title,
		Description: p.Description, Phase: work.PhaseCreated, DeploymentPolicy: work.DeployAgentDecides,
		CreatedBy: actor, CreatedAt: now, UpdatedAt: now, Cycle: 1, Version: 1}
	work.SetAcceptance(&i, p.SuggestedAcceptance)
	if err := work.ValidateNewV2(i); err != nil {
		return WorkV2View{}, err
	}
	if err := tx.Items().CreateItem(i, actor, payload(map[string]string{"proposal_id": p.ID})); err != nil {
		return WorkV2View{}, err
	}
	if err := tx.Proposals().ResolveProposal(p, "accepted", i.ID, now); err != nil {
		return WorkV2View{}, err
	}
	return WorkV2View{Item: i}, nil
}
