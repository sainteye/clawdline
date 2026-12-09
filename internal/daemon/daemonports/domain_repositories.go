package daemonports

import (
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/workstore"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

type participationRepository struct {
	*workstore.BoardStore
	*proposalstore.ProposalStore
}

// NewProposalRepository binds proposal queries to the same database as Work writes.
func NewProposalRepository(st *store.Store) app.ProposalRepository {
	if st == nil {
		return nil
	}
	return participationRepository{&st.Work.Board, proposalstore.NewProposal(st.DB())}
}

// NewWorkV2Repository binds scoped work projections and broker landings to
// the same database as the transaction writer.
func NewWorkV2Repository(st *store.Store) app.WorkV2Ports {
	if st == nil {
		return app.WorkV2Ports{}
	}
	return app.WorkV2Ports{
		WorkItemRepository:         &st.Work.Items,
		WorkAssignmentRepository:   &st.Work.Assignments,
		WorkVerificationRepository: &st.Work.Gates,
		WorkMediaRepository:        &st.Work.Media,
		WorkTodoRepository:         &st.Work.Todos,
		WorkLandingReader:          st.Tasks.Broker,
	}
}

// NewBrokerStoreRepos wires the SQLite-backed repositories behind one Store
// into the broker's explicit repository bundle.
func NewBrokerStoreRepos(st *store.Store) *brokerstate.StoreRepos {
	if st == nil {
		return nil
	}
	return BrokerStoreRepos(store.NewBrokerStore(st))
}

// BrokerStoreRepos maps a store.BrokerStore onto brokerstate.StoreRepos.
func BrokerStoreRepos(bs *store.BrokerStore) *brokerstate.StoreRepos {
	if bs == nil {
		return nil
	}
	return &brokerstate.StoreRepos{
		Events:        bs.Store,
		Tasks:         bs.Tasks,
		Notices:       bs.Notices,
		Coord:         bs.Coord,
		Outbox:        bs.Outbox,
		Receipts:      bs.Receipts,
		Handovers:     bs.Handovers,
		Resources:     bs.Resources,
		SessionBoards: bs.SessionBoards,
		SessionPauses: bs.Sessions,
		Launches:      bs.Launches,
		WorkBoard:     bs.WorkBoard,
		WorkItems:     bs.WorkItems,
		Todos:         bs.Workflow,
		Workflow:      bs.Workflow,
	}
}
