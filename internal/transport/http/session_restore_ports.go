package http

import (
	"context"
	"errors"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// restoreChildren is which rows are the broker's own children: a task names
// the row's terminal as its child's, and the process in it is that task's
// (ownChild — the same rule the task list uses, so a terminal id tmux has
// since handed to an unrelated pane is not mistaken for one).
func (s *Server) restoreChildren(ctx context.Context, rows []session.Session) map[string]bool {
	out := map[string]bool{}
	if s.broker == nil {
		return out
	}
	records, _, err := s.broker.Records(ctx)
	if err != nil {
		// Unknown is not "none": with no way to tell, every row a task could
		// have opened is left out rather than risk offering a child back.
		for _, row := range rows {
			out[row.ID] = true
		}
		return out
	}
	byTerminal := map[string]session.Session{}
	for _, row := range rows {
		byTerminal[row.ID] = row
	}
	for _, rec := range records {
		row, ok := byTerminal[rec.ChildTerminalID]
		if rec.ChildTerminalID == "" || !ok {
			continue
		}
		if ownChild := s.orchestratorHooks().OwnChild; ownChild != nil && ownChild(rec, liveOf(row)) {
			out[row.ID] = true
		}
	}
	return out
}

// restoreTitle is the manual title the list would show for this row, when
// there is one. The recorder falls back to the session's own name.
func (s *Server) restoreTitle(_ context.Context, row session.Session) string {
	view := s.withOwnSessionTitles(ownrecords.Snapshot{}, time.Now())
	return view.TitleOf(liveOf(row), row.CustomTitle, nil).Manual
}

// tryOpening is admitOpening for a row of a batch: a full queue is that row's
// answer (over_capacity), not the whole request's.
func tryOpening(ctx context.Context) (func(), bool) {
	select {
	case openQueue <- struct{}{}:
	default:
		return nil, false
	}
	select {
	case opening <- struct{}{}:
		return func() { <-opening; <-openQueue }, true
	case <-ctx.Done():
		<-openQueue
		return nil, false
	}
}

// installedRoles reads the machine's Squad catalog once, on first use, for
// the rows of one request. An unreadable catalog installs nothing.
func (s *Server) installedRoles(ctx context.Context) func(string) bool {
	var have map[string]bool
	return func(id string) bool {
		if have == nil {
			have = map[string]bool{}
			if c, err := s.squadCatalog(ctx); err == nil {
				for _, d := range c.Definitions {
					have[d.DefinitionID] = true
				}
			}
		}
		return have[id]
	}
}

func (s *Server) closeAndArchive(w http.ResponseWriter, r *http.Request, id string, body contract.ArchiveRequest) (store.ArchiveRow, bool) {
	item, err := s.actions().Find(r.Context(), id)
	if err != nil {
		writeActionRefusal(w, err)
		return store.ArchiveRow{}, false
	}
	if item.ConversationID == "" {
		writeRefusal(w, http.StatusConflict, app.ArchiveNoConversation, "That Session has no conversation to archive.")
		return store.ArchiveRow{}, false
	}
	var pin processPin
	if !s.closeEvidence(w, r.Context(), id, body.ExpectedCloseabilityVersion, body.Force, &pin) {
		return store.ArchiveRow{}, false
	}
	// The whole close ladder, as a close has it.
	ctx, cancel := context.WithTimeout(r.Context(), closeBudget)
	defer cancel()
	closed, row, err := s.closeActions(r).Archive(ctx, id, body.Force)
	// Archive can fail after the Session closed because its conversation row
	// could not be filed. The Root's close receipt still describes that close.
	var archiveRefusal app.Refusal
	if closed.ID == id && (err == nil || (errors.As(err, &archiveRefusal) && archiveRefusal.Code == app.ArchiveNotRecorded)) {
		if receiptErr := s.recordRootClosure(ctx, pin.rootAssignment, closed, "archive", body.Force); receiptErr != nil {
			writeRootCloseReceiptRefusal(w)
			return store.ArchiveRow{}, false
		}
	}
	if err != nil {
		writeActionRefusal(w, err)
		return store.ArchiveRow{}, false
	}
	return row, true
}
