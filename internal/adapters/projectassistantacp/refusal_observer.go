package projectassistantacp

import "sync"

// ToolRefusalObserver receives sanitized metadata about a refused Bot MCP tool call.
type ToolRefusalObserver func(botID, tool, code, field string)

var (
	toolRefusalMu        sync.RWMutex
	toolRefusalNextID    int
	toolRefusalObservers = map[int]ToolRefusalObserver{}
)

// RegisterToolRefusalObserver subscribes to refused Bot MCP tool calls and
// returns a function that removes the subscription.
func RegisterToolRefusalObserver(fn ToolRefusalObserver) func() {
	if fn == nil {
		return func() {}
	}
	toolRefusalMu.Lock()
	toolRefusalNextID++
	id := toolRefusalNextID
	toolRefusalObservers[id] = fn
	toolRefusalMu.Unlock()
	return func() {
		toolRefusalMu.Lock()
		delete(toolRefusalObservers, id)
		toolRefusalMu.Unlock()
	}
}

func notifyToolRefusalObservers(botID, tool, code, field string) {
	toolRefusalMu.RLock()
	if len(toolRefusalObservers) == 0 {
		toolRefusalMu.RUnlock()
		return
	}
	snapshot := make([]ToolRefusalObserver, 0, len(toolRefusalObservers))
	for _, fn := range toolRefusalObservers {
		snapshot = append(snapshot, fn)
	}
	toolRefusalMu.RUnlock()
	for _, fn := range snapshot {
		fn(botID, tool, code, field)
	}
}

// NotifyToolRefusalForTest invokes registered tool refusal observers in tests.
func NotifyToolRefusalForTest(botID, tool, code, field string) {
	notifyToolRefusalObservers(botID, tool, code, field)
}
