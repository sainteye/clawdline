package orchestrator

import (
	"github.com/sainteye/clawdline/internal/adapters/proposalstore"
	"github.com/sainteye/clawdline/internal/adapters/sessionstore"
	"github.com/sainteye/clawdline/internal/adapters/squadstore"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/usagestore"
)

func testBrokerRepositories(st *store.Store) BrokerRepositories {
	if st == nil {
		return BrokerRepositories{}
	}
	db := st.DB()
	return BrokerRepositories{
		Handover:         proposalstore.NewHandover(db),
		WorkItems:        &st.Work.Items,
		WorkBoard:        &st.Work.Board,
		WorkTodos:        &st.Work.Workflow,
		WorkflowLaunches: &st.Work.Workflow,
		ResourceStore:    usagestore.NewResource(db),
		SquadLaunches:    squadstore.NewLaunch(db),
		SessionBoards:    sessionstore.NewBoard(db),
		SessionPauses:    sessionstore.New(db),
	}
}
