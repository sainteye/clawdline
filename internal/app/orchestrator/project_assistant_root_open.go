package orchestrator

import (
	"context"
	"log"
	"path/filepath"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// RootBotOwner records which Bot, turn and request opened a Root, so the
// opening Bot can be told once when the Root reports delivery.
type RootBotOwner struct {
	Fence         pa.Fence                   `json:"fence"`
	TurnID        string                     `json:"turn_id"`
	Command       pa.Command                 `json:"command"`
	RequestHash   string                     `json:"request_hash"`
	BotName       string                     `json:"bot_name,omitempty"`
	BotAppearance pa.Appearance              `json:"bot_appearance,omitzero"`
	BotRequestID  string                     `json:"bot_request_id,omitempty"`
	BoardItemID   string                     `json:"board_item_id,omitempty"`
	AutoClose     *bool                      `json:"auto_close,omitempty"`
	PeerDispatch  pa.PeerDispatchAttribution `json:"peer_dispatch,omitzero"`
	// DeliveredAt is when the opening Bot accepted the delivery notice; it
	// is set on the stored row only, never in a request.
	DeliveredAt int64 `json:"delivered_at,omitempty"`
}

func (b *Broker) launchAcceptedRoot(ctx context.Context, a RootAssignment, req RootAssignmentRequest, dir string) {
	launch, cancel := effectContext(ctx)
	go func() {
		defer cancel()
		b.finishRootAssignment(launch, a, req, dir)
		if b.AssistantRootChanged != nil {
			outcome, done := recordContext(launch)
			defer done()
			if err := b.AssistantRootChanged(outcome, a.ID); err != nil {
				log.Printf("broker: Bot Root %s opening projection pending: %v", a.ID, err)
			}
		}
	}()
}

// AssistantRootLink is the chat strip's projection of a Bot-opened Root. Its
// TaskID is the Root Assignment id. Its delivery arrives as AssistantRootDelivery.
func AssistantRootLink(a RootAssignment) pa.WorkLink {
	if a.BotOwner == nil {
		return pa.WorkLink{}
	}
	link := pa.WorkLink{ID: a.ID, TaskID: a.ID, Fence: a.BotOwner.Fence, TurnID: a.BotOwner.TurnID, Title: a.Label,
		BoardItemID: a.BotOwner.BoardItemID, AutoClose: a.BotOwner.AutoClose, BotRequestID: a.BotOwner.BotRequestID, Project: filepath.Base(a.ProjectDir), State: pa.WorkAccepted}
	if a.Executor != nil {
		link.WorkerTerminal = a.Executor.TerminalID
		link.StartedAt = time.Unix(a.Executor.OpenedAt, 0).UTC()
	}
	switch a.State {
	case AssignmentBriefed:
		link.State = pa.WorkExecuting
	case AssignmentAwaitingDialog:
		link.State = pa.WorkWaitingForPerson
	case AssignmentFailed:
		link.State, link.FailureReason = pa.WorkFailed, a.Failure
	}
	if a.BotOwner.DeliveredAt > 0 {
		link.State = pa.WorkCompleted
		link.ResultMessageID = "work-result-" + a.ID
		link.FinishedAt = time.Unix(a.BotOwner.DeliveredAt, 0).UTC()
	} else if a.State != AssignmentFailed && a.Closure != nil {
		link.State = pa.WorkUnknown
		if a.Closure.ClosedAt > 0 {
			link.FinishedAt = time.Unix(a.Closure.ClosedAt, 0).UTC()
		}
	}
	return link
}

// rootBotSection is appended to a Bot-opened Root's brief. It says who
// opened it and how the Bot hears back, and nothing that makes it a child.
func rootBotSection(owner RootBotOwner) string {
	name := owner.BotName
	if name == "" {
		name = "a Bot"
	}
	return "OPENED BY A BOT\nThe Bot " + name + " opened this Root for the person. You are an independently owned Root, not anybody's child: " +
		"the ordinary Root rules in this repository's instruction files apply, including integrating, pushing and recording landings when your scope calls for it. " +
		"When the work is finished and verified, run `clawdline session report --summary \"...\"`; that receipt is what tells " + name + ". If you landed code on main, add `--landed-commit <full SHA>` from the clean delivery checkout. If you already cleaned up that checkout, report from the clean Project checkout.\n\n"
}
