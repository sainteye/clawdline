package http

import (
	"context"
	"log"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (s *Server) childReminderPass(ctx context.Context, rows []session.Session, now time.Time) {
	live := make(map[string]session.Session, len(rows))
	for _, row := range rows {
		if row.Observation.Freshness == session.FreshnessCurrent && row.ConversationID != "" && row.IsAssistant() {
			live[row.ID] = row
		}
	}
	children, err := s.broker.LiveBotChildren(ctx)
	if err != nil {
		log.Printf("Bot child reminders: task inventory unavailable: %v", err)
		return
	}
	priorIdle := s.workClose.childIdleSince
	s.workClose.childIdleSince = make(map[string]time.Time)
	for _, r := range children {
		if ctx.Err() != nil {
			return
		}
		row, ok := live[r.ChildTerminalID]
		if !ok || !orchestrator.SameAssistantWorkSession(r, row) {
			continue
		}
		round := r.WorkerExpectedRound()
		roundStart := r.WorkerRoundStartedAt()
		if roundStart.IsZero() {
			continue
		}
		var already orchestrator.WorkerReminderConditions
		if r.WorkerReminders != nil && r.WorkerReminders.Round == round {
			already = r.WorkerReminders.Conditions
		}
		deliveryUnknown := r.AssistantReview != nil && r.AssistantReview.DeliveryUnknown
		var idleAnchor time.Time
		if row.State == session.StateIdle {
			if row.Activity.Known() {
				idleAnchor = roundStart
				if row.Activity.At.After(idleAnchor) {
					idleAnchor = row.Activity.At
				}
			} else {
				key := r.ID + "/" + row.ConversationID + "/" + strconv.Itoa(round)
				idleAnchor = priorIdle[key]
				if idleAnchor.IsZero() {
					idleAnchor = now
				}
				s.workClose.childIdleSince[key] = idleAnchor
			}
		}
		cond := childReminderActivity(row, roundStart, idleAnchor, deliveryUnknown, now) &^ already
		if cond == 0 {
			continue
		}
		d := orchestrator.WorkerReminder{
			TaskID:          r.ID,
			Round:           round,
			Conversation:    row.ConversationID,
			Conditions:      cond,
			State:           row.State,
			DeliveryUnknown: deliveryUnknown,
			Tail:            s.rootReminderTail(row),
			Language:        brokerLanguage(s),
			At:              now,
		}
		if err := s.broker.RecordWorkerReminder(ctx, d); err != nil {
			log.Printf("Bot child %s reminder receipt: %v", r.ID, err)
		}
	}
}

func childReminderActivity(row session.Session, roundStart, idleAnchor time.Time, deliveryUnknown bool, now time.Time) orchestrator.WorkerReminderConditions {
	if deliveryUnknown {
		if row.State == session.StateIdle && !idleAnchor.IsZero() && now.Sub(idleAnchor) >= workAutoCloseIdleLimit {
			return orchestrator.WorkerUnreportedDeliveryUnknown
		}
		return 0
	}
	if row.State == session.StateIdle && !idleAnchor.IsZero() &&
		now.Sub(roundStart) >= workAutoCloseIdleLimit && now.Sub(idleAnchor) >= workAutoCloseIdleLimit {
		return orchestrator.WorkerUnreportedIdle
	}
	if row.State == session.StateWorking && row.Activity.Known() &&
		now.Sub(roundStart) >= rootUnreportedStuckLimit && now.Sub(row.Activity.At) >= rootUnreportedStuckLimit {
		return orchestrator.WorkerUnreportedStuck
	}
	return 0
}
