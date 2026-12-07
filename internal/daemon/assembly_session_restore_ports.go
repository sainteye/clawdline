package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// restoreChildren is which rows are the broker's own children: a task names
// the row's terminal as its child's, and the process in it is that task's
// (ownChild — the same rule the task list uses, so a terminal id tmux has
// since handed to an unrelated pane is not mistaken for one).
func (part *sessionAssembly) restoreChildren(ctx context.Context, rows []session.Session) map[string]bool {
	s := part.server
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
		if ownChild := s.orchestratorHooks().OwnChild; ownChild != nil && ownChild(rec, daemonports.SessionLive(row)) {
			out[row.ID] = true
		}
	}
	return out
}

// restoreTitle is the manual title the list would show for this row, when
// there is one. The recorder falls back to the session's own name.
func (part *sessionAssembly) restoreTitle(_ context.Context, row session.Session) string {
	s := part.server
	view := s.withOwnSessionTitles(ownrecords.Snapshot{}, time.Now())
	return view.TitleOf(daemonports.SessionLive(row), row.CustomTitle, nil).Manual
}

// installedRoles reads the machine's Squad catalog once, on first use, for
// the rows of one request. An unreadable catalog installs nothing.
func (part *sessionAssembly) installedRoles(ctx context.Context) func(string) bool {
	s := part.server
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

func (part *sessionAssembly) closeAndArchive(w http.ResponseWriter, r *http.Request, id string, body contract.ArchiveRequest) (store.ArchiveRow, bool) {
	s := part.server
	item, err := s.actions().Find(r.Context(), id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return store.ArchiveRow{}, false
	}
	if item.ConversationID == "" {
		httptransport.WriteRefusal(w, http.StatusConflict, app.ArchiveNoConversation, "That Session has no conversation to archive.")
		return store.ArchiveRow{}, false
	}
	var pin processPin
	if !s.closeEvidence(w, r.Context(), id, body.ExpectedCloseabilityVersion, body.Force, &pin) {
		return store.ArchiveRow{}, false
	}
	// The whole close ladder, as a close has it.
	ctx, cancel := context.WithTimeout(r.Context(), daemonports.CloseBudget)
	defer cancel()
	closed, row, err := s.closeActions(r).Archive(ctx, id, body.Force)
	// Archive can fail after the Session closed because its conversation row
	// could not be filed. The Root's close receipt still describes that close.
	var archiveRefusal app.Refusal
	if closed.ID == id && (err == nil || (errors.As(err, &archiveRefusal) && archiveRefusal.Code == app.ArchiveNotRecorded)) {
		if receiptErr := s.recordRootClosure(ctx, pin.rootAssignment, closed, "archive", body.Force); receiptErr != nil {
			daemonports.WriteRootCloseReceiptRefusal(w)
			return store.ArchiveRow{}, false
		}
	}
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return store.ArchiveRow{}, false
	}
	return row, true
}
