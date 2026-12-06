package app

import (
	"context"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// ProposalRepository is the consumer-owned persistence boundary for
// Participation (proposals, decisions, sweeps, and digests). *store.Store
// satisfies it implicitly while preserving the single SQLite file and shared
// atomic WriteWork transaction model. Read paths can be driven by in-memory
// fakes; transactional writes still take *store.WorkTx.
type ProposalRepository interface {
	WriteWork(ctx context.Context, fn func(*store.WorkTx) error) error
	Proposals(ctx context.Context, q store.ProposalQuery) ([]work.Proposal, error)
	ProposalRow(ctx context.Context, id string) (work.Proposal, error)
	ProposalTally(ctx context.Context) (store.ProposalTally, error)
	PendingProposals(ctx context.Context, limit int) ([]string, error)
	DueProposals(ctx context.Context, now time.Time) ([]string, error)
	UnproposedLines(ctx context.Context, limit int) ([]store.UnproposedLine, error)
	Decisions(ctx context.Context, q store.DecisionQuery) ([]work.Decision, error)
	DecisionRow(ctx context.Context, id string) (work.Decision, error)
	DecisionCounts(ctx context.Context) (map[work.DecisionState]int64, error)
	DueDecisions(ctx context.Context, now time.Time) ([]string, error)
	StalePushes(ctx context.Context, since time.Time) ([]string, error)
	TodosOfWork(ctx context.Context, workID string) ([]work.Todo, error)
	HasDigest(ctx context.Context, key string) (bool, error)
	Digests(ctx context.Context, kind work.DigestKind, beforeFrom int64, limit int) ([]store.DigestRow, error)
	MovesBetween(ctx context.Context, from, to time.Time, limit int) ([]store.DigestMove, int, error)
	ProposalsClosedBetween(ctx context.Context, state work.ProposalState, from, to time.Time, limit int) ([]work.Proposal, error)
	DecisionsClosedBetween(ctx context.Context, state work.DecisionState, from, to time.Time, limit int) ([]work.Decision, error)
	HandedOffTodos(ctx context.Context) (int64, error)
	StaleBacklog(ctx context.Context, before time.Time, limit int) ([]work.Item, error)
	WorkBoard(ctx context.Context, project string, since time.Time, limit int) ([]work.Item, bool, error)
	WorkTasks(ctx context.Context, ids []string) (map[string][]store.BrokerRow, error)
}

var _ ProposalRepository = (*store.Store)(nil)

// NewParticipationWithRepository constructs Participation against a
// consumer-owned ProposalRepository. Read paths can be tested with pure
// in-memory fakes; transactional writes remain bound to *store.WorkTx.
func NewParticipationWithRepository(b *WorkBoard, repo ProposalRepository) *Participation {
	p := &Participation{
		Board:     b,
		Store:     repo,
		Proposals: work.DefaultProposalPolicy(),
		Decisions: work.DefaultDecisionPolicy(),
		Digests:   work.DefaultDigestPolicy(),
		Heard:     NewHeard(30 * time.Minute),
	}
	if b != nil && b.Policy.Location != nil {
		p.Proposals.Location, p.Digests.Location = b.Policy.Location, b.Policy.Location
	}
	return p
}

func (p *Participation) store() ProposalRepository {
	if p.Store != nil {
		return p.Store
	}
	if p.Board != nil && p.Board.Store != nil {
		return p.Board.Store
	}
	return nil
}
