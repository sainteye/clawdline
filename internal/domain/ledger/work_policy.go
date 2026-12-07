package ledger

import (
	"encoding/json"
	"time"

	"github.com/sainteye/clawdline/internal/domain/work"
)

// WorkV2RootLandingLimit is how many root landings one item keeps. An item re-enters deploying
// once a cycle, so this is many reopenings; at the limit a new landing is
// refused and nothing is evicted.
const WorkV2RootLandingLimit = 64

const WorkV2OpenLimit = 2_000

// MoveOf is the row a change writes.
func MoveOf(id string, c work.Change, at time.Time) WorkMove {
	evidence := c.Evidence
	if evidence == nil {
		evidence = map[string]any{}
	}
	body, _ := json.Marshal(evidence)
	return WorkMove{WorkID: id, From: c.From, To: c.To, State: c.State, Trigger: c.Trigger, Actor: c.Actor,
		Evidence: body, At: at}
}
