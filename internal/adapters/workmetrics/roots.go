package workmetrics

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
)

func (b graphBuilder) addRoots(s snapshot) {
	roots := make(map[string]model.RootAssignment)
	knownReports := make(map[string]string)
	for _, row := range s.roots {
		a := row.val
		if a.BotOwner == nil || a.Executor == nil {
			continue
		}
		roots[a.ID] = a
		id := task(a.ID)
		if a.Executor.TerminalID != "" {
			b.Handoffs[id] = timestamp(a.Executor.OpenedAt)
		}
		b.Link(turnRef(a.BotOwner.Fence.Key, a.BotOwner.TurnID), id)
		if a.BotOwner.DeliveryID != "" {
			knownReports[a.BotOwner.DeliveryID] = a.ID
		}
	}
	for _, row := range s.work {
		if _, ok := roots[row.val.TaskID]; ok && row.val.RootReportID != "" {
			knownReports[row.val.RootReportID] = row.val.TaskID
		}
	}

	// Older receipts have no assignment ID. A receipt already bound by the
	// broker can identify its conversation for earlier reports from that
	// same conversation. A terminal alone cannot identify a reused pane.
	byConversation := make(map[[2]string]string)
	for _, d := range s.reports {
		rootID := d.assignment
		if rootID == "" {
			rootID = knownReports[d.id]
		}
		if rootID != "" && roots[rootID].ID != "" {
			key := [2]string{d.conversation, d.terminal}
			if previous, ok := byConversation[key]; !ok || previous == rootID {
				byConversation[key] = rootID
			} else {
				byConversation[key] = ""
			}
		}
	}
	for _, d := range s.reports {
		rootID := d.assignment
		if rootID == "" {
			rootID = knownReports[d.id]
		}
		if rootID == "" {
			rootID = byConversation[[2]string{d.conversation, d.terminal}]
		}
		root, ok := roots[rootID]
		if !ok || d.terminal != root.Executor.TerminalID || d.at.Before(timestamp(root.Executor.OpenedAt)) {
			continue
		}
		id := task(rootID)
		b.bindSession(id, d.conversation)
		if d.Repository != "" {
			b.addCommit(id, root.ProjectDir, d.SHA, d.at, false)
		}
	}
}
