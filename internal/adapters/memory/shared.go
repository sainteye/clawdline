package memory

import "sync"

var (
	sharedStoresMu sync.Mutex
	sharedStores   = map[string]*Store{}
)

// SharedStore gives callers using the same daemon directory one write lock.
func SharedStore(stateDir string) *Store {
	sharedStoresMu.Lock()
	defer sharedStoresMu.Unlock()
	if store := sharedStores[stateDir]; store != nil {
		return store
	}
	store := New(stateDir)
	sharedStores[stateDir] = store
	return store
}
