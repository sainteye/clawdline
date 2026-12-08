package app

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	domainreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// DiscoveryService owns round submissions and judgments. It uses the Board
// transaction for the shared proposal and work-item lifecycle.
type DiscoveryService struct {
	store     DiscoveryWorkRepository
	discovery DiscoveryRepository
}

func NewDiscoveryService(s DiscoveryWorkRepository, discovery DiscoveryRepository) *DiscoveryService {
	return &DiscoveryService{store: s, discovery: discovery}
}

func (d *DiscoveryService) Profile(ctx context.Context, machine, project string) (*work.DiscoveryProfile, error) {
	return d.discovery.DiscoveryProfile(ctx, machine, project)
}

func (d *DiscoveryService) RememberProfile(ctx context.Context, machine, project string, profile work.DiscoveryProfile) error {
	return d.discovery.SaveDiscoveryProfile(ctx, machine, project, profile)
}

func (d *DiscoveryService) Rules(ctx context.Context, machine, project string, offset, limit int) ([]work.DiscoveryRule, error) {
	return d.discovery.DiscoveryRules(ctx, machine, project, offset, limit)
}

func (d *DiscoveryService) WorkHistory(ctx context.Context, project, query, afterID string, afterTime int64, size int) ([]work.ItemV2, bool, error) {
	return d.store.WorkV2ItemsPage(ctx, project, "", "all", query, afterTime, afterID, size)
}

type DiscoveryWorker struct {
	Machine string
	Bot     string
	Round   string
	Worker  string
}

type DiscoverySubmission struct {
	ID          string
	Title       string
	Description string
	Acceptance  string
	Finding     work.DiscoveryFinding
	Discard     string
}

func (d *DiscoveryService) RecordDiscovery(ctx context.Context, worker DiscoveryWorker, input DiscoverySubmission) (string, error) {
	var result string
	err := d.store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		project, path, err := tx.Discovery().DiscoveryWorker(worker.Machine, worker.Bot, worker.Round, worker.Worker)
		if errors.Is(err, sql.ErrNoRows) {
			return workV2Error(http.StatusConflict, "discovery_worker_inactive", "The discovery worker no longer owns this round.")
		}
		if err != nil {
			return err
		}
		result, err = tx.Discovery().DiscoverySubmitted(worker.Round, input.ID)
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		f := input.Finding
		f.RoundID = worker.Round
		title := strings.TrimSpace(input.Title)
		result = strings.TrimSpace(input.Discard)
		if result == "" {
			result = f.Rejection()
		}
		if result == "" {
			if title == "" || strings.TrimSpace(input.Description) == "" || validateWorkV2Text(title, input.Description) != nil || validateWorkV2Acceptance(input.Acceptance) != nil || strings.TrimSpace(input.Acceptance) == "" {
				result = "missing_information"
			}
		}
		if result == "" {
			matches, err := tx.Discovery().DiscoveryRuleMatches(worker.Machine, project, f.Topic)
			if err != nil {
				return err
			}
			if matches {
				result = "dont_raise"
			}
		}
		if result != "" {
			return tx.Discovery().DiscoveryDiscard(work.DiscoveryCandidate{ID: input.ID, RoundID: worker.Round, Title: title, Reason: result})
		}
		return tx.Discovery().CreateDiscoveryProposal(work.ProposalV2{
			ID: input.ID, ProjectID: project, ProjectPath: path, Kind: work.KindFeature,
			Title: title, Description: input.Description, Reason: f.Benefit, SuggestedAcceptance: input.Acceptance,
			SessionID: worker.Worker, State: "pending", Version: 1, CreatedAt: time.Now().UTC(),
		}, f)
	})
	return result, mapWorkV2Error(err)
}

func (d *DiscoveryService) UpdateDiscoveryProgress(ctx context.Context, worker DiscoveryWorker, lookingAt string) error {
	return d.store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		if _, _, err := tx.Discovery().DiscoveryWorker(worker.Machine, worker.Bot, worker.Round, worker.Worker); err != nil {
			return err
		}
		return tx.Discovery().DiscoveryProgress(worker.Round, lookingAt)
	})
}

type DiscoveryDecision struct {
	Decision  string `json:"decision"`
	Reason    string `json:"reason"`
	DontRaise bool   `json:"dont_raise"`
	Version   int64  `json:"version"`
}

func (d *DiscoveryService) JudgeDiscovery(ctx context.Context, machine, bot, id, actor string, c DiscoveryDecision,
	receipt func(WorkV2View) (domainreceipt.Key, domainreceipt.Answer)) (int64, error) {
	var effect int64
	err := d.store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		view, err := d.judgeDiscovery(tx, machine, bot, id, actor, c)
		if err != nil {
			return err
		}
		if c.Decision == "accept" {
			effect, err = tx.Discovery().QueueDiscoveryHandoff(work.DiscoveryHandoff{Machine: machine, Bot: bot, WorkID: view.Item.ID})
			if err != nil {
				return err
			}
		}
		k, a := receipt(view)
		return tx.CompleteReceipt(k, a)
	})
	return effect, mapWorkV2Error(err)
}

func (d *DiscoveryService) judgeDiscovery(tx *store.WorkV2Tx, machine, bot, id, actor string, c DiscoveryDecision) (WorkV2View, error) {
	var out WorkV2View
	err := func() error {
		f, err := tx.Discovery().DiscoveryFinding(machine, bot, id)
		if errors.Is(err, sql.ErrNoRows) {
			return work.RefuseV2("proposal_not_found", "No discovery finding has that id.")
		}
		if err != nil {
			return err
		}
		p, err := tx.Proposals().Proposal(id)
		if err != nil {
			return err
		}
		if p.Version != c.Version {
			return ledger.ErrConflict
		}
		now := time.Now().UTC()
		if c.Decision == "undo" {
			if p.State != "accepted" {
				return work.RefuseV2("proposal_resolved", "Only an accepted finding can be undone.")
			}
			item, err := tx.Items().Item(p.AcceptedWorkID)
			if err != nil {
				return err
			}
			started, err := tx.Discovery().DiscoveryHandoffStarted(machine, bot, item.ID)
			if err != nil {
				return err
			}
			if started || item.Phase != work.PhaseCreated || item.Version != 1 {
				return work.RefuseV2("proposal_item_changed", "The linked item has already changed.")
			}
			next := item
			next.Phase, next.ClosedAt, next.UpdatedAt = work.PhaseCancelled, now, now
			if err := tx.Items().PutItem(item, next, "item.cancelled", actor, payload(map[string]string{"proposal_id": p.ID})); err != nil {
				return err
			}
			return tx.Proposals().ResolveProposal(p, "pending", "", now)
		}
		if p.State != "pending" {
			return work.RefuseV2("proposal_resolved", "This proposal was already resolved.")
		}
		switch c.Decision {
		case "accept":
			if err := tx.Discovery().SetDiscoveryJudgment(p.ID, false, ""); err != nil {
				return err
			}
			out, err = acceptProposal(tx, p, actor, ProposalDecisionV2{}, now)
			return err
		case "revisit":
			if err := tx.Discovery().SetDiscoveryJudgment(p.ID, true, ""); err != nil {
				return err
			}
			return tx.Proposals().ResolveProposal(p, "pending", "", now)
		case "reject":
			if c.DontRaise {
				if err := tx.Discovery().PutDiscoveryRule(machine, p.ProjectID, work.DiscoveryRule{ID: newWorkID(), Topic: f.Topic, Reason: strings.TrimSpace(c.Reason)}); err != nil {
					return err
				}
			}
			if err := tx.Discovery().SetDiscoveryJudgment(p.ID, false, strings.TrimSpace(c.Reason)); err != nil {
				return err
			}
			return tx.Proposals().ResolveProposal(p, "rejected", "", now)
		default:
			return work.RefuseV2("invalid_decision", "Choose accept, revisit, reject, or undo.")
		}
	}()
	return out, err
}

func (d *DiscoveryService) Handoff(ctx context.Context, h work.DiscoveryHandoff) (work.ProposalV2, work.DiscoveryFinding, error) {
	return d.discovery.DiscoveryHandoff(ctx, h)
}

type DiscoveryRepository interface {
	DiscoveryProfile(ctx context.Context, machine, project string) (*work.DiscoveryProfile, error)
	SaveDiscoveryProfile(ctx context.Context, machine, project string, p work.DiscoveryProfile) error
	DiscoveryRules(ctx context.Context, machine, project string, offset, limit int) ([]work.DiscoveryRule, error)
	DiscoveryHandoff(ctx context.Context, h work.DiscoveryHandoff) (work.ProposalV2, work.DiscoveryFinding, error)
}

type DiscoveryWorkRepository interface {
	WorkV2Writer
	WorkV2ItemsPage(ctx context.Context, project, owner, status, search string, afterUpdated int64, afterID string, limit int) ([]work.ItemV2, bool, error)
}
