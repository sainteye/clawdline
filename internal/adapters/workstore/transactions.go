package workstore

import (
	"context"
	"database/sql"
	domainledger "github.com/sainteye/clawdline/internal/domain/ledger"
)

// WorkV2Tx exposes scoped operations that share one SQL transaction,
// write count, and post-commit state.
type WorkV2Tx struct{ *workV2State }

type workV2State struct {
	ctx   context.Context
	tx    *sql.Tx
	s     *repository
	wrote int64
	// added records files written before commit. dropped records files removed
	// once their rows have committed.
	added, dropped []imageRef
	changes        []domainledger.WorkV2Change
}

type ItemTx struct{ *workV2State }

func (t *WorkV2Tx) Items() *ItemTx { return &ItemTx{t.workV2State} }

type AssignmentTx struct{ *workV2State }

func (t *WorkV2Tx) Assignments() *AssignmentTx { return &AssignmentTx{t.workV2State} }

type GateTx struct{ *workV2State }

func (t *WorkV2Tx) Gates() *GateTx { return &GateTx{t.workV2State} }

type TodoTx struct{ *workV2State }

func (t *WorkV2Tx) Todos() *TodoTx { return &TodoTx{t.workV2State} }

type DiscoveryTx struct{ *workV2State }

func (t *WorkV2Tx) Discovery() *DiscoveryTx { return &DiscoveryTx{t.workV2State} }

type DocumentTx struct{ *workV2State }

func (t *WorkV2Tx) Documents() *DocumentTx { return &DocumentTx{t.workV2State} }

type ProposalTx struct{ *workV2State }

func (t *WorkV2Tx) Proposals() *ProposalTx { return &ProposalTx{t.workV2State} }

type IssueLinkTx struct{ *workV2State }

func (t *WorkV2Tx) Issues() *IssueLinkTx { return &IssueLinkTx{t.workV2State} }

type OpsTx struct{ *workV2State }

func (t *WorkV2Tx) Ops() *OpsTx { return &OpsTx{t.workV2State} }

type InterventionTx struct{ *workV2State }

func (t *WorkV2Tx) Interventions() *InterventionTx { return &InterventionTx{t.workV2State} }

type LandingTx interface {
	RecordRootLanding(domainledger.RootLanding) (domainledger.RootLanding, error)
	RootLandings(workID string) ([]domainledger.RootLanding, error)
}

func (t *WorkV2Tx) Landings() LandingTx {
	return t.s.landingTx(t.ctx, t.tx, &t.wrote)
}

// BrokerTodoTx joins a task change and its to-dos in a broker-owned transaction.
type BrokerTodoTx struct {
	ctx   context.Context
	tx    *sql.Tx
	wrote *int64
}

func NewBrokerTodoTx(ctx context.Context, tx *sql.Tx, wrote *int64) *BrokerTodoTx {
	return &BrokerTodoTx{ctx: ctx, tx: tx, wrote: wrote}
}
