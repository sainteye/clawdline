package orchestrator

import "github.com/sainteye/clawdline/internal/adapters/store"

func testSQLite(port BrokerStorePort) *store.Store {
	return port.(*store.BrokerStore).Store
}
