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

// projectDreamTurnTimeout bounds one Project memory dream turn. Its material
// is up to the index and 192 KiB of notes, larger than a Bot's.
const projectDreamTurnTimeout = 10 * time.Minute

// projectDreamModel is the model a Project memory dream asks for: Sonnet on
// Claude Code, as decided for this feature; Codex keeps its own default.
var projectDreamModel = turnModel{claude: "sonnet"}

// ProjectDream asks for a Project memory dream plan with no tools, MCP
// servers, rules or the person's configuration (docs/project-memory.md).
func (p Planner) ProjectDream(ctx context.Context, assistant, system, material, schema string) ([]byte, error) {
	return p.runModelTurn(ctx, assistant, projectDreamModel, system, material, schema, projectDreamTurnTimeout, "project-dream.json")
}
