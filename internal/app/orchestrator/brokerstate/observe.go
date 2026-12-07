package brokerstate

import (
	"time"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// Reading is the one reading of the machine a pass is decided against.
type Reading struct {
	Inventory session.Inventory
	Sessions  map[string]session.Session
	Complete  bool
	// sources is each source's own completeness, by backend name ("tmux",
	// "iterm", "ps"). A question about one tab is answered by the source that
	// owns it (D05 ③); nil means the reading did not say, which answers no
	// such question.
	Sources map[string]bool
	At      time.Time
}

func (r Reading) Session(terminalID string) (session.Session, bool) {
	s, ok := r.Sessions[terminalID]
	return s, ok
}

// SourceComplete is whether the source that owns backend answered completely.
// A backend the reading has no word about is not complete: unknown is not
// "listed, and absent".
func (r Reading) SourceComplete(backend string) bool {
	if backend == "" {
		return false
	}
	complete, said := r.Sources[backend]
	return said && complete
}
