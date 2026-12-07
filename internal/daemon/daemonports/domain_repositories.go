package daemonports

import (
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/workstore"
	"github.com/sainteye/clawdline/internal/app"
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
