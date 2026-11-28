package planner

import (
	"context"
	"time"
)

// dreamTurnTimeout bounds one dream turn, process start to answer, as
// Codync's background job (host/src/chat/oneshot.rs) does.
const dreamTurnTimeout = 3 * time.Minute

// Dream asks the assistant's smallest model, with no tools, MCP servers,
// rules or the person's configuration, for a Bot memory dream plan in the
// given JSON schema (docs/project-assistants-dreaming.md).
func (p Planner) Dream(ctx context.Context, assistant, system, material, schema string) ([]byte, error) {
	return p.runTurn(ctx, assistant, system, material, schema, dreamTurnTimeout, "dream.json")
}
