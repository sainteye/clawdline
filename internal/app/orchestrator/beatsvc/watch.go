package beatsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
	"github.com/sainteye/clawdline/internal/domain/schedulewebhook"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/task"
)

// Watch runs the beat until the context is cancelled. Run is the same loop
// under a supervisor, which is how the daemon starts it.
func (b *Service) Watch(ctx context.Context, tick time.Duration, report func(brokerstate.Pulse)) {
	if tick <= 0 {
		tick = 5 * time.Second
	}
	timer := time.NewTicker(tick)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			p := b.Pass(ctx)
			if report != nil {
				report(p)
			}
		}
	}
}

// Pass is one beat, exposed so a test — and a person with a debugger — can run
// exactly one.
//
// Every task in the pass is decided against **one** reading of the machine,
// taken once at the top. Asking the machine again per task was both slower —
// each reading is a process-table and terminal scan — and less honest: a
// terminal that appeared mid-pass made two tasks in one pass disagree about
// the same moment.
func (b *Service) Pass(ctx context.Context) brokerstate.Pulse {
	b.heldBriefs.boot(b.tasks.Now())
	number := b.beat.begin(b.tasks.Now())
	// Recorded as finished only when it finished. A pass that panicked or
	// exited is not a pass that ended; the supervisor closes it instead
	// (observe.go), and until then it is the pass in progress.
	finished := false
	var p brokerstate.Pulse
	defer func() {
		if finished {
			b.beat.end(b.tasks.Now(), p)
		}
	}()
	p = b.pass(ctx, number)
	finished = true
	return p
}

func (b *Service) pass(ctx context.Context, number int64) brokerstate.Pulse {
	p := brokerstate.Pulse{At: b.tasks.Now()}
	if b.Fault != nil {
		b.Fault(number)
	}
	// Answered receipts past their window become tombstones (D03), once every
	// sixty passes: a late resend is told "expired" either way, and this only
	// lets go of the answer it no longer owes anybody.
	// On the same clock, done effects and random-key tombstones a week old
	// are let go in bounded batches (store/retention.go); the two kinds read
	// by subject keep their newest row.
	if number%60 == 1 {
		_, _ = b.tasks.Store.Receipts.ExpireReceipts(ctx, "", receipt.Policy{}, b.tasks.Now())
		_, _ = b.tasks.Store.Events.PruneDoneEffects(ctx, b.tasks.Now(), []string{outboxsvc.EffectCapacityPush, brokerstate.EffectPauseDelivery})
		_, _ = b.tasks.Store.Events.PruneReceiptTombstones(ctx, b.tasks.Now())
	}
	// Effects a broker that has since died left unfinished are settled with
	// finished work-result deliveries prioritized first (effects.go). Other
	// recovered effects (such as slow reminders) run after fresh results are
	// collected from live tasks below so they never delay new deliveries.
	rd := b.Read(ctx)
	b.maintenance.KeepReading(rd)
	adoptedEffects, unattendedEffects := b.tasks.Outbox.CollectRecoverable(ctx, b.tasks.Store.EffectStore(), b.tasks.Now)
	p.Recovered = b.runtime.DrainRecoveredEffects(ctx, &rd, adoptedEffects, unattendedEffects, true)
	// Only the live rows. The beat's cost is the number of tasks still
	// running, not the length of the history (G33).
	live, bad, err := b.tasks.LiveLedger(ctx)
	if err != nil {
		p.Recovered += b.runtime.DrainRecoveredEffects(ctx, &rd, adoptedEffects, unattendedEffects, false)
		p.StoreErr = err.Error()
		return p
	}
	p.Unreadable = len(bad)
	b.stalls.pruneWorkers(live)
	waitingOnCallback := map[[2]string]bool{}
	for _, r := range live {
		if r.Callback != nil && r.Root != nil {
			waitingOnCallback[[2]string{r.Callback.CallingSessionID, r.Root.SessionID}] = true
		}
	}
	// First collect notes, acceptances and finished results across all live
	// tasks before running slower per-task clock/stall/screen/git checks, so
	// one stalled worker never delays delivering another finished task's report.
	remaining := make([]brokerstate.Record, 0, len(live))
	for _, r := range live {
		p.Watched++
		// A callback has no tab, brief or result.json: its command's exit
		// and its own clock are all there is to watch (callback.go).
		if r.Callback != nil {
			if b.dispatch.TendCallback(ctx, r) {
				p.Settled++
			}
			continue
		}
		switch b.collectNote(ctx, &r) {
		case noteTaken:
			p.Notes++
		case noteRefused:
			p.NotesRefused++
		}
		b.collectAccepted(ctx, &r)
		if settled := b.collectResult(ctx, r); settled {
			p.Settled++
			continue
		}
		remaining = append(remaining, r)
	}
	// Drain non-work-result recovered effects (such as reminders) only after
	// all fresh task results have been collected and delivered.
	p.Recovered += b.runtime.DrainRecoveredEffects(ctx, &rd, adoptedEffects, unattendedEffects, false)
	for _, r := range remaining {
		if b.settleOrphan(ctx, r) {
			p.SpawnFail++
			continue
		}
		r = b.dispatch.NoteChildConversation(ctx, rd, r)
		if ended, expired := b.runtime.TendAssistantReview(ctx, rd, r); ended {
			if expired {
				p.TimedOut++
			}
			continue
		}
		if b.runClocks(ctx, rd, r, &p) {
			continue
		}
		if r.BotWorker() && b.tendWorkerStall(ctx, rd, r, waitingOnCallback[[2]string{r.ChildTerminalID, r.ChildConversationID}], &p) {
			continue
		}
		// After the clocks: a tab the spawn clock judged is not nudged.
		if b.tendStall(ctx, rd, r, &p) {
			continue
		}
	}
	// Observed after the pass has changed what it was going to change, so a
	// task settled above is not observed as though it were still running.
	if still, err := b.tasks.LiveTasks(ctx); err == nil {
		b.observe(ctx, rd, still)
	}
	// After the reading is recorded, so an owner's presence is this pass's.
	p.Todos = b.tendTodos(ctx)
	// Feature Roots left at a dialog, briefed once somebody answered it
	// (root_dialog.go).
	p.RootDialogs = b.coordination.TendRootDialogs(ctx, rd)
	b.reconcileVanishedBotRoots(ctx, rd)
	p.HandoffBoards = b.coordination.TendHandoffBoards(ctx, rd)
	p.StuckOpenings = b.FailStuckOpenings(ctx)
	p.Notices = b.PumpNotices(ctx)
	// Finished children's tabs whose linger is over (linger.go), and — off
	// the beat, when one is due — the reclamation sweep (reclaim.go).
	p.Closed += b.CloseLingers(ctx, rd)
	b.maintenance.reclaimDue(ctx)
	b.coordination.SweepHandoffPackagesDue(ctx)
	// Last, and on one pass in twelve: pending landings whose branch has been
	// merged are recorded landed (landing_detect.go).
	p.Landed = b.maintenance.DetectLandingsDue(ctx, number)
	return p
}

// What collectNote did with a progress.json.
type noteOutcome int

const (
	noteNone noteOutcome = iota
	noteTaken
	noteRefused
)

// collectNote reads the file a child writes when it cannot reach loopback.
//
// The secret is checked here and not by the reader: a file under a directory
// the child owns proves only that somebody who can write there wrote it, and
// this daemon's own task root is writable by this user's other processes too.
//
// A body refused for good — too long, empty, not signed by this task — is
// said, once: one `task.progress.refused` event and a count in the pulse. The
// first version dropped it without a word, so a child whose sentence ran to
// 301 characters looked exactly like a child that had said nothing (G34).
func (b *Service) collectNote(ctx context.Context, r *brokerstate.Record) noteOutcome {
	note, _, ok := b.tasks.Resources.Tasks.ReadProgress(r.ID)
	if !ok {
		return noteNone
	}
	trimmed := strings.TrimSpace(note.Note)
	// The same file read again is an observation, not a note: it was offered
	// to the store the first time it was seen, and offering it every five
	// seconds after that would open a write transaction per child per pass
	// to be told "already have it". The key includes the secret, so a file
	// rewritten with the right secret after a wrong one is looked at afresh.
	key := note.Secret + "\x00" + trimmed
	if b.observed.progressKnown(r.ID, key) {
		return noteNone
	}
	_, hash, err := b.tasks.Record(ctx, r.ID)
	if err != nil {
		return noteNone
	}
	reason := ""
	credential := b.tasks.CheckLocalCredential(r.ID, hash)
	switch {
	case !brokerstate.SecretMatches(hash, note.Secret):
		reason = "bad_secret"
	case errors.Is(credential, task.ErrCredentialUnreadable):
		// Not settled: the same note is read again on a later pass.
		return noteNone
	case credential != nil:
		reason = "task_credential_unavailable"
	case trimmed == "":
		reason = "empty"
	case utf8.RuneCountInString(trimmed) > brokerstate.ProgressLimit:
		reason = "too_long"
	}
	if reason != "" {
		payload, _ := json.Marshal(map[string]any{
			"task": r.ID, "reason": reason, "runes": utf8.RuneCountInString(trimmed), "limit": brokerstate.ProgressLimit,
		})
		if err := b.tasks.Store.Events.Append(ctx, ledger.Event{Kind: "task.progress.refused", Subject: r.ID, Payload: payload}); err != nil {
			// Not settled: the refusal is said on a later pass, when the
			// store can take it, rather than lost to this one.
			return noteNone
		}
		b.observed.settleProgress(r.ID, key)
		return noteRefused
	}
	had, err := b.tasks.Store.Tasks.HasBrokerNote(ctx, r.ID, trimmed)
	if err != nil {
		return noteNone
	}
	if had {
		b.observed.settleProgress(r.ID, key)
		return noteNone
	}
	stored, added, err := b.tasks.Store.Tasks.AppendBrokerNote(ctx, r.ID, trimmed)
	if err != nil {
		return noteNone
	}
	b.observed.settleProgress(r.ID, key)
	if !added {
		return noteNone
	}
	b.tasks.Outbox.PublishProgress(stored)
	if now, err := b.promote(ctx, r.ID); err == nil {
		*r = now
	}
	return noteTaken
}

// collectAccepted reads the receipt a child writes when it cannot reach
// loopback: accepted.json, `{"task_secret": …}`, the shape of progress.json
// (D10). A task that already holds a receipt is not read again, and a body
// refused once is not re-checked every pass.
func (b *Service) collectAccepted(ctx context.Context, r *brokerstate.Record) {
	if !r.AcceptedAt.IsZero() {
		return
	}
	receipt, ok := b.tasks.Resources.Tasks.ReadAccepted(r.ID)
	if !ok || b.observed.acceptedKnown(r.ID, receipt.Secret) {
		return
	}
	now, err := b.tasks.Accept(ctx, r.ID, receipt.Secret)
	if err != nil {
		if ref, ok := err.(model.Refusal); ok && ref.Code != "orchestrator_store_unavailable" && ref.Code != "task_credential_unreadable" {
			b.observed.settleAccepted(r.ID, receipt.Secret)
		}
		return
	}
	b.observed.settleAccepted(r.ID, receipt.Secret)
	*r = now
}

// promote moves a task that has proved it read its briefing — with a signed
// note, the only proof besides `accepted` — from `spawning` to `briefed`, and
// leaves every other state alone. Under mutate, so a promotion never lands on
// a task that finished in the meantime.
func (b *Service) promote(ctx context.Context, id string) (brokerstate.Record, error) {
	return b.tasks.Mutate(ctx, id, "task.briefed", func(r *brokerstate.Record) error {
		if r.State != model.StateSpawning && r.State != model.StateQueued {
			return brokerstate.ErrUnchanged
		}
		r.State = model.StateBriefed
		return nil
	})
}

// Why collect did not settle a task. task.ErrNoResult is the ordinary one.
var (
	ErrResultNotAuthentic = errors.New("result.json is not this task's")
	ErrResultUnreadable   = errors.New("result.json is not readable JSON")
)

// collectResult is the beat's collection: collect, with anything unusual
// logged rather than returned, because nobody is waiting on the answer.
func (b *Service) collectResult(ctx context.Context, r brokerstate.Record) bool {
	settled, err := b.Collect(ctx, r)
	switch {
	case settled, err == nil, errors.Is(err, task.ErrNoResult), errors.Is(err, brokerstate.ErrAlreadyTerminal),
		errors.Is(err, ErrResultNotAuthentic):
	default:
		log.Printf("orchestrator: task %s: %v", r.ID, err)
	}
	return settled
}

// Collect settles a task on the result.json its child wrote, adopting a
// validated one the child never renamed. It is the one place a result enters
// the record — the beat and `/complete` both come here (D15).
func (b *Service) Collect(ctx context.Context, r brokerstate.Record) (bool, error) {
	if r.AssistantReview != nil {
		return b.runtime.CollectAssistantReport(ctx, r)
	}
	if r.Gate != nil || r.Kind == brokerstate.TaskKindVerificationGate {
		return b.coordination.CollectGate(ctx, r)
	}
	result, _, err := b.tasks.Resources.Tasks.ReadResult(r.ID)
	if errors.Is(err, task.ErrNoResult) {
		// A validated result its child never renamed is published here, and
		// only when the marker still binds the exact bytes on disk. Age is not
		// consent, which is why the marker carries a hash and not a timestamp.
		ready, body, ok := b.tasks.Resources.Tasks.ReadReady(r.ID)
		if !ok || !b.Authentic(ctx, r, ready) {
			return false, task.ErrNoResult
		}
		// Create-if-absent (D16): a result.json the child renamed into place
		// meanwhile is the child's, and adoption stands aside for it.
		if err := b.tasks.Resources.Tasks.AdoptReady(r.ID, body); err != nil && !errors.Is(err, task.ErrResultExists) {
			return false, err
		}
		result, _, err = b.tasks.Resources.Tasks.ReadResult(r.ID)
	}
	if err != nil {
		if errors.Is(err, task.ErrNoResult) {
			return false, err
		}
		return false, fmt.Errorf("%w: %v", ErrResultUnreadable, err)
	}
	if result.ReportRound != 0 || !b.Authentic(ctx, r, result) {
		return false, ErrResultNotAuthentic
	}
	if len(result.ReportFiles) > 0 {
		meta, err := session.PersistReportFilesIn(b.tasks.ReportFilesRoot(), filepath.Join("tasks", r.ID), result.ReportFiles)
		if err != nil {
			return false, ErrResultUnreadable
		}
		result.ReportFiles = meta
	}
	result.Secret = ""
	if _, err := b.dispatch.Settle(ctx, r.ID, brokerstate.SettleState(result.Status), "", &result); err != nil {
		return false, err
	}
	return true, nil
}

// Authentic proves a result file was written by the child it claims to be.
//
// Protocol, id and secret, all three. A file that names the right task but
// carries no secret is not a weaker delivery — it is somebody else's file in
// this task's directory, and settling on it would close a task whose child is
// still working.
func (b *Service) Authentic(ctx context.Context, r brokerstate.Record, result task.Result) bool {
	if len(result.InvestigationReport) != 0 {
		report, err := schedulewebhook.ParseInvestigationReport(result.InvestigationReport)
		if err != nil || r.Investigation == nil || r.ScheduleID == "" || report.InvestigationID != r.Investigation.InvestigationID {
			return false
		}
	}
	if result.Protocol != brokerstate.Protocol || result.TaskID != r.ID || result.GateVerdict != nil {
		return false
	}
	switch result.Status {
	case "success", "failure":
	default:
		return false
	}
	_, hash, err := b.tasks.Record(ctx, r.ID)
	if err != nil {
		return false
	}
	return brokerstate.SecretMatches(hash, result.Secret) && b.tasks.CheckLocalCredential(r.ID, hash) == nil
}

// SpawnVerdict decides what four minutes without a signed receipt means
// (docs/design-decisions.md D11).
//
// It used to mean `spawn_failed` on its own, and that was wrong in the ordinary
// case: the briefing tells a child **not** to send heartbeat notes, so a
// healthy child that is simply working said nothing, and a task that had
// started perfectly well was recorded as one that never started. Then it meant
// "the tab is not in a reading that saw some terminal", which was wrong the
// other way: on this Mac the iTerm2 half of every reading fails, so a tmux
// listing that failed too still left a reading with iTerm rows in it, and a
// live child in tmux could be called gone on no evidence about tmux at all.
//
// So it is decided only on positive evidence, and each piece has an owner:
//
//   - the tab is absent, **and the source that owns it** — tmux for a tmux
//     child — answered completely: spawn_failed;
//   - the broker never typed the briefing (Record.Unbriefed): spawn_failed,
//     whatever the reading says. That is not a reading at all — the secret
//     never left the broker and is not kept, so no child can ever sign. The
//     dispatch settles such a task itself; this is the case where that
//     settlement was not written;
//   - anything else — a source that failed, a tab that is there and quiet,
//     a dialog, or a shell — decides nothing. A dialog can be a tool approval
//     after the child read its briefing, even before its acceptance command
//     runs. It does not prove the briefing was never typed. Initial dialogs
//     are handled separately by leftAtDialog. The task's own timeout is the
//     backstop. Wrongly calling a live child dead costs somebody's work; a
//     missed verdict costs a wait.
//
// Measured on a Mac whose iTerm2 listing never completes: an iTerm2 child the
// broker could not brief fell through every case above but the last, and
// ended twelve minutes later as `timeout`, saying nothing of why.
func SpawnVerdict(present, sourceComplete bool, r brokerstate.Record) (model.State, string, bool) {
	switch {
	case !present && sourceComplete:
		return model.StateSpawnFailed, "The child session did not reach a prompt within 4 minutes, and its terminal " +
			"answered completely that the tab is gone. If several sessions were starting at once, they were " +
			"competing for this machine.", true
	case r.Unbriefed:
		return model.StateSpawnFailed, brokerstate.UnbriefedVerdict(r), true
	}
	return "", "", false
}

// runClocks is the two deadlines. It answers true when the task became
// terminal.
func (b *Service) runClocks(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, p *brokerstate.Pulse) bool {
	now := b.tasks.Now()
	// A child left at a dialog is the person's to answer, not the spawn
	// clock's to judge: its tab is watched instead (dialog.go), and only the
	// task's own timeout below ends the wait.
	if r.LeftAtDialog() {
		if b.dispatch.TendDialog(ctx, rd, r, p) {
			return true
		}
	} else if r.State == model.StateSpawning && !r.SpawnedAt.IsZero() && now.Sub(r.SpawnedAt) > brokerstate.ReadyLimit {
		_, present := rd.Session(r.ChildTerminalID)
		if r.ChildTerminalID == "" {
			present = false
		}
		// Completeness is asked of the tab's own source, not of the whole
		// reading (D05 ③). The whole reading is never complete on a Mac whose
		// iTerm2 cannot be asked, and "the reading saw something" says nothing
		// about the one source that could have seen this tab.
		complete := r.ChildTerminalID != "" && rd.SourceComplete(r.ChildBackend)
		if state, why, decided := SpawnVerdict(present, complete, r); decided {
			// The session it opened is closed after the verdict is durable,
			// and the verdict records that it is owed (closeChild).
			if _, ids, err := b.dispatch.SettleResult(ctx, r.ID, state, why, nil, b.CloseChild(r, present)...); err == nil {
				p.SpawnFail++
				for _, res := range b.runtime.RunRecorded(ctx, ids) {
					if res.State == ledger.EffectDone && res.Outcome == "closed" {
						p.Closed++
					}
				}
				return true
			}
		}
	}
	// A scheduled run still at work in its tab is not ended by its clock
	// (scheduled_run.go): only its own result.json ends it then.
	if deadline := r.Deadline(); r.AssistantReview == nil && !deadline.IsZero() && now.After(deadline) && !brokerstate.ScheduledRunStillWorking(rd, r) {
		if _, err := b.dispatch.Settle(ctx, r.ID, model.StateTimeout,
			"The task passed its timeout without writing a result.", nil); err == nil {
			p.TimedOut++
			return true
		}
	}
	return false
}

// CloseChild is the effect that closes what a spawn_failed dispatch opened
// (D11), and only what it can prove it opened — nil when there is nothing
// provably ours to close.
//
// The proof is the id the terminal gave back when this broker made the tab.
// For tmux it is the pane: the adapter closes it only while it is still one of
// the panes of the session named for this task. A tab that has already gone
// left nothing provably ours behind, and a session that merely has our name is
// not proof — a second task whose id shares the first eight characters is
// refused that name by tmux, and closing by name would close the first task's
// tab. For iTerm2 it is the session id iTerm2 answered, which it never gives
// to another session; it is closed only where the launcher can close one
// (itermCloser), and the tab a spawn_failed child leaves behind is otherwise
// an idle assistant per retry (the review of e54e338, F5). The Swift app's
// `3e37e8ec` is why this is done at all: a tab left open was the next spawn's
// failure.
//
// It is an outbox effect (G14): recorded in the transaction that settles the
// task, run after it, and — if this process dies in between — run by the next
// broker, once, rather than never.
func (b *Service) CloseChild(r brokerstate.Record, present bool) []ledger.Effect {
	if r.ChildBackend == "owned" {
		if r.ChildTerminalID == "" || r.ChildConversationID == "" {
			return nil
		}
		payload, _ := json.Marshal(brokerstate.CloseChildEffect{Backend: "owned", Pane: r.ChildTerminalID,
			NativeID: r.ChildConversationID, CWD: brokerstate.ChildCWD(r)})
		return []ledger.Effect{{Kind: brokerstate.EffectCloseChild, Subject: r.ID, Payload: payload}}
	}
	if !present || r.ChildTerminalID == "" || b.host.Launcher == nil {
		return nil
	}
	var c brokerstate.CloseChildEffect
	switch r.ChildBackend {
	case "tmux":
		c = brokerstate.CloseChildEffect{Pane: r.ChildTerminalID, Session: brokerstate.ChildSessionName(r.ID)}
	case "iterm":
		if _, ok := b.host.Launcher.(brokerstate.ItermCloser); !ok {
			return nil
		}
		if r.BotWorker() && r.ChildConversationID == "" {
			return nil
		}
		c = brokerstate.CloseChildEffect{Backend: "iterm", Pane: r.ChildTerminalID, Before: b.tasks.Now().Unix()}
	default:
		return nil
	}
	if r.BotWorker() {
		c.WorkConversation = r.ChildConversationID
	}
	payload, _ := json.Marshal(c)
	return []ledger.Effect{{Kind: brokerstate.EffectCloseChild, Subject: r.ID, Payload: payload}}
}

// settleOrphan settles a task still `queued` whose dispatcher has provably
// gone. No durable terminal binding exists from which to resume the
// dispatch; leaving it to its timeout would hold its claims for hours
// against a tab that will never open. "Provably" is the store's answer that
// the process is not running — an owner this Mac cannot account for is left
// alone (DG-7).
func (b *Service) settleOrphan(ctx context.Context, r brokerstate.Record) bool {
	if r.State != model.StateQueued || r.Dispatcher == "" || !b.tasks.Store.Outbox.OwnerGone(r.Dispatcher) {
		return false
	}
	_, err := b.dispatch.Settle(ctx, r.ID, model.StateSpawnFailed,
		"The daemon that admitted this task stopped before it recorded an open child tab. Dispatch it again.", nil)
	return err == nil
}
