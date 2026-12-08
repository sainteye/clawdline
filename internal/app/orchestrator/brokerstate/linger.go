package brokerstate

import (
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"time"
)

// The tab policy: what a task's end does to its child's tab, decided in one
// place (tabPolicy) and named by one of these rules. The rule is readable
// where it matters: the task's own answer carries it as `tab`
// (GET /v1/orchestrator/tasks/{id}) so that reading the child's files is not
// the only way to know, the settlement's event carries the plan that applied,
// and a close still owed is a row in the ledger.
const (
	// TabRuleLinger: an unscheduled task that ended in success or failure is
	// closed `orchestrator_child_linger` after it ended.
	TabRuleLinger = "child_linger"
	// TabRuleLingerOff: `orchestrator_child_linger` is negative, and every
	// finished unscheduled child is left open, a session of its own.
	TabRuleLingerOff = "child_linger_off"
	// TabRuleUnfinished: an unscheduled task that timed out is left open —
	// its child may still be working, and a person may want to see why it did
	// not finish.
	TabRuleUnfinished = "unfinished_left_open"
	// TabRuleCancelled: a cancelled task's child is stopped at once, whatever
	// else is set. Cancelling is its root's or the person's decision that the
	// child should not go on (cancel.go), so its tab is closed by the effect
	// the cancellation records (closeChild), not lingered: a child still
	// mid-turn is never "at rest", and a linger would never close it. What it
	// committed stays on its branch.
	TabRuleCancelled = "cancelled_closed"
	// The three a scheduled task's `close_tab` names, the Swift app's
	// `scheduledCloseAt`: closed as soon as it may be, after a success only,
	// after any end the child reported (a timeout is left open), or never.
	TabRuleScheduleOnSuccess = "schedule_on_success"
	TabRuleScheduleAlways    = "schedule_always"
	TabRuleScheduleNever     = "schedule_never"
	// TabRuleSpawnFailed: a child that never started is closed at once when
	// its tab is there (closeChild, D11), whatever else is set.
	TabRuleSpawnFailed = "spawn_failed"
	// Owned workers have no terminal to leave open for inspection. Their
	// timeout records an exact stop/join effect with the settlement.
	TabRuleOwnedTimeout    = "owned_timeout_closed"
	TabRuleAssistantReview = "bot_work_closed"
)

// The three values of a schedule's close_tab (domain/schedule.CloseTab), as a
// scheduled task's record keeps them.
const (
	CloseTabOnSuccess = "on_success"
	CloseTabAlways    = "always"
	CloseTabNever     = "never"
)

// TabPlan is what one end does to a task's child's tab: the rule that decided
// it, whether the tab is closed, and how long after the end.
type TabPlan struct {
	Rule  string
	Close bool
	After time.Duration
}

// ScheduleCloseTab is a scheduled task's close_tab. A record written before
// the field existed reads as the schedule default, on_success.
func (r Record) ScheduleTabClosePolicy() string {
	switch r.ScheduleCloseTab {
	case CloseTabAlways, CloseTabNever:
		return r.ScheduleCloseTab
	}
	return CloseTabOnSuccess
}

// TabPolicy is the whole policy. A close it asks for is still made only while
// the tab is the child's own, at rest, and nobody has used it since the task
// ended (lingerStepFor): the rule says when a close is owed, never that it
// may be forced.
func TabPolicy(r Record, end model.State, linger time.Duration) TabPlan {
	if r.AssistantReview != nil && (end == model.StateSuccess || end == model.StateFailure || end == model.StateTimeout) {
		return TabPlan{Rule: TabRuleAssistantReview}
	}
	if r.BotWorker() && (end == model.StateSuccess || end == model.StateFailure) {
		return TabPlan{Rule: TabRuleAssistantReview}
	}
	if r.ChildBackend == "owned" && end == model.StateTimeout {
		return TabPlan{Rule: TabRuleOwnedTimeout, Close: true}
	}
	if end == model.StateSpawnFailed {
		return TabPlan{Rule: TabRuleSpawnFailed, Close: true}
	}
	if end == model.StateCancelled {
		return TabPlan{Rule: TabRuleCancelled, Close: true}
	}
	if r.ScheduleID != "" {
		switch r.ScheduleTabClosePolicy() {
		case CloseTabNever:
			return TabPlan{Rule: TabRuleScheduleNever}
		case CloseTabAlways:
			// "Always" is every end the run reported. A timeout is not one:
			// the child never said it was done, and may still be at work or
			// waiting on the person (scheduled_run.go).
			return TabPlan{Rule: TabRuleScheduleAlways, Close: end != model.StateTimeout}
		}
		return TabPlan{Rule: TabRuleScheduleOnSuccess, Close: end == model.StateSuccess}
	}
	if linger < 0 {
		return TabPlan{Rule: TabRuleLingerOff}
	}
	if end == model.StateSuccess || end == model.StateFailure {
		return TabPlan{Rule: TabRuleLinger, Close: true, After: linger}
	}
	return TabPlan{Rule: TabRuleUnfinished}
}

// TabPlanPayload is a plan as a settlement's event carries it.
func TabPlanPayload(p TabPlan) map[string]any {
	return map[string]any{"rule": p.Rule, "close": p.Close, "after_seconds": int64(p.After / time.Second)}
}

// KeepsChildRecord reports whether an unscheduled child that reached a verdict
// has a record to show after its tab goes away.
func (r Record) KeepsChildRecord() bool {
	return r.ScheduleID == "" && r.ChildTerminalID != "" && !r.FinishedAt.IsZero() &&
		(r.State == model.StateSuccess || r.State == model.StateFailure)
}
