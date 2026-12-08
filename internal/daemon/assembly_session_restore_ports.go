package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// restoreChildren is which rows are the broker's own children: a task names
// the row's terminal as its child's, and the process in it is that task's
// (ownChild — the same rule the task list uses, so a terminal id tmux has
// since handed to an unrelated pane is not mistaken for one).
func restoreChildren(s *Server, ctx context.Context, rows []session.Session) map[string]bool {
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
		if ownChild := orchestratorHooks(s).OwnChild; ownChild != nil && ownChild(rec, daemonports.SessionLive(row)) {
			out[row.ID] = true
		}
	}
	return out
}

// restoreTitle is the manual title the list would show for this row, when
// there is one. The recorder falls back to the session's own name.
func restoreTitle(s *Server, _ context.Context, row session.Session) string {
	view := withOwnSessionTitles(s, ownrecords.Snapshot{}, time.Now())
	return view.TitleOf(daemonports.SessionLive(row), row.CustomTitle, nil).Manual
}

// installedRoles reads the machine's Squad catalog once, on first use, for
// the rows of one request. An unreadable catalog installs nothing.
func installedRoles(s *Server, ctx context.Context) func(string) bool {
	var have map[string]bool
	return func(id string) bool {
		if have == nil {
			have = map[string]bool{}
			if c, err := squadCatalog(s, ctx); err == nil {
				for _, d := range c.Definitions {
					have[d.DefinitionID] = true
				}
			}
		}
		return have[id]
	}
}

func closeAndArchive(s *Server, w http.ResponseWriter, r *http.Request, id string, body contract.ArchiveRequest) (ledger.ArchiveRow, bool) {
	item, err := actions(s).Find(r.Context(), id)
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return ledger.ArchiveRow{}, false
	}
	if item.ConversationID == "" {
		httptransport.WriteRefusal(w, http.StatusConflict, app.ArchiveNoConversation, "That Session has no conversation to archive.")
		return ledger.ArchiveRow{}, false
	}
	var pin processPin
	if !closeEvidence(s, w, r.Context(), id, body.ExpectedCloseabilityVersion, body.Force, &pin) {
		return ledger.ArchiveRow{}, false
	}
	// The whole close ladder, as a close has it.
	ctx, cancel := context.WithTimeout(r.Context(), daemonports.CloseBudget)
	defer cancel()
	closed, row, err := closeActions(s, r).Archive(ctx, id, body.Force)
	// Archive can fail after the Session closed because its conversation row
	// could not be filed. The Root's close receipt still describes that close.
	var archiveRefusal app.Refusal
	if closed.ID == id && (err == nil || (errors.As(err, &archiveRefusal) && archiveRefusal.Code == app.ArchiveNotRecorded)) {
		if receiptErr := recordRootClosure(s, ctx, pin.rootAssignment, closed, "archive", body.Force); receiptErr != nil {
			daemonports.WriteRootCloseReceiptRefusal(w)
			return ledger.ArchiveRow{}, false
		}
	}
	if err != nil {
		daemonports.WriteActionRefusal(w, err)
		return ledger.ArchiveRow{}, false
	}
	return row, true
}
