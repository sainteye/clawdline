package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/projects"
	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/adapters/taskdir"
	"github.com/sainteye/clawdline/internal/adapters/terminal"
	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/tmuxview"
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
	assistant  *assistantAdmission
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
	Record   Record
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
func (b *Broker) Dispatch(ctx context.Context, req DispatchRequest) (Dispatched, error) {
	if !IsTaskID(req.TaskID) {
		return Dispatched{}, refuse(http.StatusUnprocessableEntity, "bad_task",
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
	held, _, err := b.Record(ctx, req.TaskID)
	switch {
	case err == nil:
		if held.AssistantOwner != nil || req.assistant != nil {
			if req.assistant == nil {
				return Dispatched{}, assistantFailure(pa.ScopeDenied, "work_owner")
			}
			if !sameAssistantOwner(held.AssistantOwner, req.assistant.record.AssistantOwner) {
				return Dispatched{}, assistantFailure(pa.IdempotencyConflict, "work_command")
			}
		}
		return Dispatched{Record: held, Warnings: quotaWarnings(held.Assistant, held.AssistantQuota), Replayed: true}, nil
	case !isNotFound(err):
		return Dispatched{}, err
	}
	if !IsTaskSecret(req.Secret) {
		return Dispatched{}, refuse(http.StatusUnprocessableEntity, "bad_task",
			"secret must be 64 hex characters.")
	}

	record, err := b.dispatchDraft(req)
	if err != nil {
		return Dispatched{}, err
	}
	// Fixed before anything is arbitrated, so the arbitration below asks the
	// same question of this task that it asks of every live one (D21).
	record.LeaseScope = LeaseShared
	if record.Isolation == IsolationWorktree {
		record.LeaseScope = LeaseWorktree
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
	if req.assistant == nil && req.Schedule == nil && req.Respawn == nil && !req.InternalGate {
		if bot, ok := b.botRoot(ctx, record.Root); ok {
			return b.dispatchForBotAgent(ctx, req, record, bot)
		}
	}
	// The line of work it is on, decided from what the dispatch carries
	// (lines.go in the domain), so its root's to-do is made on that line in
	// the same transaction as the task.
	if err := b.bindLine(ctx, &record); err != nil {
		return Dispatched{}, err
	}
	// And, when the dispatch named a work item, that the item is one this
	// dispatch may serve: it exists, it is this project's, and it is not
	// finished (lines.go, BD-4). Refused here, before anything exists.
	if err := b.checkNamedWork(ctx, record); err != nil {
		return Dispatched{}, err
	}
	// A node of a graph is admitted only where the graph can take it now
	// (graphs.go): not running twice, not done twice, not ahead of what it
	// depends on.
	if err := b.checkGraph(ctx, record); err != nil {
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
	if req.assistant == nil {
		rootSession, err = b.resolveRootSession(ctx, record.Root)
		if err != nil {
			return Dispatched{}, err
		}
	} else if _, err = b.checkAssistantRequest(ctx, req.assistant.request); err != nil {
		return Dispatched{}, err
	}
	rootTerminal := rootSession.ID
	record.RootTerminalID = rootTerminal
	if err := b.checkSquadDispatchActor(ctx, req, record, rootTerminal); err != nil {
		return Dispatched{}, err
	}

	// The fresh root process is already resolved for admission. Bind its
	// launch before preparing a child: inventory observers run after readers
	// and may not yet have saved this conversation. No extra scan is needed.
	if b.Store != nil && rootSession.WorkflowLaunchID != "" {
		if err := b.Store.RecordWorkflowTerminal(ctx, rootSession.WorkflowLaunchID, rootTerminal); err != nil {
			return Dispatched{}, err
		}
		if err := b.Store.BindWorkflowConversation(ctx, rootSession.WorkflowLaunchID, rootTerminal, rootSession.ConversationID); err != nil {
			return Dispatched{}, err
		}
	}

	live, err := b.liveTasks(ctx)
	if err != nil {
		return Dispatched{}, err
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
	warnings := []Warning{}
	quotaDecision, quotaAdvice := b.readAssistantQuota(record.Assistant)
	record.AssistantQuota = quotaDecision
	warnings = append(warnings, quotaAdvice...)

	// Capacity, per root and per machine. Both are 429 with a retry_after,
	// because "busy" without a number sends a caller into a loop.
	children := childrenOf(live)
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
			return Dispatched{}, refuseRawWith(http.StatusTooManyRequests, "over_capacity",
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
			return Dispatched{}, refuseRawWith(http.StatusTooManyRequests, "over_capacity",
				fmt.Sprintf("All %d child slots for this session are busy; retry when one finishes.", b.maxChildren()),
				map[string]any{"retry_after": 60})
		}
	}
	if len(children) >= b.machineChildren() {
		return Dispatched{}, refuseRawWith(http.StatusTooManyRequests, "over_capacity",
			fmt.Sprintf("All %d child sessions on this machine are busy; retry when one finishes.", b.machineChildren()),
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
		shared := overlapWith(other.Lease(), record.Lease())
		if len(shared) == 0 {
			continue
		}
		sameRoot := record.Root != nil && other.Root != nil &&
			other.Root.SessionID == record.Root.SessionID
		message := fmt.Sprintf("Task %s shares claimed paths with task %s: %s.",
			record.ID, other.ID, strings.Join(sortedUnique(shared), ", "))
		if sameRoot {
			warnings = append(warnings, Warning{
				Code: "claims_overlap", Task: other.ID, Paths: sortedUnique(shared),
				Message: message, Age: other.Age(b.now()), RootKey: rootKey(other.Root),
			})
			continue
		}
		return Dispatched{}, refuseWith(http.StatusConflict, "workspace_busy",
			"Another dispatch tree has reserved a path this task claims.",
			map[string]any{
				"blocking_task":  other.ID,
				"title":          other.Title,
				"root_label":     labelOf(other),
				"created":        other.CreatedAt.Unix(),
				"conflict_paths": sortedUnique(shared),
				"retry_after":    60,
				"age_seconds":    other.Age(b.now()),
				"root_key":       rootKey(other.Root),
			})
	}
	// Missing is nil: `"claims": []` is the answer "writes nothing" (draft.go),
	// and warning about an answer teaches a root to stop giving it.
	if record.Claims == nil {
		warnings = append(warnings, Warning{Code: "claims_missing", Message: claimsMissingMessage})
	}

	// The repository this task belongs to, recorded now: an inventory read a
	// week later must not depend on the directory still existing.
	if repo, err := b.Git.Toplevel(ctx, record.ProjectDir); err == nil {
		record.Repository = repo
		// And where that repository stood, for a task that will write it in
		// place (D17). A commit this task lands has to be one it could have
		// made, and everything already under this line was there before it
		// was admitted. Unreadable stays empty: an unknown line proves
		// nothing, and the landing says so rather than guessing one.
		if record.Isolation != IsolationWorktree {
			if head, err := b.Git.ResolveCommit(ctx, repo, "HEAD"); err == nil {
				record.DispatchBase = head
			}
		}
	}

	cwd := record.ProjectDir
	var effects []store.Effect
	if record.Isolation == IsolationWorktree {
		var (
			w    *Worktree
			more []Warning
		)
		if record.Gate != nil {
			w, more, err = b.planGateWorktree(ctx, record)
		} else {
			w, more, err = b.planWorktree(ctx, record)
		}
		if err != nil {
			return Dispatched{}, err
		}
		// Made after the task is recorded, never before (G14): the checkout is
		// an effect the task's creation owes, recorded with it as intent.
		payload, _ := json.Marshal(worktreeEffect{Repository: w.Repository, Path: w.Path, Branch: w.Branch, Base: w.Base, Detached: w.Detached})
		effects = append(effects, store.Effect{Kind: EffectWorktree, Subject: record.ID, Payload: payload})
		warnings = append(warnings, more...)
		record.Worktree = w
		record.Repository = w.Repository
		// The claims hold no lease in the shared tree — the work went
		// somewhere else — and they are **kept**, unchanged, as the declared
		// write set this branch lands (D21). The first version of this broker
		// emptied them here and stored nothing in their place, while its own
		// comment and the schema both said they were kept.
		if len(record.Claims) > 0 {
			warnings = append(warnings, Warning{
				Code:  "claims_ignored_for_worktree",
				Paths: sortedUnique(record.Claims),
				Message: "Claims inside project_dir reserve nothing in the shared tree because this task uses an " +
					"isolated worktree; they are kept as its declared_writes, the set its branch lands.",
			})
		}
		source := w.Repository
		if record.Gate != nil {
			source = record.Gate.Candidate.Worktree
		}
		rel, relErr := filepath.Rel(source, record.ProjectDir)
		if relErr != nil || strings.HasPrefix(rel, "..") {
			rel = "."
		}
		cwd = filepath.Clean(filepath.Join(w.Path, rel))
	}

	// Opening a tab is a terminal write and takes a turn like every other one
	// (D22). It is taken before the record is written, so a full machine is a
	// 429 with nothing recorded, and given back the moment the tab is open —
	// the briefing that follows takes the child's own lane.
	opening := func() {}
	if b.Lanes != nil {
		release, err := b.Lanes.Acquire(ctx, "open:child:"+record.ID)
		if err != nil {
			return Dispatched{}, refuseWith(http.StatusTooManyRequests, "terminal_busy",
				"This machine already has as many terminal writes in hand as it admits; nothing was recorded or opened.",
				map[string]any{"retry_after": 5})
		}
		opening = release
	}
	defer opening()

	record.CreatedAt = b.now()
	record.Dir = b.Tasks.Path(record.ID)
	record.State = StateQueued
	record.Dispatcher = b.Store.Owner()

	// Written before anything is opened or made. From here on the task exists
	// whatever happens to this process. A create, not a save: see create.
	//
	if req.assistant != nil {
		current, err := b.checkAssistantRequest(ctx, req.assistant.request)
		if err != nil {
			return Dispatched{}, err
		}
		if filepath.Clean(current.Project.Directory) != record.ProjectDir || current.Assistant != record.Assistant || current.TimeoutMinutes != record.TimeoutMinutes {
			return Dispatched{}, assistantFailure(pa.StaleVersion, "dispatch_policy")
		}
	}
	hash := HashSecret(req.Secret)
	ids, err := b.create(ctx, record, localCredentialPrefix+hash, effects...)
	if err != nil {
		return Dispatched{}, err
	}
	refund = false
	return b.finishChildDispatch(ctx, record, cwd, req.Secret, hash, opening, warnings, ids)
}

func (b *Broker) finishChildDispatch(ctx context.Context, record Record, cwd, secret, hash string, opening func(), warnings []Warning, ids []int64) (Dispatched, error) {
	// The task is durable, so the commitment it carries is real: the item
	// this dispatch named goes onto the board now, rather than waiting for a
	// person to say a second time what the dispatch already said (BD-4).
	namedWork, done := recordContext(ctx)
	namedWorkErr := b.commitNamedWork(namedWork, record)
	done()
	if namedWorkErr != nil {
		warnings = append(warnings, Warning{Code: "work_not_placed", Task: record.ID,
			Message: "The work item this dispatch names could not be moved onto the board (" + namedWorkErr.Error() +
				"); the board's sweep makes the same change from the same facts within a tick."})
	}

	// The checkout, now that the task that owes it is durable.
	for _, res := range b.runRecorded(ctx, ids) {
		if res.state != store.EffectDone {
			settled, _ := b.settleChildOpeningFailure(ctx, record.ID, "Could not make the isolated checkout: "+res.outcome)
			return Dispatched{Record: settled, Warnings: warnings}, nil
		}
	}

	// The brief the child reads, beside the task.json the caller wrote.
	brief := record.Brief()
	brief.CredentialSHA256 = hash
	if _, err := b.Tasks.Write(brief, b.ChildBrief(record, cwd)); err != nil {
		// The caller's task.json is already there; failing to add CHILD.md is
		// still a failure to brief, and a child told to read a file that is not
		// there is worse than one that never started.
		settled, _ := b.settleChildOpeningFailure(ctx, record.ID, "Could not write CHILD.md: "+err.Error())
		return Dispatched{Record: settled, Warnings: warnings}, nil
	}
	// The durable task, not the caller's request, owns its tab and briefing:
	// a caller that hung up once left `spawn_failed` "context canceled" beside
	// an open tab. A resend of the same task id replays this record.
	spawnCtx, spawnDone := effectContext(ctx)
	defer spawnDone()
	spawned := b.spawnWithGoCache(spawnCtx, record, cwd, secret, opening)
	if spawned.State == StateSpawnFailed {
		settled, _ := b.settleChildOpeningFailure(ctx, record.ID, spawned.SpawnError)
		return Dispatched{Record: settled, Warnings: warnings}, nil
	}
	// What the spawn learned is applied to the record as it is **now**. The
	// beat may already have moved it on — a progress note proves `briefed`
	// while this request was still typing — and writing this copy back whole
	// would put `spawning` over that proof.
	outcome, cancel := recordContext(ctx)
	defer cancel()
	record, err := b.mutate(outcome, record.ID, "task.spawned", func(r *Record) error {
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
		if r.State == StateQueued {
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
	if record.Unbriefed && record.State == StateSpawning {
		settled, ids, err := b.settle(outcome, record.ID, StateSpawnFailed, unbriefedVerdict(record), nil,
			b.closeChild(record, true)...)
		if err == nil {
			b.runRecorded(ctx, ids)
			record = settled
		}
	}
	return Dispatched{Record: record, Warnings: warnings}, nil
}

func (b *Broker) settleChildOpeningFailure(ctx context.Context, id, failure string) (Record, error) {
	outcome, cancel := recordContext(ctx)
	defer cancel()
	return b.Settle(outcome, id, StateSpawnFailed, failure, nil)
}

// dispatchDraft is the record a dispatch starts from: a Bot door's
// validated draft, or the caller's task.json with a schedule's fields.
func (b *Broker) dispatchDraft(req DispatchRequest) (Record, error) {
	if req.assistant != nil {
		return req.assistant.record, nil
	}
	record, err := b.readDraftAs(req.TaskID, req.Schedule != nil, req.Detached)
	if err != nil || req.Schedule == nil {
		return record, err
	}
	record.ScheduleID = req.Schedule.ID
	record.Investigation = req.Schedule.Investigation
	record.ScheduleTitle = truncate(req.Schedule.Title, rootLabelLimit)
	record.ScheduleCloseTab = req.Schedule.CloseTab
	record.ScheduleArchiveConversation = req.Schedule.ArchiveConversation
	return record, nil
}

func (b *Broker) resolveRoot(ctx context.Context, root *RootRef) (string, error) {
	row, err := b.resolveRootSession(ctx, root)
	return row.ID, err
}

// resolveRootSession proves the declared owner is one live session on this machine.
func (b *Broker) resolveRootSession(ctx context.Context, root *RootRef) (session.Session, error) {
	if root == nil {
		return session.Session{}, nil
	}
	s, err := b.terminalFor(ctx, root.SessionID, root.Assistant)
	if err == nil {
		return s, nil
	}
	ref, ok := err.(Refusal)
	if !ok {
		return session.Session{}, err
	}
	const tail = " Resend from the Root's own terminal, where the conversation id is read from the environment, or " +
		"name it: `clawdline dispatch --title <title> --claims <paths> --conversation <conversation id> " +
		"--root-assistant <claude|codex|antigravity|grok>`. Do not downgrade owned work to detached polling."
	if ref.Code == "conversation_ambiguous" {
		return session.Session{}, refuse(http.StatusConflict, "conversation_ambiguous",
			"More than one live process of the declared assistant proves root.session_id; no owner was selected."+tail)
	}
	return session.Session{}, refuse(http.StatusUnprocessableEntity, "root_unresolved",
		"root.session_id did not resolve to one live process-bound session; completion notification, "+
			"grouping and close cascade are not guaranteed."+tail)
}

// botRoot is the running Bot agent a brief's root names: a conversation no
// live terminal proves and the Bot host has registered for a turn now.
func (b *Broker) botRoot(ctx context.Context, root *RootRef) (BotCaller, bool) {
	if root == nil || b.BotAgent == nil || !isLowercaseUUID(root.SessionID) {
		return BotCaller{}, false
	}
	bot, ok := b.BotAgent(ctx, root.SessionID)
	if !ok || bot.Assistant == "" {
		return BotCaller{}, false
	}
	_, err := b.terminalFor(ctx, root.SessionID, root.Assistant)
	var ref Refusal
	if err == nil || !errors.As(err, &ref) || ref.Code == "conversation_ambiguous" {
		return BotCaller{}, false
	}
	return bot, true
}

// dispatchForBotAgent hands the CLI's brief to the Bot turn's dispatch_work
// with the CLI task id as its idempotency key, so a resend is the same Bot
// command. The Bot's dispatch settings choose agent, model and timeout; the
// brief's are not used. The task id is the Bot's; the CLI's draft is removed.
func (b *Broker) dispatchForBotAgent(ctx context.Context, req DispatchRequest, record Record, bot BotCaller) (Dispatched, error) {
	if bot.Dispatch == nil {
		return Dispatched{}, refuse(http.StatusUnprocessableEntity, "bot_dispatch_unavailable",
			"This Bot turn has no dispatch tool, so its agent cannot dispatch; nothing was started.")
	}
	link, err := bot.Dispatch(ctx, req.TaskID, record.Title, record.Instructions, record.Claims, record.Persona)
	if err != nil {
		return Dispatched{}, botAgentRefusal(err)
	}
	r, _, err := b.Record(ctx, link.TaskID)
	if err != nil {
		return Dispatched{}, err
	}
	if r.ID != req.TaskID {
		_ = os.RemoveAll(b.Tasks.Path(req.TaskID))
	}
	return Dispatched{Record: r, Warnings: quotaWarnings(r.Assistant, r.AssistantQuota)}, nil
}

// botAgentRefusal says a Bot admission's answer as a broker refusal, so the
// CLI prints a code and the route logs it. A turn that is over is its own
// code: the agent's command outlived the turn that may act as the Bot.
func botAgentRefusal(err error) error {
	var ref Refusal
	if errors.As(err, &ref) {
		return ref
	}
	var f *pa.Failure
	if !errors.As(err, &f) {
		return err
	}
	switch f.Code {
	case pa.Revoked, pa.StaleGeneration, pa.StaleVersion:
		return refuse(http.StatusConflict, "bot_turn_ended",
			"The Bot turn this agent ran under has ended, so it no longer acts as the Bot; nothing was started.")
	case pa.CapacityFull:
		return refuseWith(http.StatusTooManyRequests, "over_capacity",
			"All child slots for this Bot are busy; retry when one finishes.", map[string]any{"retry_after": max(f.RetryAfterSeconds, 60)})
	}
	return refuseRaw(http.StatusForbidden, "bot_dispatch_refused",
		"The Bot's dispatch refused this: "+string(f.Code)+" ("+f.Field+"); nothing was started.")
}

const claimsMissingMessage = "This task declared no claims, so nothing reserves the paths it is about to write " +
	"and no other root can be told to stay off them. Add \"claims\" to task.json — the relative paths this task " +
	"may write — or \"claims\": [] to say it writes nothing."

// labelOf is the name a person knows a task's owner by: its root's label, or
// — for a task a schedule started, which has no root — the schedule's title,
// as the Swift app labels one (`rootLabel: schedule?.title`).
func labelOf(r Record) any {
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
func (b *Broker) checkGeneration(ctx context.Context, project string, req DispatchRequest) error {
	inv, err := b.ReadInventory(ctx, project, nil)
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
	return refuseRawWith(http.StatusConflict, "stale_inventory",
		clause+" GET /v1/orchestrator/inventory?project="+inv.Repository+" answers "+inv.Generation+
			"; the whole of it is in this error, so read it and resend with that value.",
		withRemedy(map[string]any{
			"inventory_generation": inv.Generation,
			"inventory":            InventoryPayload(inv),
			"project":              inv.Repository,
		}, "stale_inventory"))
}

// planWorktree decides the isolated checkout — repository, base, path, branch
// — and refuses what can be refused before anything exists. It makes nothing:
// the checkout itself is the `worktree.add` effect, run after the task that
// owes it is recorded.
//
// The base commit is resolved and recorded here and never recomputed. A reader
// asking later whether this branch produced anything compares its head against
// this base; recomputing it would answer that question against a tree that has
// moved.
func (b *Broker) planWorktree(ctx context.Context, r Record) (*Worktree, []Warning, error) {
	bad := func(msg string) (*Worktree, []Warning, error) {
		return nil, nil, refuse(http.StatusUnprocessableEntity, "bad_task", msg)
	}
	repo, err := b.Git.Toplevel(ctx, r.ProjectDir)
	if err != nil || repo == "" {
		return bad(`isolation:"worktree" needs project_dir to be inside a Git repository.`)
	}
	base, err := b.Git.ResolveCommit(ctx, repo, "HEAD")
	if err != nil || base == "" {
		return nil, nil, refuse(http.StatusConflict, "worktree_unavailable",
			"This repository has no commit to use as a worktree base.")
	}
	path := b.worktreePath(repo, r.ID)
	if dirExists(path) {
		return bad("task_id cannot name a worktree branch or path.")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	branch := BranchName(r.ID)
	if exists, known := b.Git.BranchExists(ctx, repo, branch); !known || exists {
		return nil, nil, refuseRaw(http.StatusConflict, "worktree_unavailable",
			"The delivery branch "+branch+" already exists, or this machine could not tell whether it does.")
	}
	warnings := []Warning{}
	if dirty, known := b.Git.Dirty(ctx, repo); known && dirty {
		warnings = append(warnings, Warning{
			Code: "dirty_worktree_base",
			Message: "The base tree has uncommitted files; the worktree starts from commit " +
				shortCommit(base) + " and does not contain them.",
		})
	}
	return &Worktree{Repository: repo, Path: path, Branch: branch, Base: base, Head: base}, warnings, nil
}

// planGateWorktree pins a checker to its admitted candidate, never repository
// HEAD, and creates no branch that could later move.
func (b *Broker) planGateWorktree(ctx context.Context, r Record) (*Worktree, []Warning, error) {
	bad := func(code, message string) (*Worktree, []Warning, error) {
		return nil, nil, refuse(http.StatusConflict, code, message)
	}
	if r.Gate == nil {
		return bad("gate_origin_missing", "The verification checker has no immutable origin.")
	}
	candidate := r.Gate.Candidate
	repo, err := b.Git.Toplevel(ctx, r.ProjectDir)
	if err != nil || filepath.Clean(repo) != filepath.Clean(candidate.Repository) {
		return bad("gate_repository_mismatch", "The checker project does not resolve to its frozen candidate repository.")
	}
	if sourceRepo, err := b.Git.Toplevel(ctx, candidate.Worktree); err != nil || filepath.Clean(sourceRepo) != filepath.Clean(repo) {
		return bad("gate_source_unreadable", "The frozen candidate source checkout is not readable in its repository.")
	}
	commit, err := b.Git.ResolveCommit(ctx, repo, candidate.Commit)
	if err != nil || commit != candidate.Commit {
		return bad("gate_candidate_unresolved", "The frozen candidate commit is not the exact commit in this repository.")
	}
	tree, err := b.Git.Tree(ctx, repo, commit)
	if err != nil || tree != candidate.Tree {
		return bad("gate_candidate_tree_mismatch", "The frozen candidate commit does not have the recorded tree.")
	}
	base, err := b.Git.ResolveCommit(ctx, repo, r.Gate.BaseCommit)
	if err != nil || base != r.Gate.BaseCommit {
		return bad("gate_base_unresolved", "The frozen gate base is not an exact commit in this repository.")
	}
	path := b.worktreePath(repo, r.ID)
	if dirExists(path) {
		return nil, nil, refuse(http.StatusUnprocessableEntity, "bad_task", "task_id cannot name a worktree path.")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, nil, err
	}
	return &Worktree{Repository: repo, Path: path, Base: candidate.Commit, Head: candidate.Commit, Detached: true}, nil, nil
}

func shortCommit(v string) string {
	if len(v) > 7 {
		return v[:7]
	}
	return v
}

// spawn opens the child's tab and types the one line that briefs it.
//
// The answer is always a record: a tab that would not open is `spawn_failed`
// with the terminal's own sentence, not an error thrown back at the dispatcher.
// The dispatch succeeded — the task exists and is recorded — and what failed is
// the machine's ability to put a session in front of it, which is a fact about
// the task rather than about the request.
func (b *Broker) spawn(ctx context.Context, r Record, cwd, secret string, opened func()) Record {
	defer opened()
	if err := b.prepareChildTaskFiles(ctx, r, secret); err != nil {
		r.State, r.SpawnError, r.FinishedAt = StateSpawnFailed, err.Error(), b.now()
		return r
	}
	if r.Model == "" && b.DefaultModel != nil {
		r.Model = b.DefaultModel(r.Assistant)
	}
	if (r.Assistant == projects.AssistantCodex || r.Assistant == projects.AssistantAntigravity) && r.ReasoningEffort == "" && b.DefaultReasoningEffort != nil {
		r.ReasoningEffort = b.DefaultReasoningEffort(r.Assistant)
	}
	if projects.OwnedAssistant(r.Assistant) {
		return b.spawnOwnedChild(ctx, r, cwd, opened)
	}
	preflightPersona := r.Persona
	if b.ResolveSquadSnapshot != nil && r.Persona != "" {
		preflightPersona = ""
	}
	memory := b.memoryFor(cwd)
	parent := ""
	if r.Root != nil {
		parent = r.Root.SessionID
	}
	preparedWorkflow, err := b.prepareWorkflowForAudience(ctx, cwd, parent, RecordAudience(r))
	if err != nil {
		r.State = StateSpawnFailed
		r.SpawnError = err.Error()
		r.FinishedAt = b.now()
		return r
	}
	workflowOpened := false
	defer func() {
		if !workflowOpened {
			preparedWorkflow.Fail(ctx)
		}
	}()
	integrations := ""
	if b.PrepareWorkflowForAudience != nil || b.PrepareWorkflow != nil {
		integrations = preparedWorkflow.Text
	} else {
		integrations, err = b.integrationInstructions(ctx, cwd)
	}
	if err != nil {
		r.State, r.SpawnError, r.FinishedAt = StateSpawnFailed, err.Error(), b.now()
		return r
	}
	taskRoot, claudeTaskDir := b.childLaunchDirectories(r)
	request := projects.LaunchRequest{
		Audience:    RecordAudience(r),
		ProjectRoot: cwd,
		Assistant:   r.Assistant,
		Model:       r.Model,
		// Revalidate the selected provider's vocabulary at the command-line
		// boundary, including defaults read after brief admission.
		ReasoningEffort:           r.ReasoningEffort,
		Language:                  b.SessionLanguage(r.Assistant),
		ClaudeAdditionalDirectory: claudeTaskDir,
		// Admitted by name with the brief, and admitted again here for the
		// reason the effort is.
		Persona:                 preflightPersona,
		PersonaDir:              b.PersonaDir(),
		Memory:                  memory,
		IntegrationInstructions: integrations,
	}
	launch, err := projects.Admit(request)
	if err != nil {
		r.State = StateSpawnFailed
		r.SpawnError = err.Error()
		r.FinishedAt = b.now()
		return r
	}
	prepared, err := b.prepareSquadLaunch(ctx, r.Persona, cwd, r.Claims)
	if err != nil {
		r.State = StateSpawnFailed
		r.SpawnError = err.Error()
		r.FinishedAt = b.now()
		return r
	}
	if prepared.files.PromptPath != "" {
		request.Persona = r.Persona
		request.PersonaDir = ""
		request.SquadPromptPath = prepared.files.PromptPath
		launch, err = projects.Admit(request)
		if err != nil {
			_ = b.Store.FailSquadLaunch(ctx, prepared.launch.ID)
			r.State = StateSpawnFailed
			r.SpawnError = err.Error()
			r.FinishedAt = b.now()
			return r
		}
	}
	// A schedule's run works in the project folder the person set the
	// schedule up for, and Claude Code asks whether to trust a folder it has
	// never been told about before it draws a composer. Unanswered, that
	// dialog is all the briefing ever sees: a daily schedule in a project
	// nobody had opened Claude Code in ended spawn_failed ("the child is
	// showing a dialog") at its first run, and pressing Run did the same. The person
	// decided (2026-09-26) that a schedule they made answers the question for
	// its folder, as asking for a new Session does (openSession). Only a
	// scheduled run, and never a disposable worktree; a task a session
	// dispatched is not the person's answer. A folder that could not be
	// recorded still opens, and the briefing reports the dialog as before.
	if launch.Assistant == projects.AssistantClaude && r.ScheduleID != "" && r.Worktree == nil &&
		b.TrustClaudeProject != nil {
		if err := b.TrustClaudeProject(cwd); err != nil {
			log.Printf("broker: %s was not recorded as a folder Claude Code trusts: %v", cwd, err)
		}
	}
	r.AutoCompactWindow = b.autoCompactFor(r.Assistant, r.AutoCompactRequested)
	var launchEnv []string
	if prepared.files.PromptPath != "" {
		launchEnv = append(launchEnv, prepared.files.PrivateEnv())
	}
	command := preparedWorkflow.Wrap(shellCommandWithExecutable(launch, r, taskRoot, cwd, b.taskExecutable(), launchEnv...))
	line := "cd " + projects.ShellQuoted(cwd) + " && " + command

	// The same decision the dispatch was admitted on (capability.go), read
	// again: the facts may have moved since.
	plan := b.planChild(ctx)
	var (
		terminalID string
		backend    string
		openErr    error
	)
	if err := outside(); err != nil {
		if prepared.launch.ID != "" {
			_ = b.Store.FailSquadLaunch(ctx, prepared.launch.ID)
		}
		opened()
		r.State = StateSpawnFailed
		r.SpawnError = err.Error()
		r.FinishedAt = b.now()
		return r
	}
	switch plan.kind {
	case projects.PlanITerm:
		terminalID, openErr = b.Launcher.NewITermTab(ctx, line)
		backend = "iterm"
	case projects.PlanTmux, projects.PlanTmuxDetached:
		// A **new detached session per child**, never a window on whichever
		// session tmux happens to have used last. `new-window` with no target
		// lands in the most recently used session, which on this machine is one
		// somebody is working in — a broker that can put a child in front of
		// your keyboard is a broker that can take it. This is the tmux
		// equivalent of the iTerm tab above: its own place, named after the
		// task, easy to find and easy to close.
		terminalID, openErr = b.Launcher.NewTmuxSession(ctx, cwd, ChildSessionName(r.ID), command)
		backend = "tmux"
	case projects.PlanITermTmux:
		// The same session as above, and an iTerm2 tab that shows it. The
		// child is the pane: its screen is read, its briefing typed and its
		// close made through tmux, never through the tab.
		var viewed tmuxview.Opened
		viewed, openErr = tmuxview.Open(ctx, b.Launcher, cwd, ChildSessionName(r.ID), command)
		terminalID, backend = viewed.PaneID, tmuxview.Backend
	default:
		openErr = terminal.Failure{Message: plan.failure(runtime.GOOS)}
	}
	// The tab is open, or will not be: the opening's turn ends here.
	opened()
	if openErr != nil {
		if prepared.launch.ID != "" {
			_ = b.Store.FailSquadLaunch(ctx, prepared.launch.ID)
		}
		r.State = StateSpawnFailed
		r.SpawnError = openErr.Error()
		r.FinishedAt = b.now()
		return r
	}
	b.recordSquadTerminal(ctx, prepared, terminalID)
	workflowOpened = true
	if err := preparedWorkflow.Record(ctx, terminalID); err != nil {
		log.Printf("workflow terminal binding pending recovery: %v", err)
	}

	r.ChildTerminalID = terminalID
	r.ChildBackend = backend
	r.SpawnedAt = b.now()
	r.State = StateSpawning

	// The composer needs the assistant to have drawn one before it can be
	// typed into. Waiting here rather than in the watch beat keeps the whole
	// spawn in one place; the beat's own 4-minute clock is the backstop.
	err = b.brief(ctx, r)
	r.Briefing = briefingStages(err, b.now())
	if err != nil {
		// A dialog is not a failure to brief yet: the tab stays open for a
		// person to answer it, and the beat types the briefing once the
		// composer is up (dialog.go). Nothing was typed.
		var waiting awaitingDialog
		if errors.As(err, &waiting) {
			r.AwaitingDialogSince = b.now()
			return r
		}
		// A briefing whose typing may have landed is not `spawn_failed`: the
		// keystrokes may be in the child, and the beat decides that with
		// evidence. One that was never typed — never tried, or refused before
		// its first byte every time — is decided already: Dispatch settles it.
		r.SpawnError = spawnErrorOf(err)
		var never unbriefed
		r.Unbriefed = errors.As(err, &never)
	}
	return r
}

func (b *Broker) prepareChildTaskFiles(ctx context.Context, r Record, secret string) error {
	if r.Dir != "" {
		if err := b.Tasks.WriteCredential(r.ID, secret); err != nil {
			return credentialUnavailable()
		}
	}
	if r.Gate == nil {
		return nil
	}
	// Seal the checker's task directory after creating its credential.
	if err := b.prepareGateReadonly(r); err != nil {
		return fmt.Errorf("Could not make the verification checker read-only: %w", err)
	}
	if err := b.registerGateGoCache(ctx, r); err != nil {
		return fmt.Errorf("Could not register the verification checker Go cache: %w", err)
	}
	return nil
}

// unbriefed is brief giving up without ever having typed the line. It is the
// one failure to brief that is a fact rather than a reading.
type unbriefed struct{ why error }

func (u unbriefed) Error() string { return u.why.Error() }
func (u unbriefed) Unwrap() error { return u.why }

// unbriefedVerdict is the sentence a task that was never briefed ends with.
// It carries the briefing's own reason, because "passed its timeout" — what
// such a task used to end with, twelve minutes later — named nothing that
// went wrong.
func unbriefedVerdict(r Record) string {
	why := r.SpawnError
	if why == "" {
		why = "the child session did not reach a prompt"
	}
	return "The briefing was never typed into the child's tab (" + why + "). Dispatch it again."
}

// ChildSessionName is the tmux session one child is given.
//
// Deliberately not "clawdline": that is the Swift app's name, and on this
// machine it is a session with twenty-five windows somebody is working in.
func ChildSessionName(taskID string) string {
	short := taskID
	if len(short) > 8 {
		short = short[:8]
	}
	return "clawdline-task-" + short
}

// shellCommand is the one line the child's shell runs.
func shellCommand(l projects.Launch, r Record, taskRoot, cwd string) string {
	return shellCommandWithExecutable(l, r, taskRoot, cwd, "")
}

func shellCommandWithExecutable(l projects.Launch, r Record, taskRoot, cwd, taskExecutable string, launchEnv ...string) string {
	args := append([]string{}, l.Arguments...)
	if taskRoot != "" && r.Gate == nil && r.Kind != TaskKindSupportAnswer && l.Assistant != projects.AssistantAntigravity {
		args = append(args, "--add-dir", projects.ShellQuoted(taskRoot))
	}
	args = append(args, permissionArgs(r, taskRoot, cwd, taskExecutable)...)
	args = append(args, trustArgs(r.Assistant, cwd)...)
	args = append(args, projects.UpdateCheckArgs(r.Assistant)...)
	// The window was decided for this record at spawn; a Codex record never
	// has one, and the assistant is checked here again because this line is
	// the gate between a record and what a machine executes.
	var set []string
	if r.Kind == TaskKindSupportAnswer {
		set = append(set, "CODEX_HOME="+projects.ShellQuoted(filepath.Join(cwd, ".codex-runtime")))
	}
	if l.Assistant == projects.AssistantClaude {
		set = autoCompactEnv(r.AutoCompactWindow)
	}
	if r.Gate != nil {
		root := filepath.Join(r.Dir, "work")
		q := func(name, value string) string { return name + "=" + projects.ShellQuoted(value) }
		set = append(set,
			q("CLAWDLINE_GATE_BUILD_DIR", filepath.Join(root, "build")),
			q("CLAWDLINE_GATE_CACHE_DIR", filepath.Join(root, "cache")),
			q("CLAWDLINE_GATE_TMP_DIR", filepath.Join(root, "tmp")),
			q("TMPDIR", filepath.Join(root, "tmp")),
			q("GOCACHE", filepath.Join(root, "cache")),
			q("GOMODCACHE", filepath.Join(root, "cache", "go-mod")),
			q("XDG_CACHE_HOME", filepath.Join(root, "cache")),
			q("npm_config_cache", filepath.Join(root, "cache", "npm")),
			q("CARGO_TARGET_DIR", filepath.Join(root, "build")))
	} else if r.SharedGoCache != nil {
		build := r.SharedGoCache.BuildPath
		set = append(set, "GOCACHE="+projects.ShellQuoted(build),
			"GOMODCACHE="+projects.ShellQuoted(filepath.Join(filepath.Dir(build), "go-mod")))
	}
	set = append(set, launchEnv...)
	if l.Assistant == projects.AssistantAntigravity {
		l.Arguments = args
		return l.ShellCommandWithEnv(set)
	}
	return envPrefix(l.Assistant, set) + strings.Join(append([]string{l.Assistant}, args...), " ")
}

// Claude Code 2.1.326 and later ask for workspace trust on --add-dir, which
// can also load configuration from that directory. This task's directory only
// supplies files, so pass it as a per-launch additionalDirectories setting.
// Leave other or redirected directories to Claude Code's trust dialog.
func (b *Broker) claudeTaskDirectory(id string) string {
	if !filepath.IsAbs(b.Dir) || b.Tasks.Dir != taskdir.New(b.Dir).Dir {
		return ""
	}
	state, err := filepath.EvalSymlinks(b.Dir)
	if err != nil {
		return ""
	}
	root := taskdir.New(state)
	for _, dir := range []string{root.Dir, root.Path(id)} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return ""
		}
	}
	return root.Path(id)
}

func (b *Broker) childLaunchDirectories(r Record) (addDir, settingsDir string) {
	if r.Assistant != projects.AssistantClaude || r.Gate != nil || r.Kind == TaskKindSupportAnswer {
		return b.Tasks.Dir, ""
	}
	if dir := b.claudeTaskDirectory(r.ID); dir != "" {
		return "", dir
	}
	return b.Tasks.Path(r.ID), ""
}

// permissionArgs is the ceiling the dispatcher asked for, spelled the way each
// CLI spells it.
func permissionArgs(r Record, taskRoot, cwd, taskExecutable string) []string {
	if r.Kind == TaskKindSupportAnswer {
		return supportPermissionArgs(r, cwd, taskExecutable)
	}
	if r.Gate != nil {
		if r.Assistant == "codex" {
			return gatePermissionArgs(r, cwd, taskExecutable)
		}
		return nil
	}
	switch r.Assistant {
	case "claude":
		switch r.PermissionMode {
		case "auto":
			return []string{"--permission-mode", "auto"}
		case "edits":
			return []string{"--permission-mode", "acceptEdits"}
		case "full":
			return []string{"--permission-mode", "bypassPermissions"}
		}
	case "codex":
		switch r.PermissionMode {
		case "edits":
			if profile := workspaceProfileArgs(r, taskRoot, cwd, false); profile != nil {
				return append(profile, "--ask-for-approval", "on-request")
			}
			return []string{"--ask-for-approval", "on-request", "--sandbox", "workspace-write"}
		case "full":
			// Keep automatic execution and the workspace boundary, but let a
			// sandboxed browser launch request review. Never prevents the
			// request itself, so the reviewer cannot authorize even a launch
			// the person explicitly asked this task to perform.
			approval := []string{"--ask-for-approval", "on-request", "-c",
				projects.ShellQuoted(`approvals_reviewer="auto_review"`)}
			if profile := workspaceProfileArgs(r, taskRoot, cwd, true); profile != nil {
				return append(profile, approval...)
			}
			return append(approval, "--sandbox", "workspace-write",
				"-c", "sandbox_workspace_write.network_access=true")
		}
	}
	return nil
}

// workspaceProfileArgs is workspace-write with the repository's own metadata
// writable.
//
// Codex's workspace sandbox keeps a workspace root's git metadata read-only,
// so a child could edit the files it was dispatched to change and then fail on
// `.git/index.lock: Operation not permitted` the moment it staged them. It
// follows a worktree's `.git` file, too: for a worktree child the protected
// metadata is the checkout's own gitdir (`<repo>/.git/worktrees/<name>`) and
// the common directory beside it. The documented way to lift that one rule is
// a permission profile that extends `:workspace` and names the paths, the more
// specific entry winning; everything else `:workspace` protects stays as it
// was.
//
// The metadata paths depend on whether the task owns a linked worktree and
// whether the platform can grant a file-level write (see codexGitWritePaths).
//
// The launch does not use --strict-config. It refuses the person's whole
// config.toml for any key that Codex version does not know: 0.161.0 stopped on
// `use_linux_sandbox_bwrap` before drawing a composer, so no edits child ever
// started there. Instead a `-c sandbox_mode="workspace-write"` (with the
// legacy network switch for full) is the fallback a Codex that cannot read the
// profile lands on, rather than the file's own sandbox_mode. On 0.161.0,
// `/status` read "Profile clawdline-workspace" with that fallback present; the
// `--sandbox` flag, by contrast, replaced the profile ("Custom"), so it is not
// used.
func workspaceProfileArgs(r Record, taskRoot, cwd string, network bool) []string {
	writable := codexGitWritePaths(r, cwd)
	if len(writable) == 0 {
		return nil
	}
	if taskRoot != "" && filepath.IsAbs(taskRoot) {
		// --add-dir already names it; the profile says so too rather than
		// depend on the two spellings composing.
		writable = append(writable, taskRoot)
	}
	if r.SharedGoCache != nil {
		build := r.SharedGoCache.BuildPath
		writable = append(writable, build, filepath.Join(filepath.Dir(build), "go-mod"))
	}
	entries := make([]string, 0, len(writable))
	for _, path := range writable {
		entries = append(entries, strconv.Quote(path)+"="+strconv.Quote("write"))
	}
	profile := "clawdline-workspace"
	config := []string{
		"default_permissions=" + strconv.Quote(profile),
		"permissions." + profile + ".extends=" + strconv.Quote(":workspace"),
		"permissions." + profile + ".filesystem={" + strings.Join(entries, ",") + "}",
	}
	config = append(config, "sandbox_mode="+strconv.Quote("workspace-write"))
	if network {
		// The legacy full mode's sandbox_workspace_write.network_access=true,
		// once for the profile and once for the fallback.
		config = append(config, "permissions."+profile+".network.enabled=true",
			"sandbox_workspace_write.network_access=true")
	}
	args := make([]string, 0, 2*len(config))
	for _, value := range config {
		args = append(args, "-c", projects.ShellQuoted(value))
	}
	return args
}

func codexGitWritePaths(r Record, cwd string) []string {
	if !filepath.IsAbs(r.Repository) {
		return nil
	}
	metadata := filepath.Join(r.Repository, ".git")
	if info, err := os.Lstat(metadata); err != nil || !info.IsDir() {
		return nil
	}
	w := r.Worktree
	if w == nil {
		paths := []string{metadata}
		if gitdir := worktreeGitdir(cwd, metadata); gitdir != "" {
			paths = append(paths, gitdir)
		}
		return paths
	}
	if w.Detached || !IsTaskID(r.ID) || w.Branch != BranchName(r.ID) {
		return nil
	}
	// The launch can start below the worktree root, where there is no .git file.
	gitdir := worktreeGitdir(w.Path, metadata)
	if gitdir == "" {
		return nil
	}
	refName := "refs/heads/" + w.Branch
	head, err := os.ReadFile(filepath.Join(gitdir, "HEAD"))
	if err != nil || strings.TrimSpace(string(head)) != "ref: "+refName {
		return nil
	}
	if runtime.GOOS != "darwin" {
		// Preserve the existing directory profile. Codex 0.166.0 on Linux
		// treats a writable file as a mount root, failing before Git runs.
		return []string{metadata, gitdir}
	}
	return macOSWorktreeGitPaths(metadata, gitdir, filepath.FromSlash(refName))
}

func macOSWorktreeGitPaths(metadata, gitdir, refName string) []string {
	objects := filepath.Join(metadata, "objects")
	ref := filepath.Join(metadata, refName)
	reflog := filepath.Join(metadata, "logs", refName)
	for _, dir := range []string{gitdir, objects, filepath.Dir(ref)} {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || resolved != dir {
			return nil
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return nil
		}
	}
	// A loose ref is replaced atomically by renaming its adjacent lock.
	paths := []string{gitdir, objects, ref, ref + ".lock"}
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(reflog)); err == nil && resolved == filepath.Dir(reflog) {
		paths = append(paths, reflog)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	for _, path := range paths[2:] {
		info, err := os.Lstat(path)
		if !errors.Is(err, os.ErrNotExist) && (err != nil || !info.Mode().IsRegular()) {
			return nil
		}
	}
	return paths
}

// worktreeGitdir is the gitdir a linked worktree's `.git` file names, when it
// is a directory under metadata/worktrees; anything else is "".
func worktreeGitdir(cwd, metadata string) string {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(cwd, ".git"))
	if err != nil {
		return ""
	}
	line, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return ""
	}
	gitdir := strings.TrimSpace(line)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(cwd, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	rel, err := filepath.Rel(filepath.Join(metadata, "worktrees"), gitdir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.ContainsRune(rel, filepath.Separator) {
		return ""
	}
	if info, err := os.Lstat(gitdir); err != nil || !info.IsDir() {
		return ""
	}
	return gitdir
}

// gatePermissionArgs gives the checker a closed capability set. Codex's
// legacy read-only sandbox cannot be extended with --add-dir: writable roots
// only extend workspace-write. A custom permission profile instead starts at
// Codex's minimal runtime, then grants the immutable checkout, this one task,
// its repository metadata and the exact receipt executable read access. The
// three broker-owned scratch directories are the only writable paths.
// --strict-config makes an unsupported or malformed profile stop the launch
// instead of silently falling back to broader ambient settings.
func gatePermissionArgs(r Record, cwd, taskExecutable string) []string {
	root := filepath.Join(r.Dir, "work")
	if taskExecutable == "" {
		if self, err := os.Executable(); err == nil {
			taskExecutable = self
			if resolved, err := filepath.EvalSymlinks(self); err == nil {
				taskExecutable = resolved
			}
		}
	}
	repositoryMetadata := ""
	if r.Repository != "" {
		repositoryMetadata = filepath.Join(r.Repository, ".git")
	}
	readRoots := []string{":minimal", cwd, r.Dir, repositoryMetadata, taskExecutable}
	entries := make([]string, 0, len(readRoots)+3)
	seen := map[string]bool{}
	for _, path := range readRoots {
		if path == "" || (path != ":minimal" && !filepath.IsAbs(path)) || seen[path] {
			continue
		}
		seen[path] = true
		entries = append(entries, strconv.Quote(path)+"="+strconv.Quote("read"))
	}
	for _, name := range []string{"build", "cache", "tmp"} {
		path := filepath.Join(root, name)
		entries = append(entries, strconv.Quote(path)+"="+strconv.Quote("write"))
	}
	profile := "clawdline-gate"
	config := []string{
		"default_permissions=" + strconv.Quote(profile),
		"permissions." + profile + ".filesystem={" + strings.Join(entries, ",") + "}",
		// The child needs only the loopback receipt routes. The proxy is part
		// of the boundary: network.enabled without it would allow every host.
		"features.network_proxy=true",
		"permissions." + profile + ".network.enabled=true",
		"permissions." + profile + `.network.domains={"127.0.0.1"="allow","localhost"="allow"}`,
	}
	args := []string{"--strict-config"}
	for _, value := range config {
		args = append(args, "--config", projects.ShellQuoted(value))
	}
	return append(args, "--ask-for-approval", "never")
}

// trustArgs says, for this one run only, that the directory the child is
// opened in is one to work in.
//
// Codex asks before it will work anywhere it has not been told about —
//
//	Do you trust the contents of this directory? …
//	› 1. Yes, continue
//	  2. No, quit
//
// — and it asks on the first screen, before it draws a composer. A child's cwd
// is a checkout this broker made minutes ago, or the project directory the
// dispatcher named, so that question is new every time and no Codex child ever
// got past it: the dialog sat there for the whole 90 seconds and the task was
// recorded as one that never reached a prompt.
//
// The answer is not to press 1. That is exactly the keystroke composer.go
// exists to refuse, and the option under the highlight is somebody's decision
// about somebody's files. It is to not raise the question: the directory was
// named by the dispatch, so the launch carries the answer for that one path and
// nothing else.
//
// `-c` overrides in memory and writes nothing, which is the point — answering
// the dialog by hand records the path in the person's `~/.codex/config.toml`
// for ever, and a broker that dispatches fifty children would fill it with
// worktrees that no longer exist. The whole `projects` table is replaced rather
// than one key added, because a dotted path cannot hold a directory: `-c
// projects."/a/b".trust_level=trusted` is read as four keys and leaves the
// dialog up (measured against codex-cli 0.155.1, 2026-09-20).
func trustArgs(assistant, cwd string) []string {
	if assistant != "codex" || cwd == "" {
		return nil
	}
	table := fmt.Sprintf("projects={%q={trust_level=%q}}", cwd, "trusted")
	return []string{"-c", projects.ShellQuoted(table)}
}

// brief types the one line that identifies the task.
//
// It waits for a **composer**, not merely for an assistant process. A child
// whose first screen is a dialog — Claude Code's workspace-trust question, for
// one — would have the Return at the end of this line answer that dialog
// instead, and the option under the highlight is "No, exit". See composer.go.
//
// The wait is bounded here and again by the four-minute clock in the beat, so a
// child that never draws a prompt is reported rather than waited on for ever.
// A dialog is the exception: it is left in its tab for a person to answer, and
// the beat types the briefing once they have (dialog.go).
//
// A give-up before any keystroke was sent answers unbriefed, and says why: a
// tab this daemon's reading never listed under the id the terminal gave back
// is a different fault from a child that is still starting, and the record is
// the only place either is ever said.
//
// Every failed attempt to type is one of two things, and they are opposite
// instructions (the review of e54e338, F1 and F2):
//
//   - refused before its first byte (nothingTyped): the child is exactly as
//     unbriefed as before, and the next round tries again. If the wait ends on
//     such refusals the answer is unbriefed, with the last one as its reason —
//     never `spawning` until a timeout that cannot be respawned;
//   - anything else may have landed — all of the line, or the paste without
//     its Return. It is never typed again: a second line is the child told its
//     first sentence twice, or two briefings joined into one message. The
//     answer is that failure, and the beat decides the rest on evidence.
func (b *Broker) brief(ctx context.Context, r Record) error {
	if b.Type == nil {
		return unbriefed{errors.New("this daemon cannot type into a terminal")}
	}
	deadline := b.now().Add(90 * time.Second)
	var last error
	listed := false
	dialogs := 0
	for b.now().Before(deadline) {
		if s, ok := b.sessionByTerminal(ctx, r.ChildTerminalID); ok && s.IsAssistant() {
			listed = true
			ready, why := b.composerReady(ctx, r.ChildTerminalID, r.Assistant)
			// A dialog on two readings in a row is left for a person, not
			// waited out here: nothing this loop does can answer it, and a
			// person cannot answer it in a tab that is closed (dialog.go).
			if errors.Is(why, errShowingDialog) {
				if dialogs++; dialogs >= dialogReadings {
					return awaitingDialog{}
				}
			} else {
				dialogs = 0
			}
			if ready {
				err := b.typeLine(ctx, r.ChildTerminalID, FirstLine(r, b.Language))
				if err == nil {
					return nil
				}
				if !nothingTyped(err) {
					return err
				}
				last = err
			} else if why != nil {
				last = why
			}
		}
		select {
		case <-ctx.Done():
			return unbriefed{ctx.Err()}
		case <-time.After(b.screenReadEvery()):
		}
	}
	switch {
	case last != nil:
	case !listed:
		last = fmt.Errorf("this daemon's reading of the machine never listed the child's tab as %q with an "+
			"assistant in it", r.ChildTerminalID)
	default:
		last = errors.New("the child session did not reach a prompt")
	}
	return unbriefed{last}
}

// nothingTyped is whether a failure to type is known to have put nothing on
// the terminal: the terminal's lane never came free (lane.Busy), the write was
// refused before its first byte (terminal.Unsent — the session was not found,
// the terminal was not running), or this was asked from inside a write and
// never reached the terminal at all. Everything else may have landed.
//
// The answer is read from typed errors only. A failure nobody classified is
// "may have landed", which costs a verdict at the beat; the other default
// costs a child briefed twice.
func nothingTyped(err error) bool {
	var busy lane.Busy
	var unsent terminal.Unsent
	return errors.As(err, &busy) || errors.As(err, &unsent) || errors.Is(err, ErrEffectInsideWrite)
}

// composerReady asks the child's own screen whether it is ready to be typed at.
//
// With no screen reader at all the answer is yes: a daemon that cannot see the
// terminal it drives must still be able to brief a child, and the machines
// where that is true are the ones with no dialogs to hit.
//
// A reader that is there and did not answer this time is not that machine
// (the review of e54e338, F3). The capture timed out, or the reading it asked
// did not list the tab this once, and the screen it could not show may be the
// workspace-trust dialog whose highlighted answer is "No, exit". Not ready: the
// next round asks again, and a wait that ends here says so.
//
// Every not-ready carries a reason, and the three are different work for
// whoever reads the record: a screen that could not be read, a dialog nobody
// but a person may answer, and a session that has drawn no input line yet.
// The third used to be no reason at all, and a wait that ended on it fell back
// to "the child session did not reach a prompt" — the sentence every Codex
// dispatch on this machine ended with while its composer sat on screen,
// naming neither what was there nor what was looked for.
func (b *Broker) composerReady(ctx context.Context, terminalID, assistant string) (bool, error) {
	if s, ok := b.sessionByTerminal(ctx, terminalID); ok && s.Backend == session.BackendOwned {
		switch s.State {
		case session.StateIdle:
			return true, nil
		case session.StateWaiting:
			return false, errShowingDialog
		case session.StateWorking:
			return false, errors.New("the owned session is busy working")
		default:
			return false, fmt.Errorf("the owned session is not ready (state: %s)", s.State)
		}
	}
	if b.Screen == nil {
		if projects.OwnedAssistant(assistant) {
			return false, errors.New("provider_state_unknown")
		}
		return true, nil
	}
	screen, ok := b.Screen(ctx, terminalID)
	if !ok {
		return false, errors.New("the child's screen could not be read, so whether it showed a prompt or a " +
			"dialog was not known")
	}
	which := session.Assistant(assistant)
	if Choosing(screen, which) {
		return false, errShowingDialog
	}
	if !ComposerReady(screen, which) {
		return false, fmt.Errorf("the child's screen showed no input line %s draws, so it had not finished "+
			"starting", assistantName(assistant))
	}
	return true, nil
}

// assistantName is what to call the CLI in a sentence a person reads.
func assistantName(assistant string) string {
	switch assistant {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case projects.AssistantAntigravity:
		return "Antigravity CLI"
	case projects.AssistantGrok:
		return "Grok"
	}
	return "an assistant"
}

// errAlreadyTerminal is Settle finding that somebody settled the task first.
var errAlreadyTerminal = errors.New("already terminal")

// childrenOf is the live tasks that hold a child slot. A callback holds none:
// it opens no tab and runs no assistant, and it has its own bound
// (callback.go).
func childrenOf(live []Record) []Record {
	children := live[:0:0]
	for _, other := range live {
		if other.Callback == nil {
			children = append(children, other)
		}
	}
	return children
}

// Settle records a terminal outcome and opens the notice that tells the root.
//
// Exactly once. A `/complete` and the beat's collection of result.json can both
// arrive for one task, and before this was a precondition inside mutate they
// both settled it — and minted two notice ids, the second overwriting the one
// the root had already been told to acknowledge.
//
// A result is recorded only as the child wrote it. With none, `why` is the
// broker's own sentence and is kept as that (Record.Verdict); the first version
// of this function wrapped it in a Result, which is how a `/complete` body
// came to stand in for the file (D15).
func (b *Broker) Settle(ctx context.Context, id string, state State, why string, result *taskdir.Result) (Record, error) {
	r, ids, err := b.settle(ctx, id, state, why, result)
	if err == nil {
		b.runRecorded(ctx, ids)
	}
	return r, err
}

// settle is Settle that also records the effects the settlement owes — a
// spawn_failed child's session to close — in the same transaction, and
// answers their ids for the caller to run after the commit.
func (b *Broker) settle(ctx context.Context, id string, state State, why string, result *taskdir.Result, effects ...store.Effect) (Record, []int64, error) {
	return b.settleWith(ctx, id, state, why, result, nil, effects...)
}

// settleWith is settle with one more change to the record, made in the same
// transaction after the settlement's own — the cancellation's caller and key
// (cancel.go), which must not be written by a settlement that lost the race.
func (b *Broker) settleWith(ctx context.Context, id string, state State, why string, result *taskdir.Result,
	also func(*Record), effects ...store.Effect) (Record, []int64, error) {
	before := func(r *Record) error {
		if also != nil {
			also(r)
		}
		return nil
	}
	return b.settleGuarded(ctx, id, state, why, result, before, effects...)
}

func (b *Broker) settleGuarded(ctx context.Context, id string, state State, why string, result *taskdir.Result,
	before func(*Record) error, effects ...store.Effect) (Record, []int64, error) {
	r, ids, err := b.settleOnce(ctx, id, state, why, result, before, effects...)
	// A callback has no session for the usage ledger to read, so it is given
	// no end marker that could never be settled.
	if err == nil && b.WorkUnitEdge != nil && r.Callback == nil {
		b.WorkUnitEdge(id, "end", string(state), r.FinishedAt)
	}
	if err == nil {
		b.requestManagedResourceCleanup(ctx)
	}
	return r, ids, err
}

func (b *Broker) settleOnce(ctx context.Context, id string, state State, why string, result *taskdir.Result,
	before func(*Record) error, effects ...store.Effect) (Record, []int64, error) {
	now := b.now()
	// What the delivery branch holds as the task ends, asked of git before the
	// write right is taken (D08) and applied inside it only to the branch it
	// was read from (D17, G17). What it carries past its base is asked in the
	// same breath and kept on the landing, because this is the last moment
	// anybody can act on the answer (LandingSettlement).
	head, settled, commits := b.settlement(ctx, id)
	// And, for an isolated child that declared it writes nothing, what its
	// own branch and checkout show it wrote — read here, outside the write
	// right, because a read-only child owes no landing unless they show one.
	readOnly, wrote := b.readOnlyEvidence(ctx, id, state)
	// And for one failing before its tab opened, the same reading: nobody ran
	// in that checkout, so declared writes are not owed (settleEmpty).
	unopened, unopenedWrote := b.unopenedEvidence(ctx, id, state)
	// The settlement's event says what the end did to the child's tab and by
	// which rule (tabPolicy), so "why is this tab still open" has an answer
	// in the store rather than only in this code.
	extra := map[string]any{}
	return b.mutateEvent(ctx, id, "task."+string(state), extra, func(tx *store.Tx, r *Record) ([]store.Effect, error) {
		if r.State.Terminal() {
			return nil, errAlreadyTerminal
		}
		if err := before(r); err != nil {
			return nil, err
		}
		if state == StateSuccess && r.Kind == "plan_review" && r.WorkID != "" {
			effects = append(effects, store.Effect{Kind: EffectPlanReviewDocument, Subject: r.ID})
		}
		r.State = state
		r.FinishedAt = now
		if result != nil {
			r.Result = result
		} else if why != "" {
			r.Verdict = truncate(why, summaryLimit)
		}
		// Empty when the branch is gone or could not be read: the base it
		// held at creation is no longer a claim anybody can stand on.
		settlement := LandingSettlement("")
		if head.asked && r.Worktree != nil && r.Worktree.Branch == head.branch {
			r.Worktree.Head = head.commit
			settlement = settled
		}
		// A task that declared paths to write still owes a landing, and so
		// does an isolated one, whose branch is its delivery. A shared task
		// that declared none owes nothing: "writes nothing" is an answer.
		// Delivered is not landed, and the obligation is what keeps the
		// difference visible to the next root rather than to nobody.
		//
		// It opens with no target (D19): which branch the work belongs on is
		// the root's to say, the first time it records this landing, and
		// until then every reader treats the target as not decided — never as
		// whatever the repository's HEAD happens to be.
		//
		// A child that declared `"claims": []`, or whose tab never opened,
		// and whose branch and checkout show nothing is recorded
		// nothing_to_land as it ends, with the note that says why; one that wrote anyway, or could not be read, owes the
		// landing and its note names the evidence. Unknown is never empty.
		writes, known := r.DeclaredWrites()
		if r.Gate == nil && r.Landing == nil {
			switch {
			case readOnly && wrote == "" && known && len(writes) == 0:
				r.Landing = &Landing{State: LandingNothingToLand, Note: landingEmptyNote, At: now,
					Settlement: settlement}
				extra["landing"] = string(LandingNothingToLand)
			case unopened && unopenedWrote == "" && settlement == SettlementEmpty && tabNeverOpened(*r):
				r.Landing = &Landing{State: LandingNothingToLand, Note: landingUnopenedNote, At: now,
					Settlement: settlement}
				extra["landing"] = string(LandingNothingToLand)
			case readOnly && wrote != "" && known && len(writes) == 0:
				r.Landing = &Landing{
					State:      LandingPending,
					Note:       "it declared no writes, but " + wrote,
					Settlement: settlement,
				}
			case len(writes) > 0 || r.Worktree != nil:
				// Declared writes, or a checkout whose evidence was not
				// read: a child that timed out or was cancelled may still
				// be writing, and an unread checkout is not an empty one.
				note := settlementNote(settlement)
				if state == StateCancelled && settlement == SettlementCarried {
					note = cancelledBranchNote(r.Worktree.Branch, commits)
				}
				r.Landing = &Landing{
					State:      LandingPending,
					Note:       note,
					Settlement: settlement,
				}
			}
		}
		if r.Root != nil && r.Notice == nil {
			r.Notice = &Notice{
				ID:          b.newID(),
				State:       NoticePending,
				CreatedAt:   now,
				NextRetryAt: now,
			}
		}
		// The child's tab is owed a close a little later, and the debt is
		// written with the settlement that incurs it, so a restart in
		// between cannot forget it (#26, linger.go).
		if r.ChildTerminalID != "" {
			extra["tab"] = tabPlanPayload(tabPolicy(*r, state, b.childLinger()))
		}
		if l, ok := b.lingerFor(*r, now); ok {
			if err := tx.PutLinger(l); err != nil {
				return nil, err
			}
		}
		if r.ChildBackend == "owned" && (state == StateTimeout || state == StateSpawnFailed) {
			owed := false
			for _, e := range effects {
				if e.Kind == EffectCloseChild {
					owed = true
				}
			}
			if !owed {
				effects = append(effects, b.closeChild(*r, true)...)
			}
		}
		batchEffects, err := b.batchFinishedEffects(tx, *r)
		if err != nil {
			return nil, err
		}
		effects = append(effects, batchEffects...)
		return effects, nil
	})
}

func (b *Broker) newID() string {
	if b.NewID != nil {
		return b.NewID()
	}
	return uuidLike()
}

// uuidLike mints the hyphenated lowercase-hex id a notice is addressed by. It
// is a v4 UUID in shape; nothing downstream parses it as one, but a person
// reading two logs should not have to learn a second id format.
func uuidLike() string {
	raw := NewSecret()[:32]
	return raw[0:8] + "-" + raw[8:12] + "-4" + raw[13:16] + "-a" + raw[17:20] + "-" + raw[20:32]
}
