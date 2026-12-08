package dispatchsvc

import (
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
)

// MilestoneHandoffForLine is the recorded milestone handoff whose receiver
// was typed this line, by the package directory the daemon chose for it.
func (b *Coordination) MilestoneHandoffForLine(ctx context.Context, line string) (brokerstate.Handoff, bool) {
	text := strings.TrimSpace(line)
	if !strings.HasPrefix(text, outboxsvc.MilestoneLineOpening) {
		return brokerstate.Handoff{}, false
	}
	list, err := b.Handoffs(ctx)
	if err != nil {
		return brokerstate.Handoff{}, false
	}
	for _, h := range list {
		if h.Milestone && h.Dir != "" &&
			strings.HasPrefix(text, outboxsvc.MilestoneLineOpening+filepath.Join(h.Dir, "handoff.md")+" ") {
			return h, true
		}
	}
	return brokerstate.Handoff{}, false
}

// NameHandoff gives an untitled handoff the title a naming model chose. A
// title the sender gave, or one already chosen, is never replaced; the bool
// says whether this call set it.
func (b *Coordination) NameHandoff(ctx context.Context, id, title string) (brokerstate.Handoff, bool, error) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > brokerstate.HandoffTitleLimit {
		return brokerstate.Handoff{}, false, BadHandoff("title is 1 to 200 characters.")
	}
	set := false
	h, err := b.UpdateHandoff(ctx, id, "handoff.named", func(x *brokerstate.Handoff) {
		if strings.TrimSpace(x.Title) == "" {
			x.Title, set = title, true
		}
	})
	return h, set, err
}
