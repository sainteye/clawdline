package orchestrator

import (
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
)

func testSQLite(port brokerstate.BrokerStorePort) *store.Store {
	if observed, ok := port.(*deadLetterPushStore); ok {
		port = observed.BrokerStorePort
	}
	return port.(*store.BrokerStore).Store
}
