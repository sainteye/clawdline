package daemonports

import (
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
)

// NewBrokerRepositories binds the broker's domain ports to its shared SQLite handle.
func NewBrokerRepositories(st *store.Store) orchestrator.BrokerRepositories {
	if st == nil {
		return orchestrator.BrokerRepositories{}
	}
	db := st.DB()
	return orchestrator.BrokerRepositories{
		Handover:      proposalstore.NewHandover(db),
		ResourceStore: usagestore.NewResource(db),
		SquadLaunches: squadstore.NewLaunch(db),
		SessionBoards: sessionstore.NewBoard(db),
		SessionPauses: sessionstore.New(db),
	}
}

type participationRepository struct {
	*store.Store
	*proposalstore.ProposalStore
}

// NewProposalRepository binds proposal queries to the same database as Work writes.
func NewProposalRepository(st *store.Store) app.ProposalRepository {
	if st == nil {
		return nil
	}
	return participationRepository{st, proposalstore.NewProposal(st.DB())}
}
