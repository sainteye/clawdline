package workv2

import (
	"context"
	"log"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/session"
)

const workerEarlyIdleLimit = 5 * time.Minute

// SweepChildReminders looks for live children that owe a work report.
func (s *automaticClose) SweepChildReminders(ctx context.Context, rows []session.Session, now time.Time) {
	live := make(map[string]session.Session, len(rows))
	for _, row := range rows {
		if row.Observation.Freshness == session.FreshnessCurrent && row.ConversationID != "" && row.IsAssistant() {
			live[row.ID] = row
		}
	}
	children, err := s.ports.Broker.Actions.LiveBotChildren(ctx)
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
		if !ok || !brokerstate.SameAssistantWorkSession(r, row) {
			continue
		}
		round := r.WorkerExpectedRound()
		roundStart := r.WorkerRoundStartedAt()
		if roundStart.IsZero() {
			continue
		}
		var already model.WorkerReminderConditions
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
		hasProgress := false
		if round == 1 && already&(model.WorkerUnreportedEarlyIdle|model.WorkerUnreportedStuck) == 0 &&
			childEarlyIdleWindowElapsed(row, roundStart, now) && s.ports.Store != nil {
			if notes, noteErr := s.ports.Store.Tasks.Broker.BrokerNotes(ctx, r.ID, 1); noteErr != nil || len(notes) > 0 {
				// Fail closed on store errors: never treat an unreadable note ledger as no progress.
				hasProgress = true
			}
		}
		cond := childReminderActivity(row, round, roundStart, idleAnchor, deliveryUnknown, hasProgress, now) &^ already
		if cond == 0 {
			continue
		}
		d := botsvc.WorkerReminder{
			TaskID:          r.ID,
			Round:           round,
			Conversation:    row.ConversationID,
			Conditions:      cond,
			State:           row.State,
			DeliveryUnknown: deliveryUnknown,
			Tail:            s.rootReminderTail(row),
			Language:        s.ports.Close.ReminderLanguage(),
			At:              now,
		}
		if err := s.ports.Broker.Actions.RecordWorkerReminder(ctx, d); err != nil {
			log.Printf("Bot child %s reminder receipt: %v", r.ID, err)
		}
	}
}

func childEarlyIdleWindowElapsed(row session.Session, roundStart, now time.Time) bool {
	if row.State != session.StateWorking && row.State != session.StateUnknown {
		return false
	}
	if now.Sub(roundStart) < workerEarlyIdleLimit {
		return false
	}
	if !row.Activity.Known() {
		return true
	}
	// Activity stopped within the startup burst window and stayed quiet for workerEarlyIdleLimit.
	return row.Activity.At.Sub(roundStart) <= workAutoCloseIdleLimit && now.Sub(row.Activity.At) >= workerEarlyIdleLimit
}

func childReminderActivity(row session.Session, round int, roundStart, idleAnchor time.Time, deliveryUnknown, hasProgress bool, now time.Time) model.WorkerReminderConditions {
	if row.State == session.StateIdle && !idleAnchor.IsZero() && now.Sub(idleAnchor) >= workAutoCloseIdleLimit {
		if deliveryUnknown {
			return model.WorkerUnreportedDeliveryUnknown
		}
		if now.Sub(roundStart) >= workAutoCloseIdleLimit {
			return model.WorkerUnreportedIdle
		}
		return 0
	}
	if row.State == session.StateWorking && row.Activity.Known() &&
		now.Sub(roundStart) >= rootUnreportedStuckLimit && now.Sub(row.Activity.At) >= rootUnreportedStuckLimit {
		return model.WorkerUnreportedStuck
	}
	if round == 1 && !hasProgress && childEarlyIdleWindowElapsed(row, roundStart, now) {
		return model.WorkerUnreportedEarlyIdle
	}
	return 0
}
