package workv2

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/session"
)

const (
	workAutoCloseIdleLimit      = 2 * time.Minute
	workAutoCloseSweepLimit     = time.Minute
	workAutoCloseAttemptLimit   = 1
	workAutoCloseViewerLimit    = 256
	workAutoCloseViewLeaseLimit = 2 * time.Minute
)

type workAutoClose struct {
	// Only the sweep goroutine uses cursor. Transports share the bounded lease book.
	cursor         string
	reminderCursor string
	rootIdleSince  map[string]time.Time
	childIdleSince map[string]time.Time
	reviewSettled  func(context.Context, pa.WorkLink, bool) bool
	wake           sync.Once
	changedCh      chan struct{}
	mu             sync.Mutex
	viewers        map[string]time.Time
	overflowUntil  time.Time
}

func (w *workAutoClose) changes() chan struct{} {
	w.wake.Do(func() { w.changedCh = make(chan struct{}, 1) })
	return w.changedCh
}

func (w *workAutoClose) changed() {
	select {
	case w.changes() <- struct{}{}:
	default:
	}
}

func (w *workAutoClose) view(id string, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.viewers == nil {
		w.viewers = make(map[string]time.Time)
	}
	until := now.Add(workAutoCloseViewLeaseLimit)
	if _, ok := w.viewers[id]; !ok && len(w.viewers) >= workAutoCloseViewerLimit {
		for id, expires := range w.viewers {
			if !expires.After(now) {
				delete(w.viewers, id)
			}
		}
		if len(w.viewers) >= workAutoCloseViewerLimit {
			w.overflowUntil = until
			return
		}
	}
	w.viewers[id] = until
}

func (w *workAutoClose) viewer(id string, now time.Time) (watching, overflow bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.viewers[id].After(now), w.overflowUntil.After(now)
}

func (w *workAutoClose) viewerRefusal(ctx context.Context, close daemonports.WorkCloseRuntime, row session.Session, now, reportAt time.Time) string {
	watching, overflow := w.viewer(row.ID, now)
	if watching {
		return "console_viewer_present"
	}
	code := close.ExternalViewerRefusal(ctx, row, workAutoCloseViewLeaseLimit)
	if code == "" && overflow {
		code = "console_viewer_unknown"
	}
	// The sweep has already attempted a target-specific probe. Give unknown
	// presence another lease window past the ordinary post-delivery grace.
	if daemonports.CloseViewerUnknown(code) && !reportAt.IsZero() &&
		!now.Before(reportAt.Add(workAutoCloseIdleLimit).Add(workAutoCloseViewLeaseLimit)) {
		return ""
	}
	return code
}

func (w *workAutoClose) viewerReading() capacity.Reading {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	var live int64
	for _, until := range w.viewers {
		if until.After(now) {
			live++
		}
	}
	return capacity.Reading{Known: true, Used: live, Note: "live transcript and screen view leases"}
}

type workAutoCloseCandidate struct {
	id, terminal, conversation string
	root                       bool
	review                     bool
	explicit                   bool
	ready                      time.Time
	reportID                   string
	link                       pa.WorkLink
}

// RunWorkAutoClose runs the periodic and event-driven close sweeps.
func (s *automaticClose) RunWorkAutoClose(ctx context.Context, tick time.Duration) {
	// Let transcript readers renew their leases after a daemon restart.
	start := time.NewTimer(workAutoCloseViewLeaseLimit)
	defer start.Stop()
	select {
	case <-ctx.Done():
		return
	case <-start.C:
	}
	beat := time.NewTicker(tick)
	defer beat.Stop()
	fallback := time.NewTicker(workAutoCloseSweepLimit)
	defer fallback.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-fallback.C:
			s.SweepAutoClose(ctx, time.Now(), true)
		case <-beat.C:
			select {
			case <-s.workClose.changes():
				s.SweepAutoClose(ctx, time.Now(), false)
			default:
			}
		}
	}
}

// Only live candidates enter the rotation. Preliminary checks do no Git I/O.
// SweepAutoClose rechecks the next eligible completed Session.
func (s *automaticClose) SweepAutoClose(ctx context.Context, now time.Time, fallback bool) {
	read, cancel := context.WithTimeout(ctx, daemonports.CloseBudget)
	defer cancel()
	rows := s.ports.Reading(read).Sessions
	if fallback {
		s.SweepRootReminders(read, rows, now)
		s.SweepChildReminders(read, rows, now)
	}
	live := make(map[string]session.Session, len(rows))
	for _, row := range rows {
		if row.State == session.StateIdle && row.ConversationID != "" {
			live[row.ID] = row
		}
	}
	if len(live) == 0 {
		return
	}
	candidates, err := s.workAutoCloseCandidates(read, live)
	if err != nil {
		log.Printf("session auto-close: candidate inventory unavailable: %v", err)
		return
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].id < candidates[j].id })
	first := sort.Search(len(candidates), func(i int) bool { return candidates[i].id > s.workClose.cursor })
	attempts := 0
	for i := range candidates {
		c := candidates[(first+i)%len(candidates)]
		row := live[c.terminal]
		if !c.explicit && (now.Sub(c.ready) < workAutoCloseIdleLimit ||
			(row.Activity.Known() && now.Sub(row.Activity.At) < workAutoCloseIdleLimit)) {
			continue
		}
		s.workClose.cursor = c.id
		if c.review {
			s.settleWorkAutoCloseReview(read, c, now)
		} else {
			s.tryWorkAutoClose(read, c, now)
		}
		attempts++
		if attempts == workAutoCloseAttemptLimit || read.Err() != nil {
			break
		}
	}
}

func (s *automaticClose) workAutoCloseCandidates(ctx context.Context, live map[string]session.Session) ([]workAutoCloseCandidate, error) {
	tasks, bad, err := s.ports.Broker.Ledger.Records(ctx)
	if err != nil {
		return nil, err
	}
	if len(bad) != 0 {
		return nil, errors.New("unreadable task records")
	}
	roots, err := s.ports.Broker.Coordination.RootAssignments(ctx)
	if err != nil {
		return nil, err
	}
	var out []workAutoCloseCandidate
	for _, task := range tasks {
		row, ok := live[task.ChildTerminalID]
		if !ok || row.ConversationID != task.ChildConversationID {
			continue
		}
		c := workAutoCloseCandidate{id: task.ID, terminal: row.ID, conversation: row.ConversationID}
		switch {
		case orchestrator.WorkAutoCloseChildReady(task):
			c.explicit = task.ChildCloseScheduled()
			c.ready = task.WorkCloseReportAt()
			if !c.explicit && task.Landing.State != model.LandingNothingToLand && task.Landing.At.After(c.ready) {
				c.ready = task.Landing.At
			}
		case orchestrator.WorkAutoCloseReviewReady(task):
			c.review, c.ready = true, task.AssistantReview.ReportedAt
		default:
			continue
		}
		c.link = orchestrator.AssistantWorkSnapshotOf(task).Link
		c.reportID = task.WorkCloseReportAt().UTC().Format(time.RFC3339Nano)
		out = append(out, c)
	}
	subjects := make([]string, 0, len(roots))
	for _, a := range roots {
		if a.BotOwner != nil && a.Executor != nil && a.Closure == nil && rootCloseEnabled(a) {
			if _, ok := live[a.Executor.TerminalID]; ok {
				subjects = append(subjects, a.Executor.TerminalID)
			}
		}
	}
	reports, err := s.ports.Store.LatestEvents(ctx, daemonports.EventSessionDelivered, subjects)
	if err != nil {
		return nil, err
	}
	for _, a := range roots {
		if a.BotOwner == nil || a.Executor == nil || a.Closure != nil || !rootCloseEnabled(a) {
			continue
		}
		row, ok := live[a.Executor.TerminalID]
		if !ok {
			continue
		}
		report := reports[row.ID]
		var delivery daemonports.WorkRootCloseIdentity
		if json.Unmarshal(report.Payload, &delivery) != nil || delivery.Conversation != row.ConversationID {
			continue
		}
		key := delivery.CloseKey(report.Seq)
		explicit := a.BotOwner.CloseRequestedFor == key
		legacy := explicit && delivery.ID == "" && delivery.Close.Unstated
		if (!legacy && !session.ReportCloseAllowsCheck(delivery.Close)) || (!explicit && a.BotOwner.AutoClose != nil && !*a.BotOwner.AutoClose) {
			continue
		}
		link := botsvc.RootDeliveryLink(botsvc.AssistantRootLink(a), delivery.ID, delivery.Close)
		out = append(out, workAutoCloseCandidate{id: a.ID, terminal: row.ID, conversation: row.ConversationID,
			root: true, explicit: explicit, ready: report.At, reportID: key, link: link})
	}
	return out, nil
}

func rootCloseEnabled(a model.RootAssignment) bool {
	return a.BotOwner.AutoClose == nil || *a.BotOwner.AutoClose ||
		a.BotOwner.CloseRequestedFor != ""
}

func (w *workAutoClose) reviewed(ctx context.Context, link pa.WorkLink, requested bool) bool {
	return w.reviewSettled != nil && w.reviewSettled(ctx, link, requested)
}

func (s *automaticClose) settleWorkAutoCloseReview(ctx context.Context, c workAutoCloseCandidate, now time.Time) {
	r, _, err := s.ports.Broker.Ledger.Record(ctx, c.id)
	code := "work_review_changed"
	if err == nil && r.ChildTerminalID == c.terminal && r.ChildConversationID == c.conversation &&
		orchestrator.WorkAutoCloseReviewReady(r) {
		link := orchestrator.AssistantWorkSnapshotOf(r).Link
		code = "work_review_pending"
		if s.workClose.reviewed(ctx, link, r.AssistantOwner.ContinueOnCompletion) {
			code = s.ports.Broker.Actions.SettleIntegratedWorkReview(ctx, r)
		}
	}
	if code != "" {
		if code == "work_review_pending" {
			// The dispatcher's review turn is still in progress; wait for it
			// to settle rather than posting an "Automatic close blocked" notice.
			return
		}
		s.workAutoCloseRefused(ctx, c, code)
		return
	}
	s.ports.Close.RecordCloseEvent(context.WithoutCancel(ctx), "session.auto_close_review_settled", c.terminal, map[string]any{
		"work_id": c.id, "conversation": c.conversation, "reason": "review_and_integration_finished",
	})
	if settled, _, rerr := s.ports.Broker.Ledger.Record(ctx, c.id); rerr == nil && orchestrator.WorkAutoCloseChildReady(settled) {
		if settled.Landing.State == model.LandingNothingToLand || now.Sub(settled.Landing.At) >= workAutoCloseIdleLimit {
			next := c
			next.review = false
			next.link = orchestrator.AssistantWorkSnapshotOf(settled).Link
			s.tryWorkAutoClose(ctx, next, now)
		}
	}
}

const workAutoCloseActor = "daemon:work-auto-close"

func (s *automaticClose) tryWorkAutoClose(ctx context.Context, c workAutoCloseCandidate, now time.Time) {
	payload := map[string]any{"work_id": c.id, "conversation": c.conversation}
	record := func(kind, code string) {
		if kind == "session.auto_close_refused" {
			s.workAutoCloseRefused(ctx, c, code)
			return
		}
		payload["reason"] = code
		s.ports.Close.RecordCloseEvent(context.WithoutCancel(ctx), kind, c.terminal, payload)
	}
	audit, refusal := s.ports.Close.AuditClose(ctx, workAutoCloseActor, c.terminal)
	if refusal != "" {
		record("session.auto_close_refused", refusal)
		return
	}
	if code := c.refusal(audit); code != "" {
		record("session.auto_close_refused", code)
		return
	}
	s.refreshWorkViewer(ctx, audit.Target)
	guarded := app.WithOperationCheck(ctx, func() error {
		next, refusal := s.ports.Close.AuditClose(ctx, workAutoCloseActor, c.terminal)
		switch {
		case refusal != "":
			return app.Refusal{Code: refusal}
		case next.Version != audit.Version:
			return app.Refusal{Code: "close_not_proven"}
		}
		if code := c.refusal(next); code != "" {
			return app.Refusal{Code: code}
		}
		if code := s.workClose.viewerRefusal(ctx, s.ports.Close, next.Target, now, c.ready); code != "" {
			return app.Refusal{Code: code}
		}
		if code := s.workAutoCloseProof(ctx, c, next.Target, now); code != "" {
			return app.Refusal{Code: code}
		}
		if code := s.workClose.viewerRefusal(ctx, s.ports.Close, next.Target, now, c.ready); code != "" {
			return app.Refusal{Code: code}
		}
		payload["pid"] = next.Target.PID
		payload["process_started_at"] = next.Target.ExpectedStart
		record("session.auto_close_started", "guarded")
		return ctx.Err()
	})
	closed, err := s.ports.Close.CloseAudited(guarded, workAutoCloseActor, audit.Target)
	if err != nil {
		code := "close_failed"
		var refusal app.Refusal
		if errors.As(err, &refusal) {
			code = string(refusal.Code)
		}
		record("session.auto_close_refused", code)
		return
	}
	method := "automatic"
	if c.explicit {
		method = "scheduled"
		if !c.root {
			if err := s.ports.Broker.Actions.ClearBotChildClose(context.WithoutCancel(ctx), c.id, c.ready); err != nil {
				log.Printf("session auto-close: queued child receipt unavailable: %v", err)
			}
			if rec, _, err := s.ports.Broker.Ledger.Record(context.WithoutCancel(ctx), c.id); err == nil {
				s.ports.Broker.Actions.RemoveClosedBotChildWorktree(context.WithoutCancel(ctx), rec)
			}
		}
	}
	if err := s.ports.Close.RecordAuditedRootClosure(ctx, audit, closed, method); err != nil {
		record("session.root_close_receipt_failed", "close_receipt_failed")
	}
	record("session.auto_closed", "landed_and_safe")
	recordWorkAutoCloseNotice(ctx, s.ports.Broker.Ledger, c, "")
}

func (c workAutoCloseCandidate) refusal(audit daemonports.WorkCloseAudit) string {
	switch {
	case audit.Target.ConversationID != c.conversation || (c.root && audit.RootAssignment != c.id):
		return "work_session_replaced"
	case audit.State != string(contract.CloseabilityStateSafe):
		for _, reason := range audit.Reasons {
			if reason.Code != "" {
				return string(reason.Code)
			}
		}
		return audit.State
	case audit.Target.State != session.StateIdle || !daemonports.ExecutionPinned(audit.Target):
		return "work_execution_not_idle_or_unknown"
	default:
		return ""
	}
}

func (s *automaticClose) workAutoCloseProof(ctx context.Context, c workAutoCloseCandidate, row session.Session, now time.Time) string {
	acceptance, err := s.ports.Store.Work.Items.WorkV2PendingAcceptanceForSessions(ctx, []string{c.conversation})
	if err != nil {
		return "work_acceptance_unknown"
	}
	if _, pending := acceptance[c.conversation]; pending {
		return "work_acceptance_pending"
	}
	runs, err := s.ports.Store.LatestEvents(ctx, app.EventRunLatest, []string{c.conversation})
	if err != nil {
		return "work_activity_unreadable"
	}
	run := runs[c.conversation]
	if !c.root {
		r, _, err := s.ports.Broker.Ledger.Record(ctx, c.id)
		if err != nil || r.ChildTerminalID != row.ID || r.ChildConversationID != c.conversation ||
			!orchestrator.WorkAutoCloseChildReady(r) || (c.explicit && !r.ChildCloseScheduled()) {
			return "work_task_changed"
		}
		reported := r.WorkCloseReportAt()
		if reported.UTC().Format(time.RFC3339Nano) != c.reportID ||
			!c.explicit && (now.Sub(reported) < workAutoCloseIdleLimit ||
				r.Landing.State != model.LandingNothingToLand && now.Sub(r.Landing.At) < workAutoCloseIdleLimit) {
			return "work_report_changed_or_in_grace"
		}
		if !c.explicit && r.AssistantReview == nil && !s.workClose.reviewed(ctx, orchestrator.AssistantWorkSnapshotOf(r).Link, r.AssistantOwner.ContinueOnCompletion) {
			return "work_review_pending"
		}
		return s.ChildCloseProof(ctx, r, row, run)
	}
	a, err := s.ports.Broker.Coordination.RootAssignmentByID(ctx, c.id)
	if err != nil || a.BotOwner == nil || a.Executor == nil || a.Executor.TerminalID != row.ID ||
		a.Closure != nil || !rootCloseEnabled(a) ||
		(c.explicit && a.BotOwner.CloseRequestedFor != c.reportID) {
		return "work_assignment_changed"
	}
	delivery, reportAt, code := s.RootCloseReport(ctx, a, row, run.Seq, c.explicit)
	if code != "" {
		return code
	}
	if delivery.CloseKey(delivery.Seq) != c.reportID || (!c.explicit && now.Sub(reportAt) < workAutoCloseIdleLimit) {
		return "work_report_changed_or_in_grace"
	}
	if !c.explicit && !s.workClose.reviewed(ctx, botsvc.AssistantRootLink(a), false) {
		return "work_report_dispatcher_pending"
	}
	return s.ports.Broker.Actions.ProveWorkAutoCloseRoot(ctx, a, row, delivery.Commit, delivery.Checkout, delivery.Evidence)
}

// ChildCloseProof checks a child delivery against its current execution and latest run.
func (s *automaticClose) ChildCloseProof(ctx context.Context, r brokerstate.Record, row session.Session, run ledger.Event) string {
	reported := r.WorkCloseReportAt()
	if reported.IsZero() || row.ExpectedStart.After(reported) || string(row.Backend) != r.ChildBackend ||
		string(row.Assistant) != r.Assistant {
		return "work_report_execution_unknown"
	}
	if r.ReportedInputRevision != r.WorkInputRevision || run.Seq != 0 && !run.At.Before(reported.Truncate(time.Second)) {
		return "work_report_superseded"
	}
	return s.ports.Broker.Actions.ProveWorkAutoCloseChild(ctx, r)
}

// RootCloseReport resolves the report that still belongs to a Root assignment.
func (s *automaticClose) RootCloseReport(ctx context.Context, a model.RootAssignment, row session.Session, runSeq int64, allowLegacyIdle bool) (daemonports.WorkRootCloseReport, time.Time, string) {
	reports, err := s.ports.Store.LatestEvents(ctx, daemonports.EventSessionDelivered, []string{row.ID})
	if err != nil {
		return daemonports.WorkRootCloseReport{}, time.Time{}, "work_report_unreadable"
	}
	report := reports[row.ID]
	if report.Seq == 0 {
		return daemonports.WorkRootCloseReport{}, time.Time{}, "work_report_missing_or_superseded"
	}
	var delivery daemonports.WorkRootCloseReport
	if json.Unmarshal(report.Payload, &delivery) != nil || !delivery.MatchesExecution(row, a.BriefedAt) {
		return daemonports.WorkRootCloseReport{}, time.Time{}, "work_report_execution_unknown"
	}
	// Once a follow-up is idle, the same execution can reuse its delivery.
	// The caller must still prove that the live checkout is clean and landed.
	followedUp := delivery.WorkInputRevision < a.BotOwner.WorkInputRevision
	if delivery.WorkInputRevision > a.BotOwner.WorkInputRevision || runSeq > report.Seq {
		return daemonports.WorkRootCloseReport{}, time.Time{}, "work_report_missing_or_superseded"
	}
	legacy := allowLegacyIdle && delivery.ID == "" && delivery.Close.Unstated
	if !legacy && (delivery.ID == "" || !session.ReportCloseAllowsCheck(delivery.Close)) {
		return daemonports.WorkRootCloseReport{}, time.Time{}, "work_report_keep"
	}
	if a.BotOwner.DeliveredAt < delivery.At || a.BotOwner.DeliveryID != delivery.ID {
		return daemonports.WorkRootCloseReport{}, time.Time{}, "work_report_dispatcher_pending"
	}
	delivery.Seq = report.Seq
	if followedUp {
		inputs, err := s.ports.Store.LatestEvents(ctx, "root_assignment.work_input", []string{a.ID})
		input := inputs[a.ID]
		if err != nil || input.Seq <= report.Seq {
			return daemonports.WorkRootCloseReport{}, time.Time{}, "work_activity_unreadable"
		}
		if row.State != session.StateIdle || s.ports.Broker.Ledger.Now().Sub(input.At) < workAutoCloseIdleLimit &&
			(!row.Activity.Known() || !row.Activity.At.After(input.At)) {
			return delivery, report.At, "work_follow_up_pending"
		}
	}
	return delivery, report.At, ""
}

func (s *automaticClose) workAutoCloseRefused(ctx context.Context, c workAutoCloseCandidate, code string) {
	outcome, cancel := context.WithTimeout(context.WithoutCancel(ctx), daemonports.CloseBudget)
	defer cancel()
	if c.explicit {
		switch code {
		case "work_report_superseded", "work_report_missing_or_superseded", "work_session_replaced":
			var err error
			if c.root {
				err = botsvc.ChangeRootCloseRequest(outcome, s.ports.Broker.Ledger.RootSweepJournal(), s.ports.Broker.Ledger.Now, c.id, c.reportID, nil)
			} else {
				err = s.ports.Broker.Actions.ClearBotChildClose(outcome, c.id, c.ready)
			}
			if err != nil {
				log.Printf("session auto-close: superseded request could not be cleared: %v", err)
			}
		}
	}
	recordWorkAutoCloseNotice(outcome, s.ports.Broker.Ledger, c, code)
}

func recordWorkAutoCloseNotice(ctx context.Context, journal daemonports.WorkLedger, c workAutoCloseCandidate, code string) {
	outcome, cancel := context.WithTimeout(context.WithoutCancel(ctx), daemonports.CloseBudget)
	defer cancel()
	if err := botsvc.RecordWorkCloseBlocked(outcome, journal.RootSweepJournal(), journal.Now, c.terminal, c.conversation, c.reportID, code, c.link); err != nil {
		log.Printf("session auto-close: observation receipt unavailable: %v", err)
	}
}
