package dispatchsvc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/resourcesvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// TaskKindCallback is a callback's Kind, for display only (see Callback).
const TaskKindCallback = "callback"

const (
	CallbackIntentWait  = "wait"
	CallbackIntentHeavy = "heavy"
)

const (
	// EffectCallbackStart starts a callback's command. Idempotent by the
	// evidence in its task directory: an exit file or a held lock means it
	// already started, and it is adopted rather than started twice.
	EffectCallbackStart = "callback.start"
	// EffectCallbackStop stops a callback's process group when the task is
	// settled by anything other than its own exit — its timeout, a cancel.
	EffectCallbackStop = "callback.stop"
)

// callbackStopGrace is how long a stopped group has between TERM and KILL.
const callbackStopGrace = 5 * time.Second

// callbackEnv is the environment a caller may hand its command: what a deploy
// needs to find its tools, and nothing that is a credential. The daemon's own
// environment is not used — on Linux its PATH is the unit's, and on macOS it
// is launchd's, and neither has the tools a person's shell has.
var callbackEnv = map[string]bool{
	"PATH": true, "HOME": true, "LANG": true, "LC_ALL": true, "LC_CTYPE": true,
	"USER": true, "LOGNAME": true, "SHELL": true, "TMPDIR": true, "TERM": true,
}

// CallbackEnvNames is the names a caller may pass, sorted.
func CallbackEnvNames() []string {
	return []string{"HOME", "LANG", "LC_ALL", "LC_CTYPE", "LOGNAME", "PATH", "SHELL", "TERM", "TMPDIR", "USER"}
}

// CallbackRequest is POST /v1/orchestrator/callbacks.
type CallbackRequest struct {
	BotBindingID   string
	TaskID         string
	Intent         string
	Title          string
	Argv           []string
	Dir            string
	Env            map[string]string
	TimeoutMinutes int
	WorkID         string
	Root           model.RootRef
}

// StartCallback admits a callback and starts its command.
func (b *Service) StartCallback(ctx context.Context, req CallbackRequest) (Dispatched, error) {
	if b == nil {
		return Dispatched{}, model.StoreError(outboxsvc.ErrLedgerStoreUnavailable)
	}
	bad := func(msg string) (Dispatched, error) {
		return Dispatched{}, model.Refuse(http.StatusUnprocessableEntity, "bad_task", msg)
	}
	badRaw := func(msg string) (Dispatched, error) {
		return Dispatched{}, model.RefuseRaw(http.StatusUnprocessableEntity, "bad_task", msg)
	}
	if !model.IsTaskID(req.TaskID) {
		return bad("task_id must be a lowercase UUID.")
	}
	intent := req.Intent
	if intent == "" {
		intent = CallbackIntentWait
	}
	if intent != CallbackIntentWait && intent != CallbackIntentHeavy {
		return bad("intent must be wait or heavy.")
	}
	held, _, err := b.tasks.Record(ctx, req.TaskID)
	switch {
	case err == nil:
		return b.replayCallback(ctx, held, intent, req)
	case !model.IsNotFound(err):
		return Dispatched{}, err
	}
	if !brokerstate.CallbackSupported {
		return Dispatched{}, model.Refuse(http.StatusNotImplemented, "no_callback_capability",
			"This platform cannot run a callback yet: it has no way to stop the command's whole process tree.")
	}
	title := strings.TrimSpace(req.Title)
	if reason := work.OutcomeTitleRefusal(title); reason != "" {
		return badRaw("title: " + reason)
	}
	if len(req.Argv) == 0 || len(req.Argv) > brokerstate.MaxCallbackArgs {
		return bad(fmt.Sprintf("argv must have 1 to %d words.", brokerstate.MaxCallbackArgs))
	}
	size := 0
	for _, a := range req.Argv {
		size += len(a)
		if strings.IndexByte(a, 0) >= 0 {
			return bad("argv may not contain a NUL byte.")
		}
	}
	if size > brokerstate.CallbackCommandLimit || req.Argv[0] == "" {
		return bad(fmt.Sprintf("argv must name a command, and all its words together are at most %d bytes.", brokerstate.CallbackCommandLimit))
	}
	if !filepath.IsAbs(req.Dir) {
		return bad("dir must be an absolute path.")
	}
	dir, err := filepath.EvalSymlinks(req.Dir)
	if err != nil {
		return Dispatched{}, callbackDirInvalid(req.Dir)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return Dispatched{}, callbackDirInvalid(req.Dir)
	}
	env := map[string]string{}
	for k, v := range req.Env {
		if !callbackEnv[k] {
			return badRaw("env may name only " + strings.Join(CallbackEnvNames(), ", ") + "; " + k + " is not one of them.")
		}
		if strings.IndexByte(v, 0) >= 0 || len(v) > brokerstate.CallbackCommandLimit {
			return badRaw("env " + k + " is not a usable value.")
		}
		env[k] = v
	}
	timeout := req.TimeoutMinutes
	if timeout == 0 {
		timeout = 30
	}
	if timeout < 1 || timeout > 240 {
		return bad("timeout_minutes must be 1 to 240.")
	}
	if req.BotBindingID == "" {
		if req.Root.SessionID == "" {
			return Dispatched{}, model.Refuse(http.StatusUnprocessableEntity, "root_session_required",
				"A callback wakes the session that asked for it; root.session_id names that conversation.")
		}
		if req.Root.Assistant != "claude" && req.Root.Assistant != "codex" && req.Root.Assistant != "antigravity" && req.Root.Assistant != "grok" {
			return Dispatched{}, model.Refuse(http.StatusUnprocessableEntity, "root_assistant_required",
				"root.assistant must be claude, codex, antigravity or grok.")
		}
	}
	if req.WorkID != "" && !model.IsTaskID(req.WorkID) {
		return bad("work_id must be a lowercase UUID naming a work item, or left out.")
	}
	root := &model.RootRef{SessionID: req.Root.SessionID, Assistant: req.Root.Assistant,
		ProjectDir: dir, Label: req.Root.Label}
	record := brokerstate.Record{
		Protocol:       brokerstate.Protocol,
		ID:             req.TaskID,
		Kind:           TaskKindCallback,
		Assistant:      req.Root.Assistant,
		Claims:         []string{},
		Isolation:      brokerstate.IsolationNone,
		LeaseScope:     brokerstate.LeaseShared,
		ProjectDir:     dir,
		Title:          title,
		Instructions:   shellWords(req.Argv),
		TimeoutMinutes: timeout,
		Root:           root,
		WorkID:         req.WorkID,
		Callback:       &model.Callback{Intent: intent, Argv: append([]string(nil), req.Argv...), Dir: dir, Env: env, DaemonEnv: b.bots.DaemonEnvironment()},
	}
	if err := b.tasks.BindLine(ctx, &record); err != nil {
		return Dispatched{}, err
	}
	if err := b.bindCallbackCaller(ctx, &record, req); err != nil {
		return Dispatched{}, err
	}
	if err := b.tasks.CheckNamedWork(ctx, record); err != nil {
		return Dispatched{}, err
	}
	if git := b.tasks.Resources.Git; git != nil {
		if repo, err := git.Toplevel(ctx, record.ProjectDir); err == nil {
			record.Repository = repo
		}
	}

	record.Dir = b.tasks.Resources.Tasks.Path(record.ID)
	// The record is live as soon as it commits. There is no tab to brief.
	record.State = model.StateBriefed
	record.Dispatcher = b.tasks.Store.Outbox.Owner()
	ids, err := b.createCallback(ctx, &record)
	if err != nil {
		return Dispatched{}, err
	}
	b.tasks.PublishTaskCreated(record)
	b.runtime.PublishAssistantWork(botsvc.HostContext(ctx), record)
	warnings := []Warning{}
	if err := b.tasks.CommitNamedWork(ctx, record); err != nil {
		warnings = append(warnings, Warning{Code: "work_not_placed", Task: record.ID,
			Message: "The work item this callback names could not be moved onto the board (" + err.Error() +
				"); the board's sweep makes the same change from the same facts within a tick."})
	}
	if intent == CallbackIntentHeavy {
		// Acceptance is durable; slow admission belongs to the start effect,
		// not to the HTTP caller or its cancellation deadline.
		go b.runtime.RunRecorded(context.WithoutCancel(ctx), ids)
		return Dispatched{Record: record, Warnings: warnings}, nil
	}
	b.runtime.RunRecorded(ctx, ids)
	now, _, err := b.tasks.Record(ctx, record.ID)
	if err != nil {
		now = record
	}
	return Dispatched{Record: now, Warnings: warnings}, nil
}

func (b *Service) createCallback(ctx context.Context, record *brokerstate.Record) ([]int64, error) {
	leave, err := b.acquireAdmission(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	live, err := b.tasks.LiveTasks(ctx)
	if err != nil {
		return nil, err
	}
	mine, all := 0, 0
	for _, other := range live {
		if other.Callback == nil {
			continue
		}
		all++
		if sameCallbackCaller(other, *record) {
			mine++
		}
	}
	if mine >= brokerstate.MaxCallbacksPerRoot {
		return nil, model.RefuseWith(http.StatusTooManyRequests, "callback_capacity",
			fmt.Sprintf("This session already has %d callbacks running; retry when one ends.", brokerstate.MaxCallbacksPerRoot),
			map[string]any{"retry_after": 60})
	}
	if all >= brokerstate.MaxCallbacksPerMachine {
		return nil, model.RefuseWith(http.StatusTooManyRequests, "callback_capacity",
			fmt.Sprintf("This machine already has %d callbacks running; retry when one ends.", brokerstate.MaxCallbacksPerMachine),
			map[string]any{"retry_after": 60})
	}
	record.CreatedAt = b.tasks.Now()
	if err := os.MkdirAll(record.Dir, 0o700); err != nil {
		return nil, model.RefuseRaw(http.StatusInternalServerError, "callback_dir_unavailable",
			"Could not make the callback's task directory: "+err.Error())
	}
	return b.tasks.CommitTaskCreation(ctx, *record, "", ledger.Effect{Kind: EffectCallbackStart, Subject: record.ID})
}

func callbackDirInvalid(dir string) error {
	return model.RefuseRaw(http.StatusUnprocessableEntity, "bad_task", "dir is not a directory on this machine: "+dir)
}

// bindCallbackCaller records who the callback wakes: the caller's terminal,
// or, for a running Bot agent, the Bot itself. A Bot's callback types into
// no terminal; its end is a work-completion wake in the Bot's chat.
func (b *Service) bindCallbackCaller(ctx context.Context, record *brokerstate.Record, req CallbackRequest) error {
	if req.BotBindingID != "" {
		bot, ok := b.bots.BotCallbackAgent(req.BotBindingID)
		if !ok || bot.Fence.BindingID != req.BotBindingID {
			return botsvc.StaleCallbackTurn()
		}
		owner, err := b.bots.CallbackOwner(ctx, bot, botsvc.CallbackCommand{
			TaskID: req.TaskID, Title: req.Title, Argv: req.Argv, Dir: record.Callback.Dir,
		})
		if err != nil {
			return err
		}
		record.Root, record.AssistantOwner = nil, owner
		record.Assistant = bot.Assistant
		return nil
	}
	if _, ok := b.bots.BotAgent(ctx, req.Root.SessionID); ok {
		return botsvc.StaleCallbackTurn()
	}
	root, err := b.resolveRootSession(ctx, record.Root)
	if err != nil {
		return err
	}
	record.RootTerminalID = root.ID
	record.Callback.CallingSessionID = root.ID
	return nil
}

// sameCallbackCaller is whether a live callback counts against this one's
// per-caller limit: the same root conversation, or the same Bot.
func sameCallbackCaller(other, record brokerstate.Record) bool {
	if other.AssistantOwner != nil && record.AssistantOwner != nil {
		return other.AssistantOwner.Fence.Key == record.AssistantOwner.Fence.Key
	}
	return other.Root != nil && record.Root != nil && other.Root.SessionID == record.Root.SessionID
}

// RunCallbackStart is EffectCallbackStart.
func (b *Service) RunCallbackStart(ctx context.Context, e ledger.Effect) outboxsvc.Result {
	r, _, err := b.tasks.Record(ctx, e.Subject)
	if err != nil {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "the callback could not be read: " + err.Error()}
	}
	if r.Callback == nil {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "task " + r.ID + " is not a callback"}
	}
	if r.State.Terminal() {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "the callback had already ended"}
	}
	files := brokerstate.CallbackFiles{Dir: r.Dir}
	// Already ran, or running: this is a recovery's second attempt, and the
	// first one got as far as the command.
	if _, err := os.Stat(files.Exit()); err == nil {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "the command had already run; its exit status is on disk"}
	}
	if held, err := brokerstate.LockHeld(files.Lock()); err == nil && held {
		// The wrapper writes its pid first thing; a start caught between
		// exec and that line is given the moment it needs.
		pid, _ := readPID(files.Pid())
		for wait := 0; pid == 0 && wait < 50 && ctx.Err() == nil; wait++ {
			time.Sleep(200 * time.Millisecond)
			pid, _ = readPID(files.Pid())
		}
		if pid == 0 {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "its lock is held but no pid was written; " +
				"not adopted, and nothing was started"}
		}
		if r.Callback.PID == 0 {
			start := b.LeaderStart(pid)
			_, _ = b.tasks.Mutate(ctx, r.ID, "task.callback.adopted", func(x *brokerstate.Record) error {
				if x.Callback != nil && x.Callback.PID == 0 {
					x.Callback.PID, x.Callback.PGID, x.Callback.LeaderStart = pid, pid, start
				}
				return nil
			})
		}
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "the command was already running; adopted"}
	}
	// Attempted before, and neither finished nor running: whatever happened
	// to it — the machine went down with it, it was killed — it is not run a
	// second time.
	if _, err := os.Stat(files.Attempt()); err == nil {
		b.settleCallbackExit(ctx, r.ID, nil, "", 0)
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "started before and ended with no exit status; not run again"}
	}
	prepared, resourceErr := b.runtime.PrepareCallbackResources(ctx, r)
	if resourceErr != nil {
		// Preparation can exhaust the attempt's context or return an empty
		// record. Persist its cause under the original ID and a record context
		// of its own, just as finishEffect does for the outbox outcome.
		rec, cancel := outboxsvc.RecordContext(ctx)
		defer cancel()
		cause := resourcesvc.CallbackResourceFailure(ctx, r.ID, resourceErr)
		_, ids, err := b.SettleWith(rec, r.ID, model.StateFailure, cause, nil, func(x *brokerstate.Record) {
			// StartEffect returns the row before incrementing Attempts. Only
			// its first invocation proves no earlier launch was possible.
			x.Callback.NotStarted = e.Attempts == 0 && x.Callback.PID == 0 && x.Callback.StartedAt.IsZero()
		})
		if errors.Is(err, brokerstate.ErrAlreadyTerminal) {
			return outboxsvc.Result{State: ledger.EffectDone, Outcome: "the callback had already ended"}
		}
		if err == nil {
			b.runtime.RunRecorded(rec, ids)
		}
		if err != nil {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: cause + "; resource admission could not be recorded: " + err.Error()}
		}
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: cause}
	}
	r = prepared
	proc, err := brokerstate.StartCallbackProcess(r, files, b.CallbackLive(ctx, r.ID))
	if errors.Is(err, ErrCallbackSettled) {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "the callback was settled before its command started; not started"}
	}
	if errors.Is(err, errCallbackUnread) {
		// Not started and not settled: the beat settles it "never started"
		// once nothing is left to start it, and no command ran.
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "not started: " + err.Error()}
	}
	if err != nil {
		if _, serr := b.Settle(ctx, r.ID, model.StateFailure, "The command could not be started: "+err.Error(), nil); serr != nil &&
			!errors.Is(serr, brokerstate.ErrAlreadyTerminal) {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "start failed and could not be recorded: " + serr.Error()}
		}
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "the command could not be started: " + err.Error()}
	}
	b.bots.RememberCallback(r.ID, proc.Pgid)
	start := b.LeaderStart(proc.Pid)
	began := b.tasks.Now()
	_, _ = b.tasks.Mutate(ctx, r.ID, "task.callback.started", func(x *brokerstate.Record) error {
		if x.Callback != nil {
			x.Callback.PID, x.Callback.PGID, x.Callback.LeaderStart, x.Callback.StartedAt = proc.Pid, proc.Pgid, start, began
		}
		return nil
	})
	go b.awaitCallback(r.ID, proc, began)
	return outboxsvc.Result{State: ledger.EffectDone, Outcome: fmt.Sprintf("started pid %d", proc.Pid)}
}

// awaitCallback reaps a callback this process started and settles it on how
// it ended. A settlement that lost the race to a timeout or a cancel is not
// an error: the task already says why it ended.
func (b *Service) awaitCallback(id string, proc *brokerstate.CallbackProcess, began time.Time) {
	exit, signal := proc.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), outboxsvc.EffectLifetime)
	defer cancel()
	// Settled before it is forgotten, so the beat cannot read the gap as a
	// command nobody is waiting on and call a signal "unknown".
	b.settleCallbackExit(ctx, id, exit, signal, b.tasks.Now().Sub(began))
	b.bots.ReapCallback(id)
}

// settleCallbackExit settles a callback on its own exit.
func (b *Service) settleCallbackExit(ctx context.Context, id string, exit *int, signal string, took time.Duration) {
	r, _, err := b.tasks.Record(ctx, id)
	if err != nil || r.State.Terminal() {
		return
	}
	state := model.StateFailure
	head := ""
	switch {
	case exit != nil:
		head = fmt.Sprintf("exit %d after %s", *exit, roundDuration(took))
		if *exit == 0 {
			state = model.StateSuccess
		}
	case signal != "":
		head = fmt.Sprintf("killed by %s after %s", signal, roundDuration(took))
	case !Attempted(brokerstate.CallbackFiles{Dir: r.Dir}):
		head = "never started: the daemon that was to start it stopped first, and it was not started later"
	default:
		head = "outcome unknown: the command ended while no daemon was watching it and wrote no exit status; it was not run again"
	}
	why := CallbackVerdict(head, brokerstate.CallbackFiles{Dir: r.Dir})
	_, ids, err := b.SettleWith(ctx, id, state, why, nil, func(x *brokerstate.Record) {
		if x.Callback != nil {
			x.Callback.Exit, x.Callback.Signal = exit, signal
		}
	})
	if err != nil && !errors.Is(err, brokerstate.ErrAlreadyTerminal) {
		// The beat tries again from the exit file on its next pass.
		return
	}
	// A Bot's callback owes its work-completion wake now, as Settle runs it.
	b.runtime.RunRecorded(ctx, ids)
}

// TendCallback is the beat's look at one live callback. It answers true when
// it settled it.
func (b *Service) TendCallback(ctx context.Context, r brokerstate.Record) bool {
	files := brokerstate.CallbackFiles{Dir: r.Dir}
	trimCallbackLog(files)
	if !r.Deadline().IsZero() && !b.tasks.Now().Before(r.Deadline()) {
		why := CallbackVerdict(fmt.Sprintf("stopped at its %d-minute timeout", r.TimeoutMinutes), files)
		_, ids, err := b.SettleResult(ctx, r.ID, model.StateTimeout, why, nil, CallbackStopEffect(r))
		if err == nil {
			b.runtime.RunRecorded(ctx, ids)
			return true
		}
		return false
	}
	if b.bots.CallbackWaiting(r.ID) {
		return false
	}
	// Not this process's to wait on. Only a callback this process recorded,
	// or one whose recorder is gone, is this process's to settle: two
	// daemons on one store must not both decide one.
	if r.Dispatcher != "" && r.Dispatcher != b.tasks.Store.Outbox.Owner() && !b.tasks.Store.Outbox.OwnerGone(r.Dispatcher) {
		return false
	}
	if r.Callback.PID == 0 && !Attempted(files) {
		// Its start effect has not run yet; RecoverEffects owns that. A
		// start still open is left to finish — the timeout above is what
		// ends one that never does.
		if b.tasks.Now().Sub(r.CreatedAt) < outboxsvc.UnattendedStarted || b.StartOpen(ctx, r.ID) {
			return false
		}
	}
	if raw, err := os.ReadFile(files.Exit()); err == nil {
		code, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		var exit *int
		if err == nil {
			exit = &code
		}
		b.settleCallbackExit(ctx, r.ID, exit, "", b.tasks.Now().Sub(callbackBegan(r)))
		return true
	}
	// Ended, with no exit status — the wrapper itself was killed, or the
	// command never started — or about to start. The lock decides which, and
	// is held while the task is settled, so a start that was waiting for it
	// finds the task settled and does not begin.
	held, err := brokerstate.Fence(files.Lock())
	if err != nil || held == nil {
		return false
	}
	defer brokerstate.Unfence(held)
	if _, err := os.Stat(files.Exit()); err == nil {
		return false // it finished as the lock was taken; the next pass reads it
	}
	b.settleCallbackExit(ctx, r.ID, nil, "", 0)
	return true
}

// StartOpen reports whether r's start effect is still to run, or running.
func (b *Service) StartOpen(ctx context.Context, id string) bool {
	effects, err := b.tasks.Store.Outbox.Effects(ctx, EffectCallbackStart, id)
	if err != nil {
		return true
	}
	for _, e := range effects {
		if e.State == ledger.EffectPending || e.State == ledger.EffectStarted {
			return true
		}
	}
	return false
}

// Attempted reports whether a start ever got as far as its marker.
func Attempted(files brokerstate.CallbackFiles) bool {
	_, err := os.Stat(files.Attempt())
	return err == nil
}

// CallbackLive is the check a start makes once it holds the lock: the task,
// read again, must still be running.
func (b *Service) CallbackLive(ctx context.Context, id string) func() error {
	return func() error {
		now, _, err := b.tasks.Record(ctx, id)
		switch {
		case err != nil:
			return fmt.Errorf("%w: %v", errCallbackUnread, err)
		case now.State.Terminal():
			return ErrCallbackSettled
		}
		return nil
	}
}

// ErrCallbackSettled is a start that found its task already settled.
var ErrCallbackSettled = errors.New("the callback was settled before its command started")

// errCallbackUnread is a start that could not reread its task under the lock.
var errCallbackUnread = errors.New("the callback could not be read again before starting")

func callbackBegan(r brokerstate.Record) time.Time {
	if r.Callback != nil && !r.Callback.StartedAt.IsZero() {
		return r.Callback.StartedAt
	}
	return r.CreatedAt
}

// CallbackStopEffect is the stop a settlement of r owes, as an outbox row.
func CallbackStopEffect(r brokerstate.Record) ledger.Effect {
	return ledger.Effect{Kind: EffectCallbackStop, Subject: r.ID}
}

// RunCallbackStop is EffectCallbackStop.
func (b *Service) RunCallbackStop(ctx context.Context, e ledger.Effect) outboxsvc.Result {
	r, _, err := b.tasks.Record(ctx, e.Subject)
	if err != nil || r.Callback == nil {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "the callback could not be read"}
	}
	files := brokerstate.CallbackFiles{Dir: r.Dir}
	if held, err := brokerstate.LockHeld(files.Lock()); err == nil && !held {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "the command had already ended"}
	}
	// The lock is held. A start may be between its exec and recording the
	// pid; give it a moment rather than calling a running command unstarted.
	pid, pgid, recorded := r.Callback.PID, r.Callback.PGID, r.Callback.LeaderStart
	for wait := 0; pid == 0 && wait < 50 && ctx.Err() == nil; wait++ {
		time.Sleep(200 * time.Millisecond)
		if held, err := brokerstate.LockHeld(files.Lock()); err == nil && !held {
			return outboxsvc.Result{State: ledger.EffectDone, Outcome: "the command ended, or its start found the task settled"}
		}
		if now, _, err := b.tasks.Record(ctx, r.ID); err == nil && now.Callback != nil {
			pid, pgid, recorded = now.Callback.PID, now.Callback.PGID, now.Callback.LeaderStart
		}
	}
	if pid == 0 {
		// Final: a failed effect is not tried again.
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "not signalled, and not tried again: its lock is held but " +
			"no started pid was recorded, so nothing could be proven to be its own"}
	}
	ours := b.bots.CallbackWaiting(r.ID) && brokerstate.SameGroup(pid, pgid)
	if !ours && recorded != 0 && brokerstate.SameGroup(pid, pgid) {
		// Kernel start times read again may differ by a second on Linux,
		// where they are derived from boot time.
		if d := b.LeaderStart(pid) - recorded; d >= -1 && d <= 1 {
			ours = true
		}
	}
	if !ours {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "not signalled: the command's leader is gone, " +
			"so the processes still holding its lock cannot be proven to be its own"}
	}
	if err := b.stopProcessGroup(pid, callbackStopGrace); err != nil {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "could not stop the command: " + err.Error()}
	}
	return outboxsvc.Result{State: ledger.EffectDone, Outcome: fmt.Sprintf("stopped process group %d", pid)}
}

// CallbackVerdict is head and the last lines of the command's output, cut so
// the whole fits the verdict (summaryLimit) and the last line survives.
func CallbackVerdict(head string, files brokerstate.CallbackFiles) string {
	tail := readTail(files.Log(), brokerstate.CallbackTailLimit)
	prefix := head + "; last lines of " + files.Log() + ":\n"
	budget := brokerstate.SummaryLimit - utf8.RuneCountInString(prefix)
	if budget <= 0 {
		return brokerstate.Truncate(prefix, brokerstate.SummaryLimit)
	}
	lines := strings.Split(strings.TrimRight(tail, "\n"), "\n")
	kept := []string{}
	used := 0
	for i := len(lines) - 1; i >= 0 && len(kept) < 20; i-- {
		n := utf8.RuneCountInString(lines[i]) + 1
		if used+n > budget {
			if len(kept) == 0 {
				runes := []rune(lines[i])
				kept = []string{string(runes[max(0, len(runes)-budget):])}
			}
			break
		}
		kept = append([]string{lines[i]}, kept...)
		used += n
	}
	if len(kept) == 0 || (len(kept) == 1 && kept[0] == "") {
		return brokerstate.Truncate(head+"; it printed nothing — output: "+files.Log(), brokerstate.SummaryLimit)
	}
	return prefix + strings.Join(kept, "\n")
}

func readTail(path string, limit int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	from := st.Size() - limit
	if from < 0 {
		from = 0
	}
	buf := make([]byte, st.Size()-from)
	n, _ := f.ReadAt(buf, from)
	text := string(buf[:n])
	if from > 0 {
		// Discard a cut first line only when later content exists. A single
		// oversized final line must retain its failure suffix.
		if i := strings.IndexByte(text, '\n'); i >= 0 && strings.TrimSpace(text[i+1:]) != "" {
			text = text[i+1:]
		}
	}
	return strings.ToValidUTF8(text, "?")
}

// trimCallbackLog empties an output.log past CallbackLogLimit and says so in
// it. The command's descriptor is O_APPEND, so it goes on writing at the new
// end; the bytes dropped are the oldest, and a verdict reads only the end.
func trimCallbackLog(files brokerstate.CallbackFiles) {
	st, err := os.Stat(files.Log())
	if err != nil || st.Size() <= brokerstate.CallbackLogLimit {
		return
	}
	keep := readTail(files.Log(), brokerstate.CallbackTailLimit)
	f, err := os.OpenFile(files.Log(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	if err := f.Truncate(0); err != nil {
		return
	}
	_, _ = io.WriteString(f, fmt.Sprintf("[clawdline: output passed %d MiB; earlier output was dropped]\n%s",
		brokerstate.CallbackLogLimit>>20, keep))
}

// LeaderStart is when pid started, in Unix seconds, or 0 when the kernel would
// not say. Two readings of one process agree; a reused pid does not.
func (b *Service) LeaderStart(pid int) int64 {
	at := b.host.ProcessStartTime(pid)
	if at.IsZero() {
		return 0
	}
	return at.Unix()
}

func (b *Service) stopProcessGroup(pgid int, grace time.Duration) error {
	if err := outboxsvc.Outside(); err != nil {
		return err
	}
	return brokerstate.StopGroup(pgid, grace)
}

func readPID(path string) (int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(raw)))
}

func roundDuration(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return d.Round(time.Second)
}

// shellWords is argv as a person would type it, for display.
func shellWords(argv []string) string {
	out := make([]string, 0, len(argv))
	for _, a := range argv {
		if a != "" && strings.IndexFunc(a, func(r rune) bool {
			return !(r == '-' || r == '_' || r == '.' || r == '/' || r == ':' || r == '=' || r == '@' || r == ',' || r == '+' ||
				(r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'))
		}) < 0 {
			out = append(out, a)
			continue
		}
		out = append(out, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
	}
	return strings.Join(out, " ")
}

// ReclaimCallback removes a callback's evidence files — output.log, pid, exit,
// attempt, run.lock — once the store says it settled more than
// CallbackRetentionDays ago. Its record and task directory stay. The output
// may hold whatever a deploy printed, so it is not kept for ever; and this
// is the reclaim sweep's, under a reason of its own,
// because the sweep is the one place the broker deletes files (reclaim.go).
func (b *Service) ReclaimCallback(ctx context.Context, r brokerstate.Record, now time.Time, dryRun bool) resourcesvc.ReclaimDecision {
	if r.Callback == nil || !r.State.Terminal() || r.Dir == "" || r.FinishedAt.IsZero() ||
		now.Sub(r.FinishedAt) < brokerstate.CallbackRetentionDays*24*time.Hour {
		return resourcesvc.ReclaimDecision{}
	}
	files := brokerstate.CallbackFiles{Dir: r.Dir}
	present := []string{}
	var bytes int64
	paths := []string{files.Log()}
	if !b.runtime.ResourceService().CallbackMetadataNeeded(ctx, r.ID) {
		paths = append(paths, files.Pid(), files.Exit(), files.Attempt(), files.Lock())
	}

	for _, p := range paths {
		if info, err := os.Lstat(p); err == nil && info.Mode().IsRegular() {
			present = append(present, p)
			bytes += info.Size()
		}
	}
	if len(present) == 0 {
		return resourcesvc.ReclaimDecision{}
	}
	if !resourcesvc.OwnedPath(resourcesvc.TaskRoot(b.tasks.Resources.Tasks), r.Dir, r.ID) {
		return brokerstate.Kept(r, resourcesvc.ReclaimCallbackFiles, r.Dir, resourcesvc.WhyPathNotOwned, map[string]any{"root": resourcesvc.TaskRoot(b.tasks.Resources.Tasks)})
	}
	// Existing callbacks with recorded process identity must also prove no
	// descendants remain before raw logs or metadata are unlinked.
	if b.runtime.CallbackResourcePresence(r) != "absent" {
		return brokerstate.Kept(r, resourcesvc.ReclaimCallbackFiles, r.Dir, resourcesvc.WhyOwnerUnknown, nil)
	}
	presence := b.runtime.ResourceService().UsePresence(ctx, r.Dir)
	if presence != "absent" {
		why := resourcesvc.WhyOwnerUnknown
		if presence == "present" {
			why = resourcesvc.WhyOwnerPresent
		}
		return brokerstate.Kept(r, resourcesvc.ReclaimCallbackFiles, r.Dir, why, map[string]any{"open_files": presence})
	}
	d := resourcesvc.ReclaimDecision{Task: r.ID, Subject: resourcesvc.ReclaimCallbackFiles, Path: r.Dir, Reason: resourcesvc.WhyCallbackFiles, Bytes: bytes,
		Evidence: map[string]any{"ended_at": r.FinishedAt.Unix(), "files": len(present)}}
	if dryRun {
		d.Outcome = resourcesvc.ReclaimWouldRemove
		return d
	}
	intent := d
	intent.Outcome = resourcesvc.ReclaimRemoving
	if err := b.maintenance.MarkReclaim(ctx, intent, b.tasks.Now()); err != nil {
		d.Evidence["intent"] = err.Error()
		return brokerstate.Kept(r, resourcesvc.ReclaimCallbackFiles, r.Dir, resourcesvc.WhyUnrecorded, d.Evidence)
	}
	for _, p := range present {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			d.Evidence["remove"] = err.Error()
			return brokerstate.Kept(r, resourcesvc.ReclaimCallbackFiles, r.Dir, resourcesvc.WhyRemoveFailed, d.Evidence)
		}
	}
	d.Outcome = resourcesvc.ReclaimRemoved
	return d
}

func (b *Service) replayCallback(ctx context.Context, held brokerstate.Record, intent string, req CallbackRequest) (Dispatched, error) {
	if held.Callback == nil {
		return Dispatched{}, model.RefuseWith(http.StatusConflict, "task_exists",
			"A task with this id exists and is not a callback; nothing was started.", map[string]any{"task": held.ID})
	}
	priorIntent := held.Callback.Intent
	if priorIntent == "" {
		priorIntent = CallbackIntentWait
	}
	if priorIntent != intent {
		return Dispatched{}, model.RefuseWith(http.StatusConflict, "intent_conflict",
			"This callback id already has a different intent; nothing was started.", map[string]any{"task": held.ID})
	}
	if err := b.checkCallbackReplay(ctx, held, req); err != nil {
		return Dispatched{}, err
	}
	return Dispatched{Record: held, Replayed: true}, nil
}

// checkCallbackReplay verifies that a resent task_id belongs to the same
// caller and describes the same callback command before answering Replayed.
func (b *Service) checkCallbackReplay(ctx context.Context, held brokerstate.Record, req CallbackRequest) error {
	workConflict := (req.WorkID != "" || held.WorkFrom == work.WorkNamed) && held.WorkID != req.WorkID
	timeout := req.TimeoutMinutes
	if timeout == 0 {
		timeout = 30
	}
	if held.Title != strings.TrimSpace(req.Title) ||
		held.TimeoutMinutes != timeout ||
		!maps.Equal(held.Callback.Env, req.Env) ||
		!slices.Equal(held.Callback.Argv, req.Argv) ||
		!sameCallbackReplayDir(held.Callback.Dir, req.Dir) ||
		workConflict {
		return model.RefuseWith(http.StatusConflict, "callback_conflict",
			"This callback id already exists with different arguments; use a new task_id for a different command.",
			map[string]any{"task": held.ID})
	}
	if held.AssistantOwner != nil {
		bot, ok := b.bots.BotCallbackAgent(req.BotBindingID)
		if !ok || bot.Fence.BindingID != req.BotBindingID || (bot.TurnAlive != nil && !bot.TurnAlive()) {
			return botsvc.StaleCallbackTurn()
		}
		if bot.Key != held.AssistantOwner.Fence.Key {
			return model.RefuseWith(http.StatusConflict, "callback_conflict",
				"This callback id belongs to a different Bot caller; nothing was started.",
				map[string]any{"task": held.ID})
		}
		return nil
	}
	if _, ok := b.bots.BotAgent(ctx, req.Root.SessionID); ok {
		return botsvc.StaleCallbackTurn()
	}
	if req.BotBindingID != "" ||
		(held.Root != nil && (req.Root.SessionID != held.Root.SessionID || req.Root.Assistant != held.Root.Assistant)) {
		return model.RefuseWith(http.StatusConflict, "callback_conflict",
			"This callback id belongs to a different Session caller; nothing was started.",
			map[string]any{"task": held.ID})
	}
	return nil
}

func sameCallbackReplayDir(recorded, requested string) bool {
	if recorded == requested {
		return true
	}
	a, errA := filepath.EvalSymlinks(recorded)
	b, errB := filepath.EvalSymlinks(requested)
	return errA == nil && errB == nil && a == b
}
