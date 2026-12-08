package orchestrator

import "github.com/sainteye/clawdline/internal/adapters/store"

func testSQLite(port BrokerStorePort) *store.Store {
	if observed, ok := port.(*deadLetterPushStore); ok {
		port = observed.BrokerStorePort
	}
	return port.(*store.BrokerStore).Store
}
