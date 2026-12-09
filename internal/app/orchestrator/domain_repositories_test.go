package orchestrator

import (
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

func newTestStoreRepos(st *store.Store) *brokerstate.StoreRepos {
	if st == nil {
		return nil
	}
	bs := store.NewBrokerStore(st)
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

func testSQLite(repos *brokerstate.StoreRepos) *store.Store {
	return repos.Events.(*store.Store)
}
