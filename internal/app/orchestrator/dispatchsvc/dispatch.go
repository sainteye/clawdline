package dispatchsvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// DispatchRequest is the whole HTTP body: three fields.
//
// The brief is not in it. A caller writes `<task root>/<id>/task.json` and
// then posts this, which is why `secret` can travel one way only — the broker
// never returns it, and the child receives it in the one line typed into its
// composer.
type DispatchRequest struct {
	// assistant can only be built by DispatchAssistant after private capability
	// verification. It is unexported and cannot be populated by HTTP JSON.
	Assistant  *brokerstate.AssistantAdmission `json:"-"`
	TaskID     string
	Secret     string
	Generation string
	// ActorCapability is the private credential of the Session asking for
	// automatic work. It is never copied into the task record or brief.
	ActorCapability string
	// Offered is whether the caller sent `inventory_generation` at all. Absent
	// and wrong are two different sentences in the refusal.
	Offered bool
	// Respawn is set only by Respawn: the spawn_failed task this dispatch
	// retries. Such a dispatch carries no inventory receipt of its own — the
	// caller asked to retry a task, not to start new work, and the task.json
	// it runs is the one the original dispatch was already admitted with.
	Respawn *RespawnOrigin
	// Schedule is set only by DispatchScheduled: the schedule whose
	// occurrence this is. Such a dispatch has no root and carries no
	// inventory receipt — nobody read an inventory, a clock did — and its
	// task.json is the one the broker wrote from the stored template.
	// Everything else is the same door: the same arbitration, the same
	// record, briefing, clock and collection (D07).
	Schedule *ScheduleOrigin
	// Detached is set only by POST /v1/orchestrator/detached-tasks: unattended
	// automation with no root, which nobody is told about when it finishes —
	// whoever started it polls. It carries the inventory receipt like any
	// caller's dispatch, because a caller did read an inventory.
	Detached bool
	// InternalGate is set only by DispatchGate. The coordinator has no
	// inventory page to race against, but it still passes through every other
	// admission, capacity, durability, isolation, and root-liveness check.
	InternalGate bool
}

// ScheduleOrigin is the schedule a scheduled dispatch belongs to.
type ScheduleOrigin struct {
	Investigation *schedulewebhook.InvestigationRef
	ID            string
	Title         string
	// CloseTab is the schedule's close_tab — on_success, always or never —
	// which decides what the run's end does to its tab (tabPolicy).
	CloseTab string
	// ArchiveConversation archives a Codex run's conversation after its tab
	// is closed (conversation_archive.go).
	ArchiveConversation bool
}

// RespawnOrigin is where a respawned task came from.
type RespawnOrigin struct {
	TaskID     string
	Generation int
	Original   string
}

// Warning is a non-blocking thing the dispatcher should know. It is not a
// refusal: the work started.
type Warning struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Task    string   `json:"task,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Age     int      `json:"age_seconds,omitempty"`
	RootKey string   `json:"root_key,omitempty"`
}

// Dispatched is what a successful dispatch answers with.
type Dispatched struct {
	Record   brokerstate.Record
	Warnings []Warning
	Replayed bool
}

// Dispatch is the whole route.
//
// The order below is the design, not an implementation detail:
//
//  1. everything that can refuse, refuses before anything exists;
//  2. the record is written, durably, while the task is still `queued`;
//  3. only then is a terminal opened and typed into.
//
// A crash between 2 and 3 leaves a task that is known and unstarted. A crash
// the other way round — the Swift app's first shape — leaves a session running
// that no broker knows about, and the only way to find it is a person reading
// tabs.
func (b *Service) Dispatch(ctx context.Context, req DispatchRequest) (Dispatched, error) {
	if b == nil {
		return Dispatched{}, brokerstate.StoreError(outboxsvc.ErrLedgerStoreUnavailable)
	}
	if !brokerstate.IsTaskID(req.TaskID) {
		return Dispatched{}, brokerstate.Refuse(http.StatusUnprocessableEntity, "bad_task",
			"task_id must be a lowercase UUID.")
	}
	// An id this broker already holds is a resend, and a resend starts nothing
	// twice. This is checked before the rate window and before the inventory
	// receipt, because a caller retrying a dispatch it is unsure landed must
	// not be punished for asking again.
	//
	// Only "never heard of it" goes on. A row that is there and cannot be
	// read is not an absent one (409 task_unreadable), and a store that did
	// not answer has said nothing about the id at all (503): the first version
	// of this check let both through, and the save at the end upserted a new
	// task over the row it had failed to read.
	held, _, err := b.tasks.Record(ctx, req.TaskID)
	switch {
	case err == nil:
		if held.AssistantOwner != nil || req.Assistant != nil {
			if req.Assistant == nil {
				return Dispatched{}, brokerstate.AssistantFailure(pa.ScopeDenied, "work_owner")
			}
			if !brokerstate.SameAssistantOwner(held.AssistantOwner, req.Assistant.Record.AssistantOwner) {
				return Dispatched{}, brokerstate.AssistantFailure(pa.IdempotencyConflict, "work_command")
			}
		}
		return Dispatched{Record: held, Warnings: QuotaWarnings(held.Assistant, held.AssistantQuota), Replayed: true}, nil
	case !brokerstate.IsNotFound(err):
		return Dispatched{}, err
	}
	if !IsTaskSecret(req.Secret) {
		return Dispatched{}, brokerstate.Refuse(http.StatusUnprocessableEntity, "bad_task",
			"secret must be 64 hex characters.")
	}

	record, err := b.dispatchDraft(req)
	if err != nil {
		return Dispatched{}, err
	}
	// Fixed before anything is arbitrated, so the arbitration below asks the
	// same question of this task that it asks of every live one (D21).
	record.LeaseScope = brokerstate.LeaseShared
	if record.Isolation == brokerstate.IsolationWorktree {
		record.LeaseScope = brokerstate.LeaseWorktree
	}

	// The inventory receipt is checked once the brief is readable, because the
	// refusal has to carry the inventory for *this task's* repository and the
	// brief is where that repository is named.
	switch {
	case req.Respawn == nil && req.Schedule == nil && !req.InternalGate:
		if err := b.checkGeneration(ctx, record.ProjectDir, req); err != nil {
			return Dispatched{}, err
		}
	case req.Respawn != nil:
		record.RespawnOf = req.Respawn.TaskID
		record.RespawnGeneration = req.Respawn.Generation
		if record.Gate != nil {
			record.Gate.FamilyID = req.Respawn.Original
			record.Gate.Attempt = req.Respawn.Generation
		}
	}
	// A running Bot agent's `clawdline dispatch` is that Bot's dispatch_work:
	// same admission, same receipt, the task in its chat strip and its end a
	// work-completion wake in its chat. Its task.json says only what to do.
	if req.Assistant == nil && req.Schedule == nil && req.Respawn == nil && !req.InternalGate {
		if bot, ok := b.botRoot(ctx, record.Root); ok {
			return b.dispatchForBotAgent(ctx, req, record, bot)
		}
	}
	// The line of work it is on, decided from what the dispatch carries
	// (lines.go in the domain), so its root's to-do is made on that line in
	// the same transaction as the task.
	if err := b.tasks.BindLine(ctx, &record); err != nil {
		return Dispatched{}, err
	}
	// And, when the dispatch named a work item, that the item is one this
	// dispatch may serve: it exists, it is this project's, and it is not
	// finished (lines.go, BD-4). Refused here, before anything exists.
	if err := b.tasks.CheckNamedWork(ctx, record); err != nil {
		return Dispatched{}, err
	}
	// A node of a graph is admitted only where the graph can take it now
	// (graphs.go): not running twice, not done twice, not ahead of what it
	// depends on.
	if err := b.runtime.CheckGraph(ctx, record); err != nil {
		return Dispatched{}, err
	}
	// A machine that cannot open this child says so here, by name, before
	// anything exists (child_admission.go).
	if err := b.checkChildLaunch(ctx, record); err != nil {
		return Dispatched{}, err
	}
	if err := b.admitDispatch(); err != nil {
		return Dispatched{}, err
	}
	refund := true
	defer func() {
		if refund {
			b.refundDispatch()
		}
	}()

	// The owner has to be a session that is actually here. A child grouped
	// under a root nobody can find finishes into silence: the completion notice
	// has no recipient, the close cascade has nothing to close, and the person
	// who asked for the work never hears that it is done. Resolving it now
	// turns that into a refusal the dispatcher can act on, rather than a
	// discovery somebody makes an hour later.
	var rootSession session.Session
	if req.Assistant == nil {
		rootSession, err = b.resolveRootSession(ctx, record.Root)
		if err != nil {
			return Dispatched{}, err
		}
	} else if _, err = b.runtime.CheckAssistantRequest(ctx, req.Assistant.Request); err != nil {
		return Dispatched{}, err
	}
	rootTerminal := rootSession.ID
	record.RootTerminalID, record.ParentRootAssignmentID = rootTerminal, b.runtime.ParentRootAssignment(ctx, rootSession)
	if err := b.CheckSquadDispatchActor(ctx, req, record, rootTerminal); err != nil {
		return Dispatched{}, err
	}

	// The fresh root process is already resolved for admission. Bind its
	// launch before preparing a child: inventory observers run after readers
	// and may not yet have saved this conversation. No extra scan is needed.
	if b.tasks.Store != nil && rootSession.WorkflowLaunchID != "" {
		if err := b.tasks.Store.RecordWorkflowTerminal(ctx, rootSession.WorkflowLaunchID, rootTerminal); err != nil {
			return Dispatched{}, err
		}
		if err := b.tasks.Store.BindWorkflowConversation(ctx, rootSession.WorkflowLaunchID, rootTerminal, rootSession.ConversationID); err != nil {
			return Dispatched{}, err
		}
	}

	warnings := []Warning{}
	quotaDecision, quotaAdvice := b.readAssistantQuota(record.Assistant)
	record.AssistantQuota = quotaDecision
	warnings = append(warnings, quotaAdvice...)

	// The repository this task belongs to, recorded now: an inventory read a
	// week later must not depend on the directory still existing.
	// Worktree planning below records its own repository and base.
	if git := b.tasks.Resources.Git; git != nil && record.Isolation != brokerstate.IsolationWorktree {
		if repo, err := git.Toplevel(ctx, record.ProjectDir); err == nil {
			record.Repository = repo
			// A delivery can only have started after the HEAD observed here (D17).
			if head, err := git.ResolveCommit(ctx, repo, "HEAD"); err == nil {
				record.DispatchBase = head
			}
		}
	}

	record, cwd, effects, checkoutWarnings, err := b.planChildCheckout(ctx, record)
	if err != nil {
		return Dispatched{}, err
	}

	record.Dir = b.tasks.Resources.Tasks.Path(record.ID)
	record.State = brokerstate.StateQueued
	record.Dispatcher = b.tasks.Store.Owner()

	if req.Assistant != nil {
		current, err := b.runtime.CheckAssistantRequest(ctx, req.Assistant.Request)
		if err != nil {
			return Dispatched{}, err
		}
		if filepath.Clean(current.Project.Directory) != record.ProjectDir || current.Assistant != record.Assistant {
			return Dispatched{}, brokerstate.AssistantFailure(pa.StaleVersion, "dispatch_policy")
		}
	}
	hash := brokerstate.HashSecret(req.Secret)
	ids, warnings, opening, err := b.createChild(ctx, &record, warnings, brokerstate.LocalCredentialPrefix+hash, effects...)
	if err != nil {
		return Dispatched{}, err
	}
	defer func() {
		if opening != nil {
			opening()
		}
	}()
	refund = false
	b.tasks.PublishTaskCreated(record)
	warnings = append(warnings, checkoutWarnings...)
	if req.Assistant != nil && req.Assistant.ReturnOnAcceptance {
		b.launchAcceptedChild(ctx, record, cwd, req.Secret, hash, opening, ids)
		opening = nil // The launch owns the reserved terminal slot.
		return Dispatched{Record: record, Warnings: warnings}, nil
	}
	return b.finishChildDispatch(ctx, record, cwd, req.Secret, hash, opening, warnings, ids)
}

// createChild serializes the live capacity and shared claims snapshot through
// the durable write. Checkout planning, quota reads and launch run outside it.
func (b *Service) createChild(ctx context.Context, record *brokerstate.Record, warnings []Warning, credential string, effects ...ledger.Effect) ([]int64, []Warning, func(), error) {
	leave, err := b.acquireAdmission(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	defer leave()
	if err := b.tasks.CheckTaskCreation(ctx, record.ID); err != nil {
		return nil, nil, nil, err
	}
	if record.Graph != nil {
		if err := b.runtime.CheckGraph(ctx, *record); err != nil {
			return nil, nil, nil, err
		}
	}
	warnings, err = b.arbitrateChild(ctx, record, warnings)
	if err != nil {
		return nil, nil, nil, err
	}
	// Reserve the opening before recording the task (D22). Admission waiters
	// and refused tasks leave terminal slots available for other sessions.
	opening := func() {}
	if b.Lanes != nil {
		opening, err = b.Lanes.Acquire(ctx, "open:child:"+record.ID)
		if err != nil {
			return nil, nil, nil, brokerstate.RefuseWith(http.StatusTooManyRequests, "terminal_busy",
				"This machine already has as many terminal writes in hand as it admits; nothing was recorded or opened.",
				map[string]any{"retry_after": 5})
		}
	}
	record.CreatedAt = b.tasks.Now()
	ids, err := b.tasks.CommitTaskCreation(ctx, *record, credential, effects...)
	if err != nil {
		opening()
		return nil, nil, nil, err
	}
	return ids, warnings, opening, nil
}

func (b *Service) arbitrateChild(ctx context.Context, record *brokerstate.Record, warnings []Warning) ([]Warning, error) {
	live, err := b.tasks.LiveTasks(ctx)
	if err != nil {
		return nil, err
	}
	if record.Root != nil {
		record.BatchID = record.ID
		for _, active := range live {
			if active.RootTerminalID == record.RootTerminalID && active.BatchID != "" {
				record.BatchID = active.BatchID
				break
			}
		}
	}
	// Capacity, per root and per machine. Both are 429 with a retry_after,
	// because "busy" without a number sends a caller into a loop.
	children := ChildrenOf(live)
	if record.AssistantOwner != nil {
		mine := 0
		for _, other := range children {
			if other.AssistantOwner != nil && other.AssistantOwner.Fence.Key == record.AssistantOwner.Fence.Key {
				mine++
			}
		}
		// Reuse the existing per-owner child capacity, never an unregistered
		// Bot queue or unlimited detached-dispatch budget.
		if mine >= b.maxChildren() {
			return nil, brokerstate.RefuseRawWith(http.StatusTooManyRequests, "over_capacity",
				"All child slots for this Bot are busy; retry when one finishes.", map[string]any{"retry_after": 60})
		}
	}
	if record.Root != nil {
		mine := 0
		for _, other := range children {
			if other.Root != nil && other.Root.SessionID == record.Root.SessionID {
				mine++
			}
		}
		if mine >= b.maxChildren() {
			return nil, brokerstate.RefuseRawWith(http.StatusTooManyRequests, "over_capacity",
				fmt.Sprintf("All %d child slots for this session are busy; retry when one finishes.", b.maxChildren()),
				map[string]any{"retry_after": 60})
		}
	}
	if len(children) >= b.MachineChildren() {
		return nil, brokerstate.RefuseRawWith(http.StatusTooManyRequests, "over_capacity",
			fmt.Sprintf("All %d child sessions on this machine are busy; retry when one finishes.", b.MachineChildren()),
			map[string]any{"retry_after": 60})
	}

	// Claims arbitration, lease against lease. An overlap with a task
	// belonging to a **different** root blocks; one within the same root is a
	// warning, because a root splitting its own work across two tabs already
	// knows. An isolated task has no lease here in either direction: it writes
	// its own checkout, which is the Swift app's order too — it drops the
	// lease before it compares (Orchestrator.swift, retainLandingPaths then
	// claimsOverlaps). The first version of this broker compared first and
	// dropped after, so an isolated dispatch was blocked by a lease it could
	// never have collided with.
	for _, other := range live {
		shared := brokerstate.OverlapWith(other.Lease(), record.Lease())
		if len(shared) == 0 {
			continue
		}
		sameRoot := record.Root != nil && other.Root != nil &&
			other.Root.SessionID == record.Root.SessionID
		message := fmt.Sprintf("Task %s shares claimed paths with task %s: %s.",
			record.ID, other.ID, strings.Join(brokerstate.SortedUnique(shared), ", "))
		if sameRoot {
			warnings = append(warnings, Warning{
				Code: "claims_overlap", Task: other.ID, Paths: brokerstate.SortedUnique(shared),
				Message: message, Age: other.Age(b.tasks.Now()), RootKey: brokerstate.RootKey(other.Root),
			})
			continue
		}
		return nil, brokerstate.RefuseWith(http.StatusConflict, "workspace_busy",
			"Another dispatch tree has reserved a path this task claims.",
			map[string]any{
				"blocking_task":  other.ID,
				"title":          other.Title,
				"root_label":     labelOf(other),
				"created":        other.CreatedAt.Unix(),
				"conflict_paths": brokerstate.SortedUnique(shared),
				"retry_after":    60,
				"age_seconds":    other.Age(b.tasks.Now()),
				"root_key":       brokerstate.RootKey(other.Root),
			})
	}
	// Missing is nil: `"claims": []` is the answer "writes nothing" (draft.go),
	// and warning about an answer teaches a root to stop giving it.
	if record.Claims == nil {
		warnings = append(warnings, Warning{Code: "claims_missing", Message: claimsMissingMessage})
	}
	return warnings, nil
}

func (b *Service) finishChildDispatch(ctx context.Context, record brokerstate.Record, cwd, secret, hash string, opening func(), warnings []Warning, ids []int64) (Dispatched, error) {
	// The task is durable, so the commitment it carries is real: the item
	// this dispatch named goes onto the board now, rather than waiting for a
	// person to say a second time what the dispatch already said (BD-4).
	namedWork, done := brokerstate.RecordContext(ctx)
	namedWorkErr := b.tasks.CommitNamedWork(namedWork, record)
	done()
	if namedWorkErr != nil {
		warnings = append(warnings, Warning{Code: "work_not_placed", Task: record.ID,
			Message: "The work item this dispatch names could not be moved onto the board (" + namedWorkErr.Error() +
				"); the board's sweep makes the same change from the same facts within a tick."})
	}

	// The checkout, now that the task that owes it is durable.
	for _, res := range b.runtime.RunRecorded(ctx, ids) {
		if res.State != ledger.EffectDone {
			settled, _ := b.settleChildOpeningFailure(ctx, record.ID, "Could not make the isolated checkout: "+res.Outcome)
			return Dispatched{Record: settled, Warnings: warnings}, nil
		}
	}

	// The brief the child reads, beside the task.json the caller wrote.
	brief := record.Brief()
	brief.CredentialSHA256 = hash
	if _, err := b.tasks.Resources.Tasks.Write(brief, b.ChildBrief(record, cwd)); err != nil {
		// The caller's task.json is already there; failing to add CHILD.md is
		// still a failure to brief, and a child told to read a file that is not
		// there is worse than one that never started.
		settled, _ := b.settleChildOpeningFailure(ctx, record.ID, "Could not write CHILD.md: "+err.Error())
		return Dispatched{Record: settled, Warnings: warnings}, nil
	}
	// The durable task, not the caller's request, owns its tab and briefing:
	// a caller that hung up once left `spawn_failed` "context canceled" beside
	// an open tab. A resend of the same task id replays this record.
	spawnCtx, spawnDone := brokerstate.EffectContext(ctx)
	defer spawnDone()
	spawned := b.runtime.SpawnWithGoCache(spawnCtx, record, cwd, secret, opening)
	if spawned.State == brokerstate.StateSpawnFailed {
		settled, _ := b.settleChildOpeningFailure(ctx, record.ID, spawned.SpawnError)
		return Dispatched{Record: settled, Warnings: warnings}, nil
	}
	// What the spawn learned is applied to the record as it is **now**. The
	// beat may already have moved it on — a progress note proves `briefed`
	// while this request was still typing — and writing this copy back whole
	// would put `spawning` over that proof.
	outcome, cancel := brokerstate.RecordContext(ctx)
	defer cancel()
	record, err := b.tasks.Mutate(outcome, record.ID, "task.spawned", func(r *brokerstate.Record) error {
		r.ChildTerminalID = spawned.ChildTerminalID
		r.ChildBackend = spawned.ChildBackend
		if spawned.ChildConversationID != "" {
			r.ChildConversationID = spawned.ChildConversationID
		}
		r.SpawnedAt = spawned.SpawnedAt
		r.SpawnError = spawned.SpawnError
		r.Unbriefed = spawned.Unbriefed
		r.Briefing = spawned.Briefing
		r.AwaitingDialogSince = spawned.AwaitingDialogSince
		r.AutoCompactWindow = spawned.AutoCompactWindow
		// A blank brief may have resolved through the machine-wide default at
		// launch. Keep the actual model with the task so the record explains the
		// command that was opened rather than continuing to say "unspecified".
		r.Model = spawned.Model
		r.ReasoningEffort = spawned.ReasoningEffort
		if r.State == brokerstate.StateQueued {
			r.State = spawned.State
		}
		return nil
	})
	if err != nil {
		return Dispatched{}, err
	}
	// A child that was never briefed is settled now, not at the beat's clock
	// and not at its own timeout: no reading taken later can change the
	// answer, and every minute it waits
	// is a minute its root is not told. The tab is recorded first, so what it
	// opened stays accountable; a tmux pane this dispatch made is closed.
	// Should this settlement not be written, the record already says
	// Unbriefed and the beat settles it (runClocks).
	if record.Unbriefed && record.State == brokerstate.StateSpawning {
		settled, ids, err := b.SettleResult(outcome, record.ID, brokerstate.StateSpawnFailed, brokerstate.UnbriefedVerdict(record), nil,
			b.beatService.CloseChild(record, true)...)
		if err == nil {
			b.runtime.RunRecorded(ctx, ids)
			record = settled
		}
	}
	return Dispatched{Record: record, Warnings: warnings}, nil
}

func (b *Service) settleChildOpeningFailure(ctx context.Context, id, failure string) (brokerstate.Record, error) {
	outcome, cancel := brokerstate.RecordContext(ctx)
	defer cancel()
	return b.Settle(outcome, id, brokerstate.StateSpawnFailed, failure, nil)
}

// dispatchDraft is the record a dispatch starts from: a Bot door's
// validated draft, or the caller's task.json with a schedule's fields.
func (b *Service) dispatchDraft(req DispatchRequest) (brokerstate.Record, error) {
	if req.Assistant != nil {
		return req.Assistant.Record, nil
	}
	record, err := b.ReadDraftAs(req.TaskID, req.Schedule != nil, req.Detached)
	if err != nil || req.Schedule == nil {
		return record, err
	}
	record.ScheduleID = req.Schedule.ID
	record.Investigation = req.Schedule.Investigation
	record.ScheduleTitle = brokerstate.Truncate(req.Schedule.Title, rootLabelLimit)
	record.ScheduleCloseTab = req.Schedule.CloseTab
	record.ScheduleArchiveConversation = req.Schedule.ArchiveConversation
	return record, nil
}

// resolveRootSession proves the declared owner is one live session on this machine.
func (b *Service) resolveRootSession(ctx context.Context, root *brokerstate.RootRef) (session.Session, error) {
	if root == nil {
		return session.Session{}, nil
	}
	s, err := b.host.TerminalFor(ctx, root.SessionID, root.Assistant)
	if err == nil {
		return s, nil
	}
	ref, ok := err.(brokerstate.Refusal)
	if !ok {
		return session.Session{}, err
	}
	const tail = " Resend from the Root's own terminal, where the conversation id is read from the environment, or " +
		"name it: `clawdline dispatch --title <title> --claims <paths> --conversation <conversation id> " +
		"--root-assistant <claude|codex|antigravity|grok>`. Do not downgrade owned work to detached polling."
	if ref.Code == "conversation_ambiguous" {
		return session.Session{}, brokerstate.Refuse(http.StatusConflict, "conversation_ambiguous",
			"More than one live process of the declared assistant proves root.session_id; no owner was selected."+tail)
	}
	return session.Session{}, brokerstate.Refuse(http.StatusUnprocessableEntity, "root_unresolved",
		"root.session_id did not resolve to one live process-bound session; completion notification, "+
			"grouping and close cascade are not guaranteed."+tail)
}

// botRoot is the running Bot agent a brief's root names: a conversation no
// live terminal proves and the Bot host has registered for a turn now.
func (b *Service) botRoot(ctx context.Context, root *brokerstate.RootRef) (brokerstate.BotCaller, bool) {
	if root == nil || !brokerstate.IsLowercaseUUID(root.SessionID) {
		return brokerstate.BotCaller{}, false
	}
	bot, ok := b.runtime.BotAgent(ctx, root.SessionID)
	if !ok || bot.Assistant == "" {
		return brokerstate.BotCaller{}, false
	}
	_, err := b.host.TerminalFor(ctx, root.SessionID, root.Assistant)
	var ref brokerstate.Refusal
	if err == nil || !errors.As(err, &ref) || ref.Code == "conversation_ambiguous" {
		return brokerstate.BotCaller{}, false
	}
	return bot, true
}

// dispatchForBotAgent hands the CLI's brief to the Bot turn's dispatch_work
// with the CLI task id as its idempotency key, so a resend is the same Bot
// command. The Bot's dispatch settings choose agent, model and timeout; the
// brief's are not used. The task id is the Bot's; the CLI's draft is removed.
func (b *Service) dispatchForBotAgent(ctx context.Context, req DispatchRequest, record brokerstate.Record, bot brokerstate.BotCaller) (Dispatched, error) {
	if bot.Dispatch == nil {
		return Dispatched{}, brokerstate.Refuse(http.StatusUnprocessableEntity, "bot_dispatch_unavailable",
			"This Bot turn has no dispatch tool, so its agent cannot dispatch; nothing was started.")
	}
	link, err := bot.Dispatch(brokerstate.HostContext(ctx), req.TaskID, record.Title, record.Instructions, record.Claims, record.Persona)
	if err != nil {
		return Dispatched{}, botsvc.BotAgentRefusal(err)
	}
	r, _, err := b.tasks.Record(ctx, link.TaskID)
	if err != nil {
		return Dispatched{}, err
	}
	if r.ID != req.TaskID {
		_ = os.RemoveAll(b.tasks.Resources.Tasks.Path(req.TaskID))
	}
	return Dispatched{Record: r, Warnings: QuotaWarnings(r.Assistant, r.AssistantQuota)}, nil
}

const claimsMissingMessage = "This task declared no claims, so nothing reserves the paths it is about to write " +
	"and no other root can be told to stay off them. Add \"claims\" to task.json — the relative paths this task " +
	"may write — or \"claims\": [] to say it writes nothing."

// labelOf is the name a person knows a task's owner by: its root's label, or
// — for a task a schedule started, which has no root — the schedule's title,
// as the Swift app labels one (`rootLabel: schedule?.title`).
func labelOf(r brokerstate.Record) any {
	switch {
	case r.Root != nil && r.Root.Label != "":
		return r.Root.Label
	case r.Root == nil && r.ScheduleTitle != "":
		return r.ScheduleTitle
	}
	return nil
}

// checkGeneration is the stale-inventory door.
//
// The refusal carries the whole inventory, so recovering from it is one round
// trip rather than two. That is not a courtesy: a caller that has to make a
// second request to learn the new receipt will race the next dispatch, and the
// receipt it reads will already be the wrong one.
func (b *Service) checkGeneration(ctx context.Context, project string, req DispatchRequest) error {
	inv, err := b.maintenance.ReadInventory(ctx, project, nil)
	if err != nil {
		// A project in no repository cannot have an inventory, and the brief's
		// own validation has a better sentence for that. Skipping here is the
		// Swift app's behaviour and it keeps one fault from wearing two names.
		return nil
	}
	if req.Offered && req.Generation == inv.Generation {
		return nil
	}
	clause := "This dispatch carried an inventory_generation this repository has moved past."
	if !req.Offered || req.Generation == "" {
		clause = "This dispatch carried no inventory_generation."
	}
	return brokerstate.RefuseRawWith(http.StatusConflict, "stale_inventory",
		clause+" GET /v1/orchestrator/inventory?project="+inv.Repository+" answers "+inv.Generation+
			"; the whole of it is in this error, so read it and resend with that value.",
		beatsvc.WithRemedy(map[string]any{
			"inventory_generation": inv.Generation,
			"inventory":            brokerstate.InventoryPayload(inv),
			"project":              inv.Repository,
		}, "stale_inventory"))
}

// PlanWorktree decides the isolated checkout — repository, base, path, branch
// — and refuses what can be refused before anything exists. It makes nothing:
// the checkout itself is the `worktree.add` effect, run after the task that
// owes it is recorded.
//
// The base commit is resolved and recorded here and never recomputed. A reader
// asking later whether this branch produced anything compares its head against
// this base; recomputing it would answer that question against a tree that has
// moved.
func (b *Service) PlanWorktree(ctx context.Context, r brokerstate.Record) (*brokerstate.Worktree, []Warning, error) {
	bad := func(msg string) (*brokerstate.Worktree, []Warning, error) {
		return nil, nil, brokerstate.Refuse(http.StatusUnprocessableEntity, "bad_task", msg)
	}
	if b == nil || b.tasks == nil || b.tasks.Resources.Git == nil {
		return bad(`isolation:"worktree" needs project_dir to be inside a Git repository.`)
	}
	git := b.tasks.Resources.Git
	repo, err := git.Toplevel(ctx, r.ProjectDir)
	if err != nil || repo == "" {
		return bad(`isolation:"worktree" needs project_dir to be inside a Git repository.`)
	}
	base, err := git.ResolveCommit(ctx, repo, "HEAD")
	if err != nil || base == "" {
		return nil, nil, brokerstate.Refuse(http.StatusConflict, "worktree_unavailable",
			"This repository has no commit to use as a worktree base.")
	}
	path := b.tasks.WorktreePath(repo, r.ID)
	if brokerstate.DirExists(path) {
		return bad("task_id cannot name a worktree branch or path.")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	branch := brokerstate.BranchName(r.ID)
	if exists, known := git.BranchExists(ctx, repo, branch); !known || exists {
		return nil, nil, brokerstate.RefuseRaw(http.StatusConflict, "worktree_unavailable",
			"The delivery branch "+branch+" already exists, or this machine could not tell whether it does.")
	}
	warnings := []Warning{}
	if dirty, known := git.Dirty(ctx, repo); known && dirty {
		warnings = append(warnings, Warning{
			Code: "dirty_worktree_base",
			Message: "The base tree has uncommitted files; the worktree starts from commit " +
				brokerstate.ShortCommit(base) + " and does not contain them.",
		})
	}
	return &brokerstate.Worktree{Repository: repo, Path: path, Branch: branch, Base: base, Head: base}, warnings, nil
}

// PlanGateWorktree pins a checker to its admitted candidate, never repository
// HEAD, and creates no branch that could later move.
func (b *Service) PlanGateWorktree(ctx context.Context, r brokerstate.Record) (*brokerstate.Worktree, []Warning, error) {
	bad := func(code, message string) (*brokerstate.Worktree, []Warning, error) {
		return nil, nil, brokerstate.Refuse(http.StatusConflict, code, message)
	}
	if r.Gate == nil {
		return bad("gate_origin_missing", "The verification checker has no immutable origin.")
	}
	if b == nil || b.tasks == nil || b.tasks.Resources.Git == nil {
		return bad("gate_repository_mismatch", "The checker project does not resolve to its frozen candidate repository.")
	}
	candidate := r.Gate.Candidate
	git := b.tasks.Resources.Git
	repo, err := git.Toplevel(ctx, r.ProjectDir)
	if err != nil || filepath.Clean(repo) != filepath.Clean(candidate.Repository) {
		return bad("gate_repository_mismatch", "The checker project does not resolve to its frozen candidate repository.")
	}
	if sourceRepo, err := git.Toplevel(ctx, candidate.Worktree); err != nil || filepath.Clean(sourceRepo) != filepath.Clean(repo) {
		return bad("gate_source_unreadable", "The frozen candidate source checkout is not readable in its repository.")
	}
	commit, err := git.ResolveCommit(ctx, repo, candidate.Commit)
	if err != nil || commit != candidate.Commit {
		return bad("gate_candidate_unresolved", "The frozen candidate commit is not the exact commit in this repository.")
	}
	tree, err := git.Tree(ctx, repo, commit)
	if err != nil || tree != candidate.Tree {
		return bad("gate_candidate_tree_mismatch", "The frozen candidate commit does not have the recorded tree.")
	}
	base, err := git.ResolveCommit(ctx, repo, r.Gate.BaseCommit)
	if err != nil || base != r.Gate.BaseCommit {
		return bad("gate_base_unresolved", "The frozen gate base is not an exact commit in this repository.")
	}
	path := b.tasks.WorktreePath(repo, r.ID)
	if brokerstate.DirExists(path) {
		return nil, nil, brokerstate.Refuse(http.StatusUnprocessableEntity, "bad_task", "task_id cannot name a worktree path.")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	return &brokerstate.Worktree{Repository: repo, Path: path, Base: candidate.Commit, Head: candidate.Commit, Detached: true}, nil, nil
}
