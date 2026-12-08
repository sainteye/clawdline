package projectassistanthost

import (
	"context"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// botCallbackGrant reports whether this Bot's Project policy and execution
// mode grant starting daemon-owned callbacks in its own Project.
func botCallbackGrant(bot pa.Bot, dispatchAllowed bool) (bool, string) {
	if !dispatchAllowed {
		return false, "callback_policy"
	}
	if bot.PermissionPolicy == pa.AutoRead || bot.Mode == "plan" || bot.Mode == "read-only" {
		return false, "callback_read_only"
	}
	return true, ""
}

// callbackTurnProvenance verifies that the active turn traces back to a
// person-initiated (or person-steered) turn of this Bot, while refusing
// peer-Bot requests, routines without a grant, and restart-recovery turns.
func (h *Host) callbackTurnProvenance(ctx context.Context, active pa.Turn, turns []pa.Turn, links []pa.WorkLink, roomPerson bool) (bool, string) {
	if pa.RestartReadOnlyTurn(active) {
		return false, "callback_restart_recovery"
	}
	if pa.IsPeerRequest(active.Origin) || active.MainPeerRequest || active.Network != nil {
		return false, "callback_peer_request"
	}
	if active.RoutineRunID != "" {
		return false, "callback_routine"
	}
	if active.Room != nil {
		if roomPerson {
			return true, ""
		}
		return false, "callback_origin"
	}
	if len(pa.PersonMessageIDs(active, turns)) > 0 {
		return true, ""
	}
	if active.Origin == pa.BotReplyOrigin {
		return false, "callback_peer_request"
	}
	if !pa.IsWorkResultTurn(active) {
		return false, "callback_origin"
	}
	turnsByID := make(map[string]pa.Turn, len(turns))
	for _, t := range turns {
		turnsByID[t.ID] = t
	}
	linksByTask := make(map[string]pa.WorkLink, len(links))
	for _, l := range links {
		if l.TaskID != "" && l.Fence.Key == active.Fence.Key {
			linksByTask[l.TaskID] = l
		}
	}
	visited := map[string]bool{active.ID: true}
	cur := active
	for {
		taskID := pa.WorkCompletionTask(cur)
		if taskID == "" || pa.IsWorkReminderTurn(cur) {
			return false, "callback_origin"
		}
		link, ok := linksByTask[taskID]
		if !ok || link.TurnID == "" || visited[link.TurnID] {
			return false, "callback_origin"
		}
		parent, ok := turnsByID[link.TurnID]
		if !ok {
			return false, "callback_origin"
		}
		visited[parent.ID] = true
		if pa.IsPeerRequest(parent.Origin) || parent.MainPeerRequest || parent.Network != nil {
			return false, "callback_peer_request"
		}
		if parent.RoutineRunID != "" {
			return false, "callback_routine"
		}
		if parent.Room != nil {
			if h.roomPersonAuthority(ctx, parent) {
				return true, ""
			}
			return false, "callback_origin"
		}
		if len(pa.PersonMessageIDs(parent, turns)) > 0 {
			return true, ""
		}
		if parent.Origin == pa.BotReplyOrigin {
			return false, "callback_peer_request"
		}
		if !pa.IsWorkResultTurn(parent) {
			return false, "callback_origin"
		}
		cur = parent
	}
}
