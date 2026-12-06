package http

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sort"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/capacity"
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

func (w *workAutoClose) viewed(id string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.overflowUntil.After(now) || w.viewers[id].After(now)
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

func (s *Server) runWorkAutoClose(ctx context.Context, tick time.Duration) {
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
			s.workAutoClosePass(ctx, time.Now(), true)
		case <-beat.C:
			select {
			case <-s.workClose.changes():
				s.workAutoClosePass(ctx, time.Now(), false)
			default:
			}
		}
	}
}

// Only live candidates enter the rotation. Preliminary checks do no Git I/O.
func (s *Server) workAutoClosePass(ctx context.Context, now time.Time, fallback bool) {
	read, cancel := context.WithTimeout(ctx, closeBudget)
	defer cancel()
	rows := s.reading(read).Sessions
	if fallback {
		s.rootReminderPass(read, rows, now)
		s.childReminderPass(read, rows, now)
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
			(fallback && (!row.Activity.Known() || now.Sub(row.Activity.At) < workAutoCloseIdleLimit))) {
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

func (s *Server) workAutoCloseCandidates(ctx context.Context, live map[string]session.Session) ([]workAutoCloseCandidate, error) {
	tasks, bad, err := s.broker.Records(ctx)
	if err != nil {
		return nil, err
	}
	if len(bad) != 0 {
		return nil, errors.New("unreadable task records")
	}
	roots, err := s.broker.RootAssignments(ctx)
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
			if !c.explicit && task.Landing.State != orchestrator.LandingNothingToLand && task.Landing.At.After(c.ready) {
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
	reports, err := s.store.LatestEvents(ctx, eventSessionDelivered, subjects)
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
		var delivery workRootCloseIdentity
		if json.Unmarshal(report.Payload, &delivery) != nil || delivery.Conversation != row.ConversationID ||
			!session.ReportCloseAllowsCheck(delivery.Close) {
			continue
		}
		link := orchestrator.RootDeliveryLink(orchestrator.AssistantRootLink(a), delivery.ID, delivery.Close)
		explicit := a.BotOwner.CloseRequestedFor != "" && a.BotOwner.CloseRequestedFor == delivery.ID
		if !explicit && a.BotOwner.AutoClose != nil && !*a.BotOwner.AutoClose {
			continue
		}
		out = append(out, workAutoCloseCandidate{id: a.ID, terminal: row.ID, conversation: row.ConversationID,
			root: true, explicit: explicit, ready: report.At, reportID: delivery.ID, link: link})
	}
	return out, nil
}

func rootCloseEnabled(a orchestrator.RootAssignment) bool {
	return a.BotOwner.AutoClose == nil || *a.BotOwner.AutoClose ||
		(a.BotOwner.CloseRequestedFor != "" && a.BotOwner.CloseRequestedFor == a.BotOwner.DeliveryID)
}

func (w *workAutoClose) reviewed(ctx context.Context, link pa.WorkLink, requested bool) bool {
	return w.reviewSettled != nil && w.reviewSettled(ctx, link, requested)
}

func (s *Server) workReviewSettled(ctx context.Context, link pa.WorkLink, requested bool) bool {
	p := &s.projectAssistants
	p.mu.RLock()
	h := p.host
	p.mu.RUnlock()
	return h != nil && h.WorkReviewSettled(ctx, link, requested)
}

func (s *Server) settleWorkAutoCloseReview(ctx context.Context, c workAutoCloseCandidate, now time.Time) {
	r, _, err := s.broker.Record(ctx, c.id)
	code := "work_review_changed"
	if err == nil && r.ChildTerminalID == c.terminal && r.ChildConversationID == c.conversation &&
		orchestrator.WorkAutoCloseReviewReady(r) {
		link := orchestrator.AssistantWorkSnapshotOf(r).Link
		code = "work_review_pending"
		if s.workClose.reviewed(ctx, link, r.AssistantOwner.ContinueOnCompletion) {
			code = s.broker.SettleIntegratedWorkReview(ctx, r)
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
	s.recordCloseEvent(context.WithoutCancel(ctx), "session.auto_close_review_settled", c.terminal, map[string]any{
		"work_id": c.id, "conversation": c.conversation, "reason": "review_and_integration_finished",
	})
	if settled, _, rerr := s.broker.Record(ctx, c.id); rerr == nil && orchestrator.WorkAutoCloseChildReady(settled) {
		if settled.Landing.State == orchestrator.LandingNothingToLand || now.Sub(settled.Landing.At) >= workAutoCloseIdleLimit {
			next := c
			next.review = false
			next.link = orchestrator.AssistantWorkSnapshotOf(settled).Link
			s.tryWorkAutoClose(ctx, next, now)
		}
	}
}

const workAutoCloseActor = "daemon:work-auto-close"

func (s *Server) tryWorkAutoClose(ctx context.Context, c workAutoCloseCandidate, now time.Time) {
	payload := map[string]any{"work_id": c.id, "conversation": c.conversation}
	record := func(kind, code string) {
		if kind == "session.auto_close_refused" {
			s.workAutoCloseRefused(ctx, c, code)
			return
		}
		payload["reason"] = code
		s.recordCloseEvent(context.WithoutCancel(ctx), kind, c.terminal, payload)
	}
	audit, refusal := s.agentAuditClose(ctx, workAutoCloseActor, c.terminal)
	if refusal != nil {
		record("session.auto_close_refused", refusal.code)
		return
	}
	if code := c.refusal(audit); code != "" {
		record("session.auto_close_refused", code)
		return
	}
	s.refreshWorkAutoCloseViewer(ctx, audit.Target)
	guarded := app.WithOperationCheck(ctx, func() error {
		next, refusal := s.agentAuditClose(ctx, workAutoCloseActor, c.terminal)
		switch {
		case refusal != nil:
			return app.Refusal{Code: refusal.code}
		case next.Version != audit.Version:
			return app.Refusal{Code: "close_not_proven"}
		}
		if code := c.refusal(next); code != "" {
			return app.Refusal{Code: code}
		}
		if code := s.workAutoCloseViewer(ctx, next.Target); code != "" {
			return app.Refusal{Code: code}
		}
		if code := s.workAutoCloseProof(ctx, c, next.Target, now); code != "" {
			return app.Refusal{Code: code}
		}
		if code := s.workAutoCloseViewer(ctx, next.Target); code != "" {
			return app.Refusal{Code: code}
		}
		payload["pid"] = next.Target.PID
		payload["process_started_at"] = next.Target.ExpectedStart
		record("session.auto_close_started", "guarded")
		return ctx.Err()
	})
	closed, err := s.closeActionsAs(workAutoCloseActor).CloseAudited(guarded, audit.Target)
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
			if err := s.broker.ClearBotChildClose(context.WithoutCancel(ctx), c.id, c.ready); err != nil {
				log.Printf("session auto-close: queued child receipt unavailable: %v", err)
			}
		}
	}
	if err := s.recordAuditedRootClosure(ctx, audit, closed, method); err != nil {
		record("session.root_close_receipt_failed", "close_receipt_failed")
	}
	record("session.auto_closed", "landed_and_safe")
}

func (c workAutoCloseCandidate) refusal(audit agentCloseAudit) string {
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
	case audit.Target.State != session.StateIdle || !executionPinned(audit.Target):
		return "work_execution_not_idle_or_unknown"
	default:
		return ""
	}
}

func (s *Server) refreshWorkAutoCloseViewer(ctx context.Context, row session.Session) {
	if line, ok := cloudLines.Load(s.cfg.Dir); ok {
		if probe, ok := line.(interface {
			ProbeSessionViewer(context.Context, string, time.Duration)
		}); ok {
			probe.ProbeSessionViewer(ctx, row.ID, workAutoCloseViewLeaseLimit)
		}
	}
}

func (s *Server) workAutoCloseViewer(ctx context.Context, row session.Session) string {
	if line, ok := cloudLines.Load(s.cfg.Dir); ok {
		if presence, known := line.(interface {
			MayHaveSessionViewer(string, time.Duration) bool
		}); !known || presence.MayHaveSessionViewer(row.ID, workAutoCloseViewLeaseLimit) {
			return "cloud_viewer_present_or_unknown"
		}
	}
	for _, host := range s.inventory.Terminals {
		if host.Name() != string(row.Backend) {
			continue
		}
		if presence, ok := host.(interface {
			SessionAttached(context.Context, session.Session) (bool, bool)
		}); ok {
			attached, known := presence.SessionAttached(ctx, row)
			if !known || attached {
				return "terminal_viewer_present_or_unknown"
			}
			if s.workClose.viewed(row.ID, time.Now()) {
				return "console_viewer_present_or_unknown"
			}
			return ""
		}
	}
	return "terminal_viewer_unknown"
}

type workRootCloseIdentity struct {
	ID                string              `json:"report_id"`
	Close             session.ReportClose `json:"close"`
	Terminal          string              `json:"terminal"`
	Conversation      string              `json:"conversation"`
	Assistant         string              `json:"assistant"`
	At                int64               `json:"at"`
	PID               int                 `json:"pid"`
	ProcessStart      time.Time           `json:"process_start"`
	WorkInputRevision int64               `json:"work_input_revision,omitempty"`
}

type workRootCloseReport struct {
	workRootCloseIdentity
	Seq      int64  `json:"-"`
	Commit   string `json:"landed_commit"`
	Checkout string `json:"landing_checkout"`
	Evidence string `json:"delivery_evidence"`
}

func (s *Server) workAutoCloseProof(ctx context.Context, c workAutoCloseCandidate, row session.Session, now time.Time) string {
	acceptance, err := s.store.WorkV2PendingAcceptanceForSessions(ctx, []string{c.conversation})
	if _, pending := acceptance[c.conversation]; err != nil || pending {
		return "work_acceptance_pending_or_unknown"
	}
	runs, err := s.store.LatestEvents(ctx, app.EventRunLatest, []string{c.conversation})
	if err != nil {
		return "work_activity_unreadable"
	}
	run := runs[c.conversation]
	if !c.root {
		r, _, err := s.broker.Record(ctx, c.id)
		if err != nil || r.ChildTerminalID != row.ID || r.ChildConversationID != c.conversation ||
			!orchestrator.WorkAutoCloseChildReady(r) || (c.explicit && !r.ChildCloseScheduled()) {
			return "work_task_changed"
		}
		reported := r.WorkCloseReportAt()
		if reported.UTC().Format(time.RFC3339Nano) != c.reportID ||
			!c.explicit && (now.Sub(reported) < workAutoCloseIdleLimit ||
				r.Landing.State != orchestrator.LandingNothingToLand && now.Sub(r.Landing.At) < workAutoCloseIdleLimit) {
			return "work_report_changed_or_in_grace"
		}
		if !c.explicit && r.AssistantReview == nil && !s.workClose.reviewed(ctx, orchestrator.AssistantWorkSnapshotOf(r).Link, r.AssistantOwner.ContinueOnCompletion) {
			return "work_review_pending"
		}
		return s.childCloseProof(ctx, r, row, run)
	}
	a, err := s.broker.RootAssignmentByID(ctx, c.id)
	if err != nil || a.BotOwner == nil || a.Executor == nil || a.Executor.TerminalID != row.ID ||
		a.Closure != nil || !rootCloseEnabled(a) ||
		(c.explicit && a.BotOwner.CloseRequestedFor != c.reportID) {
		return "work_assignment_changed"
	}
	delivery, reportAt, code := s.rootCloseReport(ctx, a, row, run.Seq, false)
	if code != "" {
		return code
	}
	if delivery.ID != c.reportID || (!c.explicit && now.Sub(reportAt) < workAutoCloseIdleLimit) {
		return "work_report_changed_or_in_grace"
	}
	if !c.explicit && !s.workClose.reviewed(ctx, orchestrator.AssistantRootLink(a), false) {
		return "work_report_dispatcher_pending"
	}
	return s.broker.ProveWorkAutoCloseRoot(ctx, a, row, delivery.Commit, delivery.Checkout, delivery.Evidence)
}

func (s *Server) childCloseProof(ctx context.Context, r orchestrator.Record, row session.Session, run store.Event) string {
	reported := r.WorkCloseReportAt()
	if reported.IsZero() || row.ExpectedStart.After(reported) || string(row.Backend) != r.ChildBackend ||
		string(row.Assistant) != r.Assistant {
		return "work_report_execution_unknown"
	}
	if r.ReportedInputRevision != r.WorkInputRevision || run.Seq != 0 && !run.At.Before(reported.Truncate(time.Second)) {
		return "work_report_superseded"
	}
	return s.broker.ProveWorkAutoCloseChild(ctx, r)
}

func (s *Server) rootCloseReport(ctx context.Context, a orchestrator.RootAssignment, row session.Session, runSeq int64, allowLegacyIdle bool) (workRootCloseReport, time.Time, string) {
	reports, err := s.store.LatestEvents(ctx, eventSessionDelivered, []string{row.ID})
	if err != nil {
		return workRootCloseReport{}, time.Time{}, "work_report_unreadable"
	}
	report := reports[row.ID]
	if report.Seq == 0 || runSeq > report.Seq {
		return workRootCloseReport{}, time.Time{}, "work_report_missing_or_superseded"
	}
	var delivery workRootCloseReport
	if json.Unmarshal(report.Payload, &delivery) != nil || delivery.Terminal != row.ID ||
		delivery.Conversation != row.ConversationID || delivery.Assistant != string(row.Assistant) ||
		delivery.At < max(a.BriefedAt, row.ExpectedStart.Unix()) {
		return workRootCloseReport{}, time.Time{}, "work_report_execution_unknown"
	}
	if delivery.WorkInputRevision != a.BotOwner.WorkInputRevision {
		return workRootCloseReport{}, time.Time{}, "work_report_missing_or_superseded"
	}
	if !delivery.ProcessStart.IsZero() {
		if delivery.PID != row.PID || !delivery.ProcessStart.Equal(row.ExpectedStart) {
			return workRootCloseReport{}, time.Time{}, "work_report_execution_unknown"
		}
	} else if delivery.At <= row.ExpectedStart.Unix() {
		return workRootCloseReport{}, time.Time{}, "work_report_execution_unknown"
	}
	legacy := allowLegacyIdle && delivery.ID == "" && delivery.Close.Unstated
	if !legacy && (delivery.ID == "" || !session.ReportCloseAllowsCheck(delivery.Close)) {
		return workRootCloseReport{}, time.Time{}, "work_report_keep"
	}
	if a.BotOwner.DeliveredAt < delivery.At || a.BotOwner.DeliveryID != delivery.ID {
		return workRootCloseReport{}, time.Time{}, "work_report_dispatcher_pending"
	}
	delivery.Seq = report.Seq
	return delivery, report.At, ""
}

func (s *Server) workAutoCloseRefused(ctx context.Context, c workAutoCloseCandidate, code string) {
	outcome, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeBudget)
	defer cancel()
	if c.explicit {
		switch code {
		case "work_report_superseded", "work_report_missing_or_superseded", "work_session_replaced":
			var err error
			if c.root {
				err = s.broker.ClearBotRootClose(outcome, c.id, c.reportID)
			} else {
				err = s.broker.ClearBotChildClose(outcome, c.id, c.ready)
			}
			if err != nil {
				log.Printf("session auto-close: superseded request could not be cleared: %v", err)
			}
		}
	}
	if err := s.broker.RecordWorkCloseBlocked(outcome, c.terminal, c.conversation, c.reportID, code, c.link); err != nil {
		log.Printf("session auto-close: refusal receipt unavailable: %v", err)
	}
}
