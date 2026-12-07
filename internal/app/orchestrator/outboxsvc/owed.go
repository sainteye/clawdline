package outboxsvc

import (
	"fmt"
	"sort"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// What this broker's records say a session still owes (docs/design-decisions.md
// D01).
//
// A session's "N things not yet settled", and the refusal to close it, used to
// read a table of their own — `obligations`, written by the older dispatch
// skeleton and by nothing the broker did. So a root whose child had delivered
// into the shared tree, and had not had that delivery landed, read as free to
// close: the one fact that makes it not free lived in the broker's landing
// record, which that table never saw. Here the landing record is read, and
// nothing is copied out of it: each obligation below is a projection of one
// record, recomputed at every read, and it closes the moment the record does.

// ErrOwedIncomplete is a ledger that holds rows it cannot decode. Any one of
// them may be a landing some session owes, so the list without them is not the
// list (DG-7): a caller reads it as unknown, never as "owes nothing".
type ErrOwedIncomplete struct{ Unreadable int }

func (e ErrOwedIncomplete) Error() string {
	return fmt.Sprintf("%d stored task(s) could not be read, so what is owed is not known", e.Unreadable)
}

// LandingDebt carries the fields that name a pending landing.
type LandingDebt struct {
	ID, Note              string
	Root                  *model.RootRef
	CreatedAt, FinishedAt time.Time
	Obligation            model.Obligation
}

// OwedOf projects one obligation per task with a pending landing, oldest first.
func OwedOf[R any](records []R, unreadable int, sessions []session.Session,
	debt func(R) (LandingDebt, bool)) ([]task.Obligation, error) {
	if unreadable > 0 {
		return nil, ErrOwedIncomplete{Unreadable: unreadable}
	}
	out := []task.Obligation{}
	for _, record := range records {
		r, ok := debt(record)
		if !ok {
			continue
		}
		note := r.Note
		if split := r.Obligation; split != "" {
			note = string(split) + ": " + note
		}
		base := task.Obligation{
			ID:       "landing:" + r.ID,
			Kind:     task.KindLanding,
			Subject:  r.ID,
			OpenedAt: r.FinishedAt,
			Evidence: task.EvidenceObserved,
			Note:     note,
		}
		if base.OpenedAt.IsZero() {
			base.OpenedAt = r.CreatedAt
		}
		for _, mover := range landingMovers(r.Root, sessions) {
			o := base
			o.Mover = mover
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].OpenedAt.Before(out[j].OpenedAt) })
	return out, nil
}

// landingMovers is who has to record one pending landing.
func landingMovers(root *model.RootRef, sessions []session.Session) []task.Mover {
	if root == nil || root.SessionID == "" {
		return []task.Mover{{Kind: task.MoverPerson}}
	}
	movers := []task.Mover{}
	for _, s := range sessions {
		if !s.IsAssistant() || s.ConversationID != root.SessionID {
			continue
		}
		if root.Assistant != "" && string(s.Assistant) != root.Assistant {
			continue
		}
		movers = append(movers, task.Mover{Kind: task.MoverThisSession, ID: s.ID})
	}
	if len(movers) == 0 {
		movers = append(movers, task.Mover{Kind: task.MoverThisSession, ID: root.SessionID})
	}
	return movers
}
