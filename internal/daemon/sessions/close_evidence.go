package sessions

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *sessionCore) CloseEvidence(w http.ResponseWriter, ctx context.Context, id, expected string, force bool) (daemonports.SessionClosePin, bool) {
	var pin daemonports.SessionClosePin
	inv := s.freshReading(ctx)
	snapshot := s.SnapshotFrom(ctx, inv)
	for _, row := range snapshot.Sessions {
		if row.ID != id {
			continue
		}
		c := row.Closeability
		if row.RootAssignment != nil {
			pin.RootAssignment = row.RootAssignment.ID
		}
		processOnly := session.SourceForID(row.ID) == "ps"
		allowed, refusal := closeEvidenceDecision(c, expected, force, processOnly)
		switch refusal {
		case "close_not_proven":
			httptransport.WriteRefusal(w, http.StatusConflict, "close_not_proven", "The Session changed since it was shown. Read it again before closing.")
			return pin, false
		case "close_blocked":
			key := httptransport.FixedRefusalKey("This Session still has unfinished work.")
			httptransport.MarkFixedRefusalKey(w, key)
			httptransport.MarkRefusalCode(w, "close_blocked")
			httptransport.MarkRefusalRule(w, key)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(daemonports.SessionCloseRefusalWire("close_blocked", "This Session still has unfinished work.", c.Reasons))
			return pin, false
		case "closeability_unknown":
			httptransport.WriteRefusal(w, http.StatusConflict, "closeability_unknown", "The Session cannot be read clearly enough to close.")
			return pin, false
		case "close_inventory_unavailable":
			httptransport.WriteRefusal(w, http.StatusConflict, "close_inventory_unavailable", "A fresh Session inventory did not complete. Try again after the next scan.")
			return pin, false
		}
		if allowed && processOnly {
			if row.ProcessPID <= 0 || row.ProcessStart.IsZero() {
				httptransport.WriteRefusal(w, http.StatusConflict, "close_not_proven", "The process identity could not be verified. Read it again before closing.")
				return pin, false
			}
			pin.PID, pin.Started = row.ProcessPID, row.ProcessStart
		}
		return pin, allowed
	}
	// Gone is the named session's own source's word: a tmux pane tmux listed
	// completely is gone while iTerm2 is turned off, an iTerm2 session is not.
	if proves, _ := inv.ProvesAbsence(session.SourceForID(id)); proves {
		httptransport.WriteRefusal(w, http.StatusNotFound, "session_not_found", "That Session is no longer present.")
	} else {
		httptransport.WriteRefusal(w, http.StatusConflict, "close_inventory_unavailable", "A fresh Session inventory did not complete. Try again after the next scan.")
	}
	return pin, false
}

func closeEvidenceDecision(c contract.Closeability, expected string, force, processOnly bool) (bool, string) {
	if processOnly && c.State == contract.CloseabilityStateUnknown && recoverableProcessOnly(c) {
		// The process table proved the exact running assistant, but no terminal
		// backend can read or type into it. The first close returns the reasons;
		// only a second explicit decision pinned to this version may signal it.
		if expected == "" || expected != c.Version {
			return false, "close_not_proven"
		}
		if !force {
			return false, "close_blocked"
		}
		return true, ""
	}
	// A person may override unreadable work records, but only for an owned
	// terminal in a fresh inventory and the exact reading they confirmed.
	if !processOnly && c.State == contract.CloseabilityStateUnknown && c.Source.Freshness == "current" {
		inventoryOK := true
		for _, reason := range c.Reasons {
			if reason.Code == "session_inventory_stale" || reason.Code == "session_inventory_missing" {
				inventoryOK = false
			}
		}
		if inventoryOK {
			if expected == "" || c.Version == "" || expected != c.Version {
				return false, "close_not_proven"
			}
			if force {
				return true, ""
			}
			return false, "close_blocked"
		}
	}
	// A failed fresh scan is a retryable inability to verify, regardless of
	// the version the last successful list advertised. Do not imply that the
	// Session itself changed when only the inventory reader failed.
	if c.State == contract.CloseabilityStateUnknown {
		inventoryProblem := false
		for _, reason := range c.Reasons {
			if reason.Code == "session_inventory_stale" || reason.Code == "session_inventory_missing" {
				inventoryProblem = true
			} else if reason.Kind == "evidence" {
				return false, "closeability_unknown"
			}
		}
		if inventoryProblem {
			return false, "close_inventory_unavailable"
		}
		return false, "closeability_unknown"
	}
	if expected != "" && c.Version != expected {
		return false, "close_not_proven"
	}
	switch c.State {
	case contract.CloseabilityStateSafe:
		return true, ""
	case contract.CloseabilityStateBlocked:
		if force {
			return true, ""
		}
		return false, "close_blocked"
	default:
		return false, "closeability_unknown"
	}
}

func recoverableProcessOnly(c contract.Closeability) bool {
	if c.Version == "" || c.Source.Freshness != "current" || len(c.Reasons) == 0 {
		return false
	}
	for _, reason := range c.Reasons {
		if reason.Kind != "evidence" ||
			(reason.Code != "session_identity_unbound" && reason.Code != "terminal_unreadable") {
			return false
		}
	}
	return true
}
