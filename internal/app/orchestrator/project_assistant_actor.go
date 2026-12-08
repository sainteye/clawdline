package orchestrator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/session"
)

func (b *Broker) RecheckAssistantTurn(ctx context.Context, actor pa.AssistantExecutionActor) error {
	return b.Bots.RecheckTurn(ctx, actor)
}

func (b *Broker) CheckAssistantRequest(ctx context.Context, q pa.WorkRequest) (brokerstate.AssistantCurrent, error) {
	return b.Bots.CheckRequest(ctx, q, botsvc.AdmissionChecks{
		Persona:         func(q pa.WorkRequest) error { _, err := dispatchsvc.AdmitPersona(assistantPersona(q)); return err },
		ModelNotOffered: b.ModelNotOffered,
		Board:           b.Store,
		Claims:          dispatchsvc.AdmitClaims,
	})
}

// assistantPersona hands a Bot's persona to the same admitPersona every other
// dispatch uses, so the broker's catalog is the only list of valid ids.
func assistantPersona(q pa.WorkRequest) json.RawMessage {
	if q.Persona == "" {
		return nil
	}
	raw, _ := json.Marshal(q.Persona)
	return raw
}

func assistantTaskTitle(q pa.WorkRequest) string {
	if q.Title != "" {
		return strings.TrimSpace(q.Title)
	}

	// Older callers supplied only a brief. Use its opening line when it can
	// serve as a task title, and keep the full brief in the worker instructions.
	line, _, _ := strings.Cut(strings.TrimSpace(q.Brief), "\n")
	title := strings.TrimSpace(brokerstate.Truncate(strings.TrimSpace(line), dispatchsvc.TitleLimit))
	if pa.ValidateWorkTitle(title) == nil {
		return title
	}
	return "Complete the scoped Bot request"
}

// DispatchAssistant is the only Bot dispatch door. It prepares an in-memory
// validated draft, then enters Dispatch's existing claims/capacity/quota/
// worktree/durable-before-spawn pipeline. No Session or user run is fabricated.
func (b *Broker) DispatchAssistant(ctx context.Context, q pa.WorkRequest) (dispatchsvc.Dispatched, error) {
	return b.DispatchAssistantWork(ctx, q, false)
}

// AcceptAssistant returns after the Bot task and its checkout intent are durable.
func (b *Broker) AcceptAssistant(ctx context.Context, q pa.WorkRequest) (dispatchsvc.Dispatched, error) {
	return b.DispatchAssistantWork(ctx, q, true)
}

func (b *Broker) DispatchAssistantWork(ctx context.Context, q pa.WorkRequest, returnOnAcceptance bool) (dispatchsvc.Dispatched, error) {
	if q.Choice.Mode != "" {
		// A Root never silently becomes a child: DispatchAssistantRoot owns it.
		return dispatchsvc.Dispatched{}, brokerstate.AssistantFailure(pa.Invalid, "dispatch_mode")
	}
	c, err := b.CheckAssistantRequest(ctx, q)
	if err != nil {
		return dispatchsvc.Dispatched{}, err
	}
	ctx, done := q.Actor.WorkContext(ctx)
	defer done()
	if b.workChangedSink() == nil || q.ContinueOnCompletion && b.workCompletedSink() == nil {
		return dispatchsvc.Dispatched{}, brokerstate.AssistantFailure(pa.Disabled, "work_result_sink")
	}
	id := AssistantTaskID(q.Command)
	protocol := brokerstate.Protocol
	d := dispatchsvc.Draft{Protocol: &protocol, TaskID: id, Kind: "implementation", Assistant: c.Assistant, ProjectDir: c.Project.Directory,
		Title: assistantTaskTitle(q), Instructions: q.Brief, Claims: &q.Claims, Isolation: brokerstate.IsolationWorktree, Persona: assistantPersona(q), Model: c.Resolved.Model}
	if c.Resolved.Effort != "" {
		d.ReasoningEffort, _ = json.Marshal(c.Resolved.Effort)
	}
	r, err := b.AdmitAssistant(id, d)
	if err != nil {
		return dispatchsvc.Dispatched{}, err
	}
	r.WorkID = q.BoardItemID
	ownerFence, ownerTurn := q.Owner()
	r.AssistantOwner = &brokerstate.AssistantOwner{Fence: ownerFence, BotName: c.BotName, TurnID: ownerTurn, Command: q.Command, RequestHash: AssistantRequestHash(q), TargetProject: q.TargetProject, Persona: q.Persona, ContinueOnCompletion: q.ContinueOnCompletion, AutoClose: q.Choice.AutoClose, PeerDispatch: q.PeerDispatch, PeerOrigin: q.PeerOrigin}
	if b.workCompletedSink() != nil && b.assistantContinuationEnabled() {
		r.AssistantReview = &brokerstate.AssistantReview{Round: 1}
	}
	if pa.ValidateAppearance(c.BotAppearance) == nil {
		r.AssistantOwner.BotAppearance = c.BotAppearance
	}
	secret := make([]byte, 32)
	if _, err = rand.Read(secret); err != nil {
		return dispatchsvc.Dispatched{}, err
	}
	inv, err := b.ReadInventory(ctx, c.Project.Directory, nil)
	if err != nil {
		return dispatchsvc.Dispatched{}, err
	}
	return b.Dispatch(ctx, dispatchsvc.DispatchRequest{TaskID: id, Secret: hex.EncodeToString(secret), Generation: inv.Generation, Offered: true, Assistant: &brokerstate.AssistantAdmission{Record: r, Actor: q.Actor, Request: q, ReturnOnAcceptance: returnOnAcceptance}})
}

// DispatchAssistantRoot is dispatch_work's mode "root": the same source
// authority as DispatchAssistant, then the ordinary Root Assignment door. The
// Root has no secret, timeout, result, parent or landing obligation; the Bot
// is recorded as who opened it. The request id derives from the Bot's command,
// so a retry replays the Root Assignment receipt and never opens twice.
func (b *Broker) DispatchAssistantRoot(ctx context.Context, q pa.WorkRequest) (brokerstate.RootAssignment, bool, error) {
	return b.DispatchOwnedRoot(ctx, q, false)
}

// AcceptAssistantRoot returns after the assignment and its receipt are durable.
func (b *Broker) AcceptAssistantRoot(ctx context.Context, q pa.WorkRequest) (brokerstate.RootAssignment, bool, error) {
	return b.DispatchOwnedRoot(ctx, q, true)
}

func (b *Broker) DispatchOwnedRoot(ctx context.Context, q pa.WorkRequest, returnOnAcceptance bool) (brokerstate.RootAssignment, bool, error) {
	if q.Choice.Mode != pa.DispatchModeRoot {
		return brokerstate.RootAssignment{}, false, brokerstate.AssistantFailure(pa.Invalid, "dispatch_mode")
	}
	c, err := b.CheckAssistantRequest(ctx, q)
	if err != nil {
		return brokerstate.RootAssignment{}, false, err
	}
	ctx, done := q.Actor.WorkContext(ctx)
	defer done()
	if q.ContinueOnCompletion {
		return brokerstate.RootAssignment{}, false, brokerstate.AssistantFailure(pa.ScopeDenied, "dispatch_mode")
	}
	if c.WorkOwner.Key.BotID != "" && (!c.PeerRootAllowed || q.OwnerTurnID == "") ||
		c.RoomTurn && !c.RoomPersonAuthority {
		return brokerstate.RootAssignment{}, false, brokerstate.AssistantFailure(pa.ScopeDenied, "dispatch_root_origin")
	}
	title := assistantTaskTitle(q)
	ownerFence, ownerTurn := q.Owner()
	owner := &brokerstate.RootBotOwner{Fence: ownerFence, TurnID: ownerTurn, Command: q.Command, RequestHash: AssistantRequestHash(q),
		BotName: c.BotName, BoardItemID: q.BoardItemID, AutoClose: q.Choice.AutoClose, PeerDispatch: q.PeerDispatch, PeerOrigin: q.PeerOrigin}
	if pa.ValidateAppearance(c.BotAppearance) == nil {
		owner.BotAppearance = c.BotAppearance
	}
	req := brokerstate.RootAssignmentRequest{RequestID: AssistantTaskID(q.Command), Assistant: c.Assistant, Model: c.Resolved.Model, ReasoningEffort: c.Resolved.Effort,
		ProjectDir: c.Project.Directory, Label: title, Persona: q.Persona, Assignment: assistantRootAssignment(q, title, c.BotName), BotOwner: owner, AssistantActor: &q.Actor, ReturnOnAcceptance: returnOnAcceptance}
	a, replayed, err := b.OpenRootAssignment(ctx, req.RequestID, req)
	if err != nil {
		var r brokerstate.Refusal
		if errors.As(err, &r) && r.Code == "request_conflict" {
			return brokerstate.RootAssignment{}, false, brokerstate.AssistantFailure(pa.IdempotencyConflict, "work_command")
		}
		return brokerstate.RootAssignment{}, false, err
	}
	return a, replayed, nil
}

// AssistantDispatchReceipt reads the child task or Root Assignment for a
// dispatch command's derived ID. The Root receipt maps it to the assignment ID.
func (b *Broker) AssistantDispatchReceipt(ctx context.Context, actor pa.AssistantExecutionActor, id string) (brokerstate.AssistantWorkSnapshot, brokerstate.RootAssignment, error) {
	if _, err := b.CurrentAssistantAuthority().Verify(ctx, actor, pa.ReadWork); err != nil {
		return brokerstate.AssistantWorkSnapshot{}, brokerstate.RootAssignment{}, err
	}
	snapshot, err := b.assistantTaskStatus(ctx, actor, id)
	if !brokerstate.IsNotFound(err) {
		return snapshot, brokerstate.RootAssignment{}, err
	}
	a, err := b.assistantRootByRequest(ctx, actor, id)
	return brokerstate.AssistantWorkSnapshot{}, a, err
}

func (b *Broker) assistantRootByRequest(ctx context.Context, actor pa.AssistantExecutionActor, id string) (brokerstate.RootAssignment, error) {
	claim, err := b.Store.LookupReceipt(ctx, receipt.Key{Scope: dispatchsvc.ScopeRootAssignments, Actor: "machine", Key: id})
	if err != nil {
		return brokerstate.RootAssignment{}, brokerstate.StoreError(err)
	}
	if claim.Outcome == receipt.Missing {
		return brokerstate.RootAssignment{}, brokerstate.Refuse(http.StatusNotFound, "not_found", "No Root Assignment receipt named that.")
	}
	if claim.Outcome != receipt.Replay || claim.Answer.Status != http.StatusOK {
		return brokerstate.RootAssignment{}, brokerstate.AssistantFailure(pa.OutcomeUnknown, "root_receipt")
	}
	var answer struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(claim.Answer.Body, &answer) != nil || !brokerstate.IsTaskID(answer.ID) {
		return brokerstate.RootAssignment{}, brokerstate.AssistantFailure(pa.OutcomeUnknown, "root_receipt")
	}
	return b.ReadAssistantRootStatus(ctx, actor, answer.ID)
}

func (b *Broker) AssistantRootStatus(ctx context.Context, actor pa.AssistantExecutionActor, id string) (brokerstate.RootAssignment, error) {
	if _, err := b.CurrentAssistantAuthority().Verify(ctx, actor, pa.ReadWork); err != nil {
		return brokerstate.RootAssignment{}, err
	}
	return b.ReadAssistantRootStatus(ctx, actor, id)
}

func (b *Broker) ReadAssistantRootStatus(ctx context.Context, actor pa.AssistantExecutionActor, id string) (brokerstate.RootAssignment, error) {
	a, err := b.RootAssignmentByID(ctx, id)
	if err != nil {
		return brokerstate.RootAssignment{}, err
	}
	owner := a.BotOwner
	if owner == nil || owner.Fence.Project != actor.Fence.Project ||
		(owner.Fence.Key != actor.Fence.Key && owner.Command.Key != actor.Fence.Key) {
		return brokerstate.RootAssignment{}, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
	}
	return a, nil
}

// assistantRootAssignment fills the five Root Assignment sections from a Bot's
// dispatch. Claims are scope notes for a Root, not a lease.
func assistantRootAssignment(q pa.WorkRequest, title, bot string) brokerstate.Assignment {
	if bot == "" {
		bot = "the Bot"
	}
	constraints := "Follow this repository's instruction files and the ordinary Root rules."
	if len(q.Claims) != 0 {
		constraints += "\nFiles named by " + bot + ": " + strings.Join(q.Claims, ", ")
	}
	var refs []string
	if q.BoardItemID != "" {
		refs = append(refs, "Board item: "+q.BoardItemID)
	}
	references := "None beyond the scope."
	if len(refs) != 0 {
		references = strings.Join(refs, "\n")
	}
	return brokerstate.Assignment{Objective: title, Scope: q.Brief, Constraints: constraints, RelevantReferences: references,
		Acceptance: "What the scope asks for, verified. Then run `clawdline session report --summary \"...\" --close ready` (add `--landed-commit <full SHA>` if you landed commits on main, or use `--close keep --close-reason <text>` only if this Session must stay open); that receipt tells " + bot + "."}
}

// ValidateAssistantWork checks the private source authority before the Bridge
// writes its preparation receipt. Dispatch rechecks immediately before create.
func (b *Broker) ValidateAssistantWork(ctx context.Context, q pa.WorkRequest) error {
	_, err := b.CheckAssistantRequest(ctx, q)
	if err == nil && (b.workChangedSink() == nil || q.ContinueOnCompletion && b.workCompletedSink() == nil) {
		return brokerstate.AssistantFailure(pa.Disabled, "work_result_sink")
	}
	return err
}

// AssistantWorkSnapshot is a sanitized source-owned projection. Task-only work
// has no Board route; TaskID is a read key, never an invented navigation URL.
// AssistantWorkSnapshotOf projects a broker-owned record, never client JSON.
// A record without an AssistantOwner has no Bot projection.
func AssistantWorkSnapshotOf(r brokerstate.Record) brokerstate.AssistantWorkSnapshot {
	if r.AssistantOwner == nil {
		return brokerstate.AssistantWorkSnapshot{}
	}
	s := brokerstate.AssistantWorkSnapshot{Owner: *r.AssistantOwner, Link: pa.WorkLink{
		ID: r.ID, TaskID: r.ID, Fence: r.AssistantOwner.Fence, TurnID: r.AssistantOwner.TurnID,
		BoardItemID: r.WorkID, AutoClose: r.AssistantOwner.AutoClose, State: pa.WorkUnknown, Title: r.Title,
		Agent: r.Assistant, Model: r.Model, Effort: r.ReasoningEffort,
		TargetProjectID: r.AssistantOwner.TargetProject.ProjectID,
	}}
	if r.ChildTerminalID != "" && r.ChildConversationID != "" {
		s.Link.WorkerTerminal, s.Link.WorkerSession = r.ChildTerminalID, r.ChildConversationID
	}
	if r.State == brokerstate.StateSuccess && r.Worktree != nil && r.Worktree.Head != r.Worktree.Base {
		s.Link.DeliveryCommit = r.Worktree.Head
	}
	if r.ProjectDir != "" {
		s.Link.Project = filepath.Base(r.ProjectDir)
	}
	if !r.SpawnedAt.IsZero() {
		s.Link.StartedAt = r.SpawnedAt.UTC()
	}
	if r.State.Terminal() && !r.FinishedAt.IsZero() {
		s.Link.FinishedAt = r.FinishedAt.UTC()
	}
	switch r.State {
	case brokerstate.StateQueued, brokerstate.StateSpawning:
		s.Link.State = pa.WorkAccepted
		if r.State == brokerstate.StateSpawning && !r.AwaitingDialogSince.IsZero() {
			// The briefing waits for the person to answer the worker's dialog.
			s.Link.State = pa.WorkWaitingForPerson
		}
	case brokerstate.StateBriefed:
		s.Link.State = pa.WorkExecuting
		if r.AwaitingDispatcher() && r.AssistantReview.Pending == "" {
			s.Link.State = pa.WorkAwaitingDispatcher
			s.Link.ReviewDeadline = r.AssistantReviewDeadline().UTC()
		}
	case brokerstate.StateSuccess:
		s.Link.State = pa.WorkCompleted
	case brokerstate.StateFailure, brokerstate.StateCancelled, brokerstate.StateSpawnFailed:
		s.Link.State = pa.WorkFailed
	}
	s.Link.FailureReason = dispatchsvc.SpawnFailureReason(&r)
	if r.Landing != nil {
		s.Link.Landing, s.Link.LandingNote = string(r.Landing.State), r.Landing.Note
	}
	if r.Landing != nil && (r.Landing.State == brokerstate.LandingLanded || r.Landing.State == brokerstate.LandingIncorporated) {
		s.Link.State, s.Link.LandingCommit = pa.WorkLanded, r.Landing.Commit
		s.Link.LandingTarget = r.Landing.Target
	}
	if r.State.Terminal() {
		s.Link.ResultMessageID = "work-result-" + r.ID
		s.Result = r.Verdict
		if r.Result != nil {
			s.Result = r.Result.Summary
		}
		if s.Result == "" {
			s.Result = fmt.Sprintf("%s", r.State)
		}
	}
	if r.AssistantReview != nil {
		s.Link.ContinuationEnabled = true
		s.Link.ReviewEndReason = r.AssistantReview.EndReason
		s.Link.DeliveryUnknown = r.AssistantReview.DeliveryUnknown
		if r.State == brokerstate.StateTimeout {
			s.Link.State = pa.WorkFailed
		}
		if r.Result != nil {
			s.Link.ReportRound = r.Result.ReportRound
			s.Link.ReportStatus = r.Result.Status
			s.Link.ResultMessageID = fmt.Sprintf("work-result-%s-report-%d", r.ID, r.Result.ReportRound)
			s.Result = r.Result.Summary
			if s.Result == "" {
				s.Result = r.Result.Status
			}
			if s.Link.State == pa.WorkAwaitingDispatcher && r.Worktree != nil && r.Worktree.Head != r.Worktree.Base {
				s.Link.DeliveryCommit = r.Worktree.Head
			}
		}
	}
	if r.Result != nil {
		s.Link.Close = r.Result.CloseDecision()
		s.Link.CloseScheduled = r.ChildCloseScheduled()
		s.Link.CloseBlocker = WorkAutoCloseChildBlocker(r)
		s.Link.ReportFiles = botsvc.WorkReportFilesMeta(r.Result.ReportFiles)
	}
	if r.State == brokerstate.StateFailure && r.BotWorker() && r.Stalled() {
		s.Link.ReviewEndReason = beatsvc.AssistantWorkStalled
	}
	if r.State.Terminal() && r.BotWorker() {
		if r.Result != nil && r.Verdict != "" {
			s.Link.ResultMessageID = "work-result-" + r.ID + "-end"
			s.Result = r.Verdict
		}
		if r.Preservation != nil {
			s.Link.DeliveryCommit = r.Preservation.Commit
			s.Link.ResultMessageID = "work-result-" + r.ID + "-end"
			note := r.Preservation.Summary()
			s.Result = note + "\n\n" + brokerstate.Truncate(s.Result, pa.MaxMessageBytes-len(note)-2)
		}
	}
	return s
}

// AssistantStatus reads history for this Bot/Project/conversation, independent
// of the historical execution generation. The supplied actor must itself be
// current. It never creates, resumes, respawns or lands a task.
func (b *Broker) AssistantStatus(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (brokerstate.AssistantWorkSnapshot, error) {
	if _, err := b.CurrentAssistantAuthority().Verify(ctx, actor, pa.ReadWork); err != nil {
		return brokerstate.AssistantWorkSnapshot{}, err
	}
	return b.assistantTaskStatus(ctx, actor, taskID)
}

func (b *Broker) assistantTaskStatus(ctx context.Context, actor pa.AssistantExecutionActor, taskID string) (brokerstate.AssistantWorkSnapshot, error) {
	if !brokerstate.IsTaskID(taskID) {
		return brokerstate.AssistantWorkSnapshot{}, brokerstate.AssistantFailure(pa.Invalid, "task_id")
	}
	r, _, err := b.Record(ctx, taskID)
	if err != nil {
		return brokerstate.AssistantWorkSnapshot{}, err
	}
	if !b.ownsAssistantWork(ctx, r.AssistantOwner, actor) {
		return brokerstate.AssistantWorkSnapshot{}, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
	}
	return AssistantWorkSnapshotOf(r), nil
}

// ReadAssistantWorkReportFile reads one UTF-8 report file explicitly attached
// by the worker to taskID (child task or Bot-opened Root) from daemon storage.
// Arbitrary paths or unattached files are refused.
func (b *Broker) ReadAssistantWorkReportFile(ctx context.Context, actor pa.AssistantExecutionActor, taskID, name string) (pa.WorkReportFileContent, error) {
	if _, err := b.CurrentAssistantAuthority().Verify(ctx, actor, pa.ReadWork); err != nil {
		return pa.WorkReportFileContent{}, err
	}
	if !brokerstate.IsTaskID(taskID) {
		return pa.WorkReportFileContent{}, brokerstate.AssistantFailure(pa.Invalid, "task_id")
	}
	if !session.ValidateReportFileName(name) {
		return pa.WorkReportFileContent{}, brokerstate.AssistantFailure(pa.Invalid, "report_file")
	}
	var relDir string
	var attached []session.ReportFile
	r, _, err := b.Record(ctx, taskID)
	if err == nil {
		if !b.ownsAssistantWork(ctx, r.AssistantOwner, actor) {
			return pa.WorkReportFileContent{}, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
		}
		relDir = filepath.Join("tasks", r.ID)
		if r.Result != nil {
			attached = r.Result.ReportFiles
		}
	} else if brokerstate.IsNotFound(err) {
		a, rootErr := b.ReadAssistantRootStatus(ctx, actor, taskID)
		if rootErr != nil {
			return pa.WorkReportFileContent{}, rootErr
		}
		relDir = filepath.Join("roots", a.ID)
		if a.BotOwner != nil {
			attached = a.BotOwner.DeliveryReportFiles
		}
	} else {
		return pa.WorkReportFileContent{}, err
	}
	read, err := session.ReadPersistedReportFileIn(b.ReportFilesRoot(), relDir, attached, name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return pa.WorkReportFileContent{}, brokerstate.AssistantFailure(pa.NotFound, "report_file")
		}
		return pa.WorkReportFileContent{}, brokerstate.AssistantFailure(pa.Invalid, "report_file")
	}
	return pa.WorkReportFileContent{
		TaskID:  taskID,
		Name:    read.Name,
		Bytes:   read.Bytes,
		SHA256:  read.SHA256,
		Content: read.Content,
	}, nil
}

func (b *Broker) PublishAssistantWork(ctx context.Context, r brokerstate.Record) {
	if r.AssistantOwner != nil {
		if workChanged := b.workChangedSink(); workChanged != nil {
			// A failed sink never rewrites broker facts. Status is the durable
			// pull/recovery path; the host must surface sink failures separately.
			if err := workChanged(ctx, AssistantWorkSnapshotOf(r)); err != nil {
				log.Printf("broker: Bot work projection pending for task %s; reconcile through Status", r.ID)
			}
		}
	}
}
