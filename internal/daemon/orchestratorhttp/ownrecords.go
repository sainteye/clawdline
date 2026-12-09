package orchestratorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/ownrecords"
	"github.com/sainteye/clawdline/internal/adapters/projects"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// This daemon's own records, converted to the shape the session list's
// projections read (ownrecords/own.go), so that the crown, the task chips,
// the waits, the delivery ticks and the titles come from this daemon's store
// first and the Swift app's is only history beside it (cutover B1).
//
// Every identity below is one this daemon's own evidence gives, and each says
// which evidence. A record that no evidence ties to a live session is still
// carried — it is somebody's task, wait or handoff — but without process
// facts, so the Swift app's six-fact rule matches it to nobody.

// eventSessionDelivered is what the broker records when a root reports its
// turn delivered (orchestrator.ReportSessionDelivery).
const eventSessionDelivered = "session.delivered"

// errOwnRecords is one of this daemon's own sources that could not be read.
// It is evidence missing, never an empty list (DG-7).
var errOwnRecords = errors.New("this daemon's own records could not all be read")

func secondsOf(t time.Time) ownrecords.Seconds {
	return ownrecords.Seconds(float64(t.UnixNano()) / 1e9)
}

func secondsPtrOf(t time.Time) *ownrecords.Seconds {
	if t.IsZero() {
		return nil
	}
	v := secondsOf(t)
	return &v
}

func stringPtr(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// OwnOverlay reads the records and converts them against the sessions on
// screen. err is set when any source failed; what the others said is still
// returned, so the caller can list it under "unknown" (DG-7).
func (s *Service) OwnOverlay(ctx context.Context, lives []ownrecords.Live) (ownrecords.Own, error) {
	records, unreadable, err := s.broker().Ledger.Records(ctx)
	return s.OwnOverlayOf(ctx, lives, records, unreadable, err)
}

// OwnOverlayOf is OwnOverlay over tasks already read: the whole ledger, or
// the part of it the sessions in lives can be told by (Broker.SessionTasks).
func (s *Service) OwnOverlayOf(ctx context.Context, lives []ownrecords.Live, records []brokerstate.Record,
	unreadable []outboxsvc.Unreadable, readErr error) (ownrecords.Own, error) {
	broker := s.broker()
	var own ownrecords.Own
	var failed bool
	byTerminal := make(map[string]ownrecords.Live, len(lives))
	for _, l := range lives {
		byTerminal[l.TerminalID] = l
	}
	terminalOf := conversationTerminals(lives)

	if readErr != nil || len(unreadable) > 0 {
		// A row that cannot be decoded may be any session's task: the list
		// without it is not the list.
		failed = true
		own.Tasks = ownTasks(records, byTerminal)
	} else {
		own.Tasks = ownTasks(records, byTerminal)
	}
	if broker != nil {
		if waits, err := broker.Coordination.Waits(ctx); err != nil {
			failed = true
		} else {
			own.Waits = ownWaits(waits, terminalOf)
		}
	}
	if deliveries, err := s.ownDeliveries(ctx, lives); err != nil {
		failed = true
	} else {
		own.Deliveries = deliveries
	}
	if handoffs, err := broker.Coordination.Handoffs(ctx); err != nil {
		failed = true
	} else {
		own.Handoffs, own.HandoffLabels = ownHandoffs(handoffs, byTerminal)
	}
	assignments, err := broker.Coordination.RootAssignments(ctx)
	if err != nil {
		failed = true
	} else {
		own.RootAssignments = ownAssignments(assignments, byTerminal)
	}
	if boardTitles := s.snapshot().BoardTitles; boardTitles != nil {
		own.BoardTitles = boardTitles(ctx, lives, assignments)
	}
	if failed {
		return own, errOwnRecords
	}
	return own, nil
}

// conversationTerminals maps each conversation on screen to its terminal,
// when exactly one terminal holds it. This daemon's coordination plane names
// sessions by conversation (W5); the session list's rows are terminals, and a
// conversation two terminals claim names neither of them.
func conversationTerminals(lives []ownrecords.Live) map[string]string {
	count := map[string]int{}
	out := map[string]string{}
	for _, l := range lives {
		if l.ConversationID == "" {
			continue
		}
		count[l.ConversationID]++
		out[l.ConversationID] = l.TerminalID
	}
	for id, n := range count {
		if n != 1 {
			delete(out, id)
		}
	}
	return out
}

// ownTasks converts the broker's records.
//
// A record's child is tied to a live session by the evidence the broker
// itself acts on — the terminal it opened for the task (watch.go reads the
// child's presence by that id, DG-6) — narrowed by the assistant, and by the
// process having been running between the tab's opening and the task's end,
// so a pane id reused by a later process is not the task's child. Only then
// does the converted task carry that session's process facts.
//
// Closing a session reads three of the task's facts, and each is taken from
// the one record that owns it. A pending landing is not carried: the broker's
// own obligation list already carries it (D01), and a second copy here would
// count it twice. A finished task's result is its record's; one that ended
// without a result ended by the broker's verdict, which is its answer.
//
// No CompletionDelivery is carried either, and Broker.SessionTasks relies on
// it: a finished task told only by its root is not read for the list. Carry
// the notice here and SessionTasks must read such tasks too
// (TestTheSessionListIsTheOneTheWholeHistoryGave fails until it does).
func ownTasks(records []brokerstate.Record, byTerminal map[string]ownrecords.Live) []ownrecords.Task {
	out := make([]ownrecords.Task, 0, len(records))
	for _, r := range records {
		t := ownrecords.Task{
			ID:         r.ID,
			State:      string(r.State),
			Kind:       r.Kind,
			Title:      r.Title,
			Assistant:  r.Assistant,
			ProjectDir: r.ProjectDir,
			Created:    secondsOf(r.CreatedAt),
			Model:      stringPtr(r.Model),
			WorkItemID: stringPtr(r.WorkID),
			ScheduleID: stringPtr(r.ScheduleID),
			Permission: r.PermissionMode,
			SpawnedAt:  secondsPtrOf(r.SpawnedAt),
			BriefedAt:  secondsPtrOf(r.AcceptedAt),
			FinishedAt: secondsPtrOf(r.FinishedAt),

			ChildTerminal: stringPtr(r.ChildTerminalID),
			ChildBackend:  stringPtr(r.ChildBackend),
			ChildSession:  stringPtr(r.ChildConversationID),
		}
		if owner := r.AssistantOwner; owner != nil {
			t.BotDispatch = &ownrecords.BotDispatch{Key: owner.Fence.Key, Name: owner.BotName, Appearance: owner.BotAppearance}
		}
		if r.Result != nil && (r.AssistantReview == nil || r.AssistantReview.Pending == "") {
			close := r.Result.CloseDecision()
			t.ReportClose = &close
		}
		if r.Callback != nil {
			t.CallbackIntent = r.Callback.Intent
			if t.CallbackIntent == "" {
				t.CallbackIntent = dispatchsvc.CallbackIntentWait
			}
		}
		if r.State.Terminal() {
			at := r.FinishedAt
			if at.IsZero() {
				at = r.CreatedAt
			}
			t.ResultVerifiedAt = secondsPtrOf(at)
		}
		if r.Root != nil {
			t.RootSession = stringPtr(r.Root.SessionID)
			t.RootAssistant = stringPtr(r.Root.Assistant)
			t.RootLabel = stringPtr(r.Root.Label)
		}
		if r.ScheduleTitle != "" && t.RootLabel == nil {
			t.RootLabel = stringPtr(r.ScheduleTitle)
		}
		if l := r.Landing; l != nil {
			switch l.State {
			case model.LandingLanded, model.LandingIncorporated:
				// Proved against the target at the time (D17), which is what
				// the Swift app calls a broker-verified target landing.
				origin := "local_target_branch"
				if l.State == model.LandingIncorporated {
					origin = "other_task_landing"
				}
				t.Landing = &ownrecords.Landing{
					State: string(l.State), Commit: stringPtr(l.Commit), VerifiedCommit: stringPtr(l.Commit),
					VerifiedTargetCommit: stringPtr(l.TargetCommit), Target: stringPtr(l.Target),
					VerificationOrigin: &origin, LandedAt: secondsPtrOf(l.At),
				}
			case model.LandingAbandoned, model.LandingNothingToLand:
				t.Landing = &ownrecords.Landing{State: string(l.State), Target: stringPtr(l.Target),
					LandedAt: secondsPtrOf(l.At)}
			}
		}
		if live, ok := byTerminal[r.ChildTerminalID]; ok && r.ChildTerminalID != "" &&
			(r.ChildConversationID == live.ConversationID || (r.ChildConversationID == "" && !r.State.Terminal())) &&
			OwnChild(r, live) {
			tty, pid, conv := live.TTY, live.PID, live.ConversationID
			t.ChildTTY, t.ChildPID, t.ChildSession = &tty, &pid, &conv
			if !live.ProcessStart.IsZero() {
				start := secondsOf(live.ProcessStart)
				t.ChildProcStart = &start
			}
			t.TranscriptProven = true
		}
		out = append(out, t)
	}
	return out
}

// ownChild is whether the live session in a record's child terminal is that
// task's child: the same assistant, a fully read process, and a process that
// was started between the task's creation and its end.
//
// The lower bound is the creation, not SpawnedAt. SpawnedAt is stamped after
// the opener returns, and the assistant in a tmux session starts the moment
// the session exists: opening the iTerm2 tab that shows it took 19 seconds on
// 2026-10-07, so every child process looked older than its own tab and every
// finished child read as "status unknown". A process from before the task
// existed is still somebody else's.
func OwnChild(r brokerstate.Record, l ownrecords.Live) bool {
	if l.Assistant == "" || l.Assistant != r.Assistant || l.ConversationID == "" {
		return false
	}
	opened := r.CreatedAt
	if opened.IsZero() {
		opened = r.SpawnedAt
	}
	if strings.HasPrefix(l.TerminalID, "owned:acp:") {
		// Owned ACP terminal IDs are randomly generated per conversation and
		// never reused; a daemon restart may leave the saved row with PID 0 or
		// respawn its worker after the task finished.
		if l.PID == 0 {
			return true
		}
		if l.ProcessStart.IsZero() {
			return false
		}
		return !l.ProcessStart.Before(opened.Add(-ownrecords.StartTolerance))
	}
	if l.PID == 0 || l.ProcessStart.IsZero() {
		return false
	}
	if l.ProcessStart.Before(opened.Add(-ownrecords.StartTolerance)) {
		return false
	}
	if !r.FinishedAt.IsZero() && l.ProcessStart.After(r.FinishedAt.Add(ownrecords.StartTolerance)) {
		return false
	}
	return true
}

// ownWaits converts the open waits. Their sessions are conversations; each is
// named by its terminal when exactly one on screen holds it, and otherwise by
// the conversation, which no row's id can be mistaken for.
func ownWaits(waits []ledger.WaitRow, terminalOf map[string]string) []ownrecords.CoordinationWait {
	name := func(conversation string) string {
		if t, ok := terminalOf[conversation]; ok {
			return t
		}
		return conversation
	}
	out := make([]ownrecords.CoordinationWait, 0, len(waits))
	for _, w := range waits {
		cw := ownrecords.CoordinationWait{
			ID: w.ID, Repository: w.Repository, Paths: append([]string(nil), w.Paths...),
			OwnerSessionID: name(w.Owner), ReleaseCondition: w.ReleaseCondition,
			Created: secondsOf(w.CreatedAt),
		}
		for _, waiter := range w.Waiters {
			row := ownrecords.CoordinationWaiter{
				SessionID: name(waiter.Waiter), Reason: waiter.Reason, Created: secondsOf(waiter.CreatedAt),
				RequestDeliveredAt: secondsPtrOf(waiter.RequestDeliveredAt),
			}
			// A waiter who was told of the release, or who stopped waiting,
			// waits no longer; the projection reads both as released.
			if !waiter.Open() {
				done := waiter.ReleaseDeliveredAt
				if done.IsZero() {
					done = waiter.CancelledAt
				}
				row.ReleaseDeliveredAt = secondsPtrOf(done)
			}
			cw.Waiters = append(cw.Waiters, row)
		}
		out = append(out, cw)
	}
	return out
}

// deliveryIdentity is the part of the session.delivered event used for matching its receipt.
type deliveryIdentity struct {
	Close        session.ReportClose `json:"close"`
	Conversation string              `json:"conversation"`
	Assistant    string              `json:"assistant"`
	At           int64               `json:"at"`
	PID          int                 `json:"pid"`
	ProcessStart time.Time           `json:"process_start"`
}

// ownDeliveries reads each on-screen terminal's newest `session.delivered`.
//
// The broker recorded it only for a session it could bind — a live assistant
// with a conversation — and wrote down which. So a receipt speaks for the
// session now in that terminal when it is the same conversation of the same
// assistant: the evidence the broker itself required when it accepted it.
func (s *Service) ownDeliveries(ctx context.Context, lives []ownrecords.Live) ([]ownrecords.SessionDelivery, error) {
	terminals := make([]string, 0, len(lives))
	for _, l := range lives {
		terminals = append(terminals, l.TerminalID)
	}
	events, err := s.snapshot().Store.LatestEvents(ctx, eventSessionDelivered, terminals)
	if err != nil {
		return nil, err
	}
	out := []ownrecords.SessionDelivery{}
	for _, l := range lives {
		e, ok := events[l.TerminalID]
		if !ok {
			continue
		}
		var p struct {
			deliveryIdentity
			Summary string `json:"summary"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || p.Conversation == "" ||
			p.Conversation != l.ConversationID || p.Assistant != l.Assistant {
			continue
		}
		assistant, pid, conv := l.Assistant, l.PID, l.ConversationID
		start := secondsOf(l.ProcessStart)
		var close *session.ReportClose
		if !p.ProcessStart.IsZero() && int64(p.PID) == l.PID && p.ProcessStart.Equal(l.ProcessStart) ||
			p.ProcessStart.IsZero() && p.At > l.ProcessStart.Unix() && !l.ProcessStart.IsZero() {
			decision := session.EffectiveReportClose(p.Close)
			close = &decision
		}
		out = append(out, ownrecords.SessionDelivery{
			Identity: ownrecords.Identity{TerminalID: l.TerminalID, TTY: l.TTY, Assistant: &assistant,
				PID: &pid, ProcessStart: &start, ConversationID: &conv},
			Summary:     p.Summary,
			ReportedAt:  ownrecords.Seconds(p.At),
			ReportClose: close,
		})
	}
	return out, nil
}

// ownHandoffs converts the handoffs, and the label each names the session it
// opened with — by the terminal the broker opened for it.
func ownHandoffs(handoffs []brokerstate.Handoff, byTerminal map[string]ownrecords.Live) ([]ownrecords.Handoff, []ownrecords.HandoffLabel) {
	out := make([]ownrecords.Handoff, 0, len(handoffs))
	labels := []ownrecords.HandoffLabel{}
	for _, h := range handoffs {
		out = append(out, ownrecords.Handoff{ID: h.ID, State: h.State, FromSession: stringPtr(h.FromSession),
			Created: ownrecords.Seconds(h.CreatedAt)})
		if h.Opened != nil && h.Opened.TerminalID != "" && h.Title != "" {
			if identity := ownOpenedIdentity(h.Opened.TerminalID, h.Assistant, h.Opened.OpenedAt, h.DeliveredAt, byTerminal); identity != nil {
				labels = append(labels, ownrecords.HandoffLabel{HandoffID: h.ID, Label: h.Title, Identity: *identity})
			}
		}
	}
	return out, labels
}

// ownAssignments converts the Feature Roots that have a terminal: the one the
// broker opened for the executor.
func ownAssignments(assignments []model.RootAssignment, byTerminal map[string]ownrecords.Live) []ownrecords.RootAssignment {
	out := make([]ownrecords.RootAssignment, 0, len(assignments))
	for _, a := range assignments {
		ra := ownrecords.RootAssignment{ID: a.ID, Label: a.Label, AgentNamed: a.AgentNamed, State: a.State, ProjectDir: a.ProjectDir}
		if owner := a.BotOwner; owner != nil {
			ra.BotDispatch = &ownrecords.BotDispatch{Key: owner.Fence.Key, Name: owner.BotName, Appearance: owner.BotAppearance}
		}
		if a.Executor != nil && a.Executor.TerminalID != "" {
			ra.Identity = ownOpenedIdentity(a.Executor.TerminalID, a.Assistant, a.Executor.OpenedAt, a.BriefedAt, byTerminal)
		}
		out = append(out, ra)
	}
	return out
}

// ownOpenedIdentity restricts a launch label to a process that already existed
// when its briefing was delivered. In particular, Linux tmux restarts reuse %0;
// a terminal id alone cannot carry a previous server's assignment forward.
// Existing launch records have no process identity, so use their closed launch
// interval with the same clock tolerance as ownChild. Missing evidence keeps
// the conversation's own title rather than lending it an unrelated task name.
func ownOpenedIdentity(terminal, assistant string, opened, briefed int64, byTerminal map[string]ownrecords.Live) *ownrecords.RootAssignmentIdentity {
	live, ok := byTerminal[terminal]
	if !ok || opened <= 0 || briefed < opened || live.Assistant != assistant || assistant == "" {
		return nil
	}
	if strings.HasPrefix(terminal, "owned:acp:") {
		// Owned ACP terminal IDs carry 128 bits of randomness per conversation
		// and are never reused like tmux pane IDs. After a daemon restart, a
		// saved row may rest with PID 0 or respawn with a newer process start.
		if live.PID == 0 {
			if live.ConversationID == "" {
				return nil
			}
			return &ownrecords.RootAssignmentIdentity{TerminalID: terminal, Assistant: assistant,
				ConversationID: stringPtr(live.ConversationID)}
		}
		if live.ProcessStart.IsZero() || live.ProcessStart.Before(time.Unix(opened, 0).Add(-ownrecords.StartTolerance)) {
			return nil
		}
		start := secondsOf(live.ProcessStart)
		return &ownrecords.RootAssignmentIdentity{TerminalID: terminal, Assistant: assistant,
			PID: &live.PID, ProcessStart: &start, ConversationID: stringPtr(live.ConversationID)}
	}
	if live.PID == 0 || live.ProcessStart.IsZero() {
		return nil
	}
	if live.ProcessStart.Before(time.Unix(opened, 0).Add(-ownrecords.StartTolerance)) ||
		live.ProcessStart.After(time.Unix(briefed, 0).Add(ownrecords.StartTolerance)) {
		return nil
	}
	start := secondsOf(live.ProcessStart)
	return &ownrecords.RootAssignmentIdentity{TerminalID: terminal, Assistant: assistant,
		PID: &live.PID, ProcessStart: &start, ConversationID: stringPtr(live.ConversationID)}
}

// ownTaskLinks puts a task this daemon dispatched where the console looks for
// a task's place: the tab it opened (`child`, the chip and the header) and the
// session that asked for it (`root`, the indent under it). The root's tab is
// found as the Swift app finds one — the one session on screen holding the
// root's conversation — and a scheduled run's root is its schedule's title,
// as the Swift app labels one. Without these a child this daemon dispatched
// stood alone in the list as soon as the Swift store was not there to place it
// (cutover B1).
func ownTaskLinks(row *contract.TaskRow, t brokerstate.Record, screen []ownrecords.OnScreen) {
	if t.ChildTerminalID != "" || t.ChildBackend != "" {
		row.Child = &contract.TaskChild{TerminalID: t.ChildTerminalID, Backend: t.ChildBackend}
		if t.KeepsChildRecord() && t.ChildConversationID != "" {
			row.Child.SessionID = t.ChildConversationID
			for _, shown := range screen {
				if shown.TerminalID == t.ChildTerminalID && shown.ConversationID != "" &&
					(shown.ConversationID != t.ChildConversationID || shown.Assistant != t.Assistant) {
					row.Child.TerminalID = ""
					break
				}
			}
		}
	}
	switch {
	case t.Root != nil:
		row.Root = &contract.TaskRoot{SessionID: t.Root.SessionID, Assistant: t.Root.Assistant, Label: t.Root.Label,
			TerminalID: ownrecords.ScreenTerminal(screen, t.Root.Assistant, t.Root.SessionID)}
	case t.ScheduleTitle != "":
		row.Root = &contract.TaskRoot{Label: t.ScheduleTitle}
	}
	if !t.SpawnedAt.IsZero() {
		row.SpawnedAt = t.SpawnedAt.Unix()
	}
	if !t.AcceptedAt.IsZero() {
		row.BriefedAt = t.AcceptedAt.Unix()
	}
	row.Model, row.WorkItemID, row.Permission = t.Model, t.WorkID, t.PermissionMode
	if t.Worktree != nil || t.Isolation == brokerstate.IsolationWorktree {
		row.Isolation = brokerstate.IsolationWorktree
	}
}

// LifecycleEvidence is the task records the Projects page's worktree
// lifecycle reads: this daemon's own. It is authoritative only when they were
// read whole — no stored task undecodable — because a worktree whose owner
// could be in the part not read must not be offered for removal (DG-7).
//
// The retired Swift app's task records are no longer read (docs/cutover.md
// §7). That does not make its worktrees removable: a checkout under its
// managed root has no record here, so the lifecycle names its owner unknown
// (`managed_path_without_task_record`). Unknown never authorises an automatic
// removal; a person's explicit Delete still removes the checkout.
func (s *Service) LifecycleEvidence() projects.TaskEvidence {
	out := projects.TaskEvidence{Authoritative: true}
	records, unreadable, err := s.broker().Ledger.Records(context.Background())
	if err != nil || len(unreadable) > 0 {
		out.Authoritative = false
	}
	for _, r := range records {
		row := projects.Task{ID: r.ID, State: string(r.State), Title: r.Title,
			ChildTerminal: r.ChildTerminalID}
		if r.Root != nil {
			row.RootLabel, row.RootSession = r.Root.Label, r.Root.SessionID
		}
		row.Created = timePtr(r.CreatedAt)
		row.BriefedAt, row.SpawnedAt, row.FinishedAt = timePtr(r.AcceptedAt), timePtr(r.SpawnedAt), timePtr(r.FinishedAt)
		if r.Result != nil {
			row.Status = r.Result.Summary
		}
		if r.Landing != nil {
			row.Landing = &projects.TaskLanding{State: string(r.Landing.State), Target: r.Landing.Target,
				Commit: r.Landing.Commit}
		}
		if r.Worktree != nil {
			row.Worktree = &projects.TaskWorktree{Path: r.Worktree.Path, Branch: r.Worktree.Branch,
				Base: r.Worktree.Base}
		}
		out.Tasks = append(out.Tasks, row)
	}
	return out
}

// TaskProjectDirs is every directory this daemon dispatched a task for: the
// places the lifecycle looks for worktrees.
func (s *Service) TaskProjectDirs() []string {
	dirs := []string{}
	if s.broker() != nil {
		if records, _, err := s.broker().Ledger.Records(context.Background()); err == nil {
			for _, r := range records {
				dirs = append(dirs, r.ProjectDir)
			}
		}
	}
	return dirs
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
