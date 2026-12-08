package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// NameOwnedSession changes the label of the Root this item's current
// new-session assignment opened, and answers that Root's conversation id. Any
// Session may send it; who sent it is not a gate (2026-11-29). The item,
// assignment and Root are checked and changed in one transaction, so
// reassignment cannot pass between them. It is first-write-only: a repeated
// name is a no-op and a different name is a conflict.
func (w *WorkSystemV2) NameOwnedSession(ctx context.Context, itemID, sessionID, title string) (orchestrator.RootAssignment, string, error) {
	var named orchestrator.RootAssignment
	var owner string
	err := w.Store.WriteWorkV2(ctx, func(tx *store.WorkV2Tx) error {
		item, err := tx.Items().Item(itemID)
		if err != nil {
			return err
		}
		assignment, err := tx.Assignments().ActiveAssignment(itemID)
		if err != nil {
			return err
		}
		if item.OwnerSession == "" || assignment.SessionID != item.OwnerSession ||
			assignment.Mode != "new_session" || assignment.RootAssignment == "" || assignment.TerminalID == "" ||
			assignment.State != "active" {
			return workV2ErrorRaw(http.StatusConflict, "item_unassigned",
				"This item has no active assignment that opened a new Session, so there is no Session to name. "+
					"See its assignment with `clawdline item show "+itemID+"`.")
		}
		owner = assignment.SessionID
		_, err = tx.UpdateOpened(ledger.TableRootAssignments, assignment.RootAssignment, func(opened ledger.Opened) (*ledger.Opened, []ledger.Event, error) {
			if err := json.Unmarshal(opened.Record, &named); err != nil {
				return nil, nil, workV2Error(http.StatusConflict, "root_assignment_unreadable", "The Root Assignment cannot be read.")
			}
			if named.ID != assignment.RootAssignment || named.Executor == nil || named.Executor.TerminalID != assignment.TerminalID ||
				named.Assistant != assignment.Assistant || named.ProjectDir != item.ProjectPath {
				return nil, nil, workV2Error(http.StatusConflict, "root_assignment_mismatch",
					"The active assignment does not match the Session's Root Assignment.")
			}
			if named.AgentNamed {
				if named.Label == title {
					return nil, nil, nil
				}
				return nil, nil, workV2Error(http.StatusConflict, "session_already_named",
					"This Session has already named itself; use the Session's manual title action to change it.")
			}
			named.Label, named.AgentNamed = title, true
			body, err := json.Marshal(named)
			if err != nil {
				return nil, nil, err
			}
			opened.Record, opened.UpdatedAt = body, w.now()
			return &opened, []ledger.Event{{Kind: "root_assignment.session_named", Subject: named.ID,
				Payload: json.RawMessage(`{}`)}}, nil
		})
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ledger.ErrNoOpened) {
			return workV2Error(http.StatusConflict, "root_assignment_missing", "The active assignment has no readable Root Assignment.")
		}
		return err
	})
	return named, owner, mapWorkV2Error(err)
}
