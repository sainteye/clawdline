package beatsvc

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/botsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/capacity"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

const (
	// stallIdleLimit is how long a briefed, unsigned child must read idle,
	// continuously, before it is nudged. A child that reads its briefing
	// draws a working line within seconds and signs within a minute or two;
	// five minutes of an empty prompt is not a child reading files.
	StallIdleLimit = 5 * time.Minute
	// stallReportLimit is how long it must then stay idle and unsigned after
	// the nudge before its root is told. The nudge is one turn: a child that
	// answers it signs inside that turn.
	stallReportLimit = 5 * time.Minute
)

// stallWatch is the beat's memory of since when each candidate's screen has
// read idle. In memory on purpose: a restart forgets it and the interval
// starts again, which only ever waits longer.
type stallWatch struct {
	mu   sync.Mutex
	idle map[string]time.Time
	work map[string]workerActivity
}

const AssistantWorkStalled = "stalled"

type workerActivity struct {
	quietSince  time.Time
	transcript  time.Time
	acceptedAt  time.Time
	reportRound int
	gitAt       time.Time
	gitState    string
}

func (w *stallWatch) worker(id string) workerActivity {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.work[id]
}

func (w *stallWatch) setWorker(id string, activity workerActivity) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if activity.quietSince.IsZero() {
		delete(w.work, id)
		return
	}
	if w.work == nil {
		w.work = map[string]workerActivity{}
	}
	w.work[id] = activity
}

func (w *stallWatch) pruneWorkers(live []brokerstate.Record) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.work) == 0 {
		return
	}
	ids := make(map[string]bool, len(live))
	for _, r := range live {
		ids[r.ID] = true
	}
	for id := range w.work {
		if !ids[id] {
			delete(w.work, id)
		}
	}
}

func workerStallCandidate(r brokerstate.Record) bool {
	return r.BotWorker() && r.State == model.StateBriefed && r.AwaitingDialogSince.IsZero() &&
		(!r.AwaitingDispatcher() || r.AssistantReview.DeliveryUnknown)
}

// The inventory owns transcript timestamps. The beat owns the uninterrupted
// quiet interval, and starts it over after a restart or an unreadable pass.
// A working spinner alone is not progress. A known dialog or callback is an
// intentional wait, so it contributes no time to that interval.
func (b *Service) tendWorkerStall(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, waitingOnCallback bool, p *brokerstate.Pulse) bool {
	s, present := rd.Session(r.ChildTerminalID)
	if !workerStallCandidate(r) || !present || !brokerstate.SameAssistantWorkSession(r, s) || waitingOnCallback ||
		s.Observation.Freshness == session.FreshnessUnverified || s.Observation.Freshness == session.FreshnessMissing ||
		s.State == session.StateWaiting || (!s.Activity.Known() && s.State != session.StateIdle) {
		b.stalls.setWorker(r.ID, workerActivity{})
		return false
	}
	now := b.tasks.Now()
	a := b.stalls.worker(r.ID)
	round := 0
	if r.AssistantReview != nil {
		round = r.ExpectedReportRound()
	}
	if a.quietSince.IsZero() || a.transcript != s.Activity.At || a.reportRound != round || a.acceptedAt != r.AcceptedAt {
		a.quietSince, a.transcript, a.reportRound, a.acceptedAt = now, s.Activity.At, round, r.AcceptedAt
	}
	idle := time.Duration(capacity.MaximumBotWorkerIdleSeconds) * time.Second
	due := now.Sub(a.quietSince) >= idle
	// Avoid repeated Git scans while the transcript is moving. Always
	// refresh an isolated checkout before deciding it has stalled.
	scanGit := a.gitAt.IsZero() || now.Sub(a.quietSince) >= StallIdleLimit && now.Sub(a.gitAt) >= StallIdleLimit
	if r.Worktree != nil && (due || scanGit) {
		state, err := b.tasks.Resources.Git.WorktreeActivity(ctx, r.Worktree.Path)
		if err != nil {
			b.stalls.setWorker(r.ID, workerActivity{})
			return false
		}
		if a.gitState != state {
			a.quietSince, due = now, false
		}
		a.gitAt, a.gitState = now, state
	}
	b.stalls.setWorker(r.ID, a)
	if !due {
		return false
	}
	why := fmt.Sprintf("The worker stalled after %d minutes without observed progress. / 工作 Session 持續 %d 分鐘沒有可觀察到的進展，任務已結束。",
		int(idle/time.Minute), int(idle/time.Minute))
	_, ids, err := b.dispatch.SettleGuarded(ctx, r.ID, model.StateFailure, why, nil, func(current *brokerstate.Record) error {
		if !workerStallCandidate(*current) || current.ChildTerminalID != r.ChildTerminalID ||
			current.ChildConversationID != r.ChildConversationID || current.AcceptedAt != r.AcceptedAt ||
			current.AssistantReview != nil && current.ExpectedReportRound() != round {
			return botsvc.ErrReviewChanged
		}
		if current.Stall == nil {
			current.Stall = &brokerstate.Stall{}
		}
		current.Stall.ReportedAt = now
		if current.AssistantReview != nil {
			current.AssistantReview.EndReason = AssistantWorkStalled
		}
		return nil
	}, b.CloseChild(r, present)...)
	if err != nil {
		LogWorkerPreservationFailure(r.ID, err)
		return false
	}
	b.stalls.setWorker(r.ID, workerActivity{})
	p.Stalled++
	b.runtime.RunRecorded(ctx, ids)
	return true
}

// since records one reading and answers since when the task has read idle
// without a break, or false when this reading was not idle.
func (w *stallWatch) since(id string, idle bool, now time.Time) (time.Time, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !idle {
		delete(w.idle, id)
		return time.Time{}, false
	}
	if w.idle == nil {
		w.idle = map[string]time.Time{}
	}
	at, ok := w.idle[id]
	if !ok {
		w.idle[id] = now
		at = now
	}
	return at, true
}

func (w *stallWatch) forget(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.idle, id)
}

// StallCandidate is a task whose briefing was typed and which has signed
// nothing since.
func StallCandidate(r brokerstate.Record) bool {
	return r.ChildBackend != "owned" && r.State == model.StateSpawning && r.AcceptedAt.IsZero() && !r.Unbriefed && r.AwaitingDialogSince.IsZero() &&
		r.ChildTerminalID != "" && !r.SpawnedAt.IsZero()
}

// tendStall is the beat's look at one live task. It answers true when the
// task became terminal.
func (b *Service) tendStall(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, p *brokerstate.Pulse) bool {
	if !StallCandidate(r) {
		b.stalls.forget(r.ID)
		b.heldBriefs.drop(r.ID)
		return false
	}
	if r.Stalled() {
		return b.reportStall(ctx, rd, r, p)
	}
	switch b.briefingHeld(ctx, rd, r) {
	case heldInComposer:
		// Held text is not idle, and not a child at work either.
		b.stalls.forget(r.ID)
		return b.tendHeld(ctx, rd, r, p)
	case heldCovered:
		// A dialog over a held briefing is no time the briefing was given:
		// its grace starts again once the dialog goes.
		b.heldBriefs.forget(r.ID)
		b.markCovered(ctx, r)
		b.stalls.forget(r.ID)
		return false
	}
	b.heldBriefs.forget(r.ID)
	now := b.tasks.Now()
	since, idle := b.stalls.since(r.ID, b.ChildIdle(ctx, rd, r), now)
	if !idle {
		return false
	}
	if r.Stall == nil || r.Stall.NudgedAt.IsZero() {
		if now.Sub(since) >= StallIdleLimit {
			b.nudge(ctx, r, p)
		}
		return false
	}
	if since.Before(r.Stall.NudgedAt) {
		since = r.Stall.NudgedAt
	}
	if now.Sub(since) < stallReportLimit {
		return false
	}
	return b.markStalled(ctx, rd, r, now, p)
}

// markStalled records the decision to tell the root, then settles it.
func (b *Service) markStalled(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, now time.Time, p *brokerstate.Pulse) bool {
	marked, err := b.tasks.Mutate(ctx, r.ID, "task.stalled", func(t *brokerstate.Record) error {
		if !StallCandidate(*t) || t.Stalled() {
			return brokerstate.ErrUnchanged
		}
		if t.Stall == nil {
			t.Stall = &brokerstate.Stall{}
		}
		t.Stall.ReportedAt = now
		return nil
	})
	if err != nil || !marked.Stalled() || marked.State != model.StateSpawning {
		return false
	}
	return b.reportStall(ctx, rd, marked, p)
}

// ChildIdle is one reading of the child's own screen: idle only on positive
// evidence — the tab is in the reading, its screen answered, the assistant's
// prompt is drawn with nothing in it, and nothing on it is a menu.
func (b *Service) ChildIdle(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record) bool {
	if _, present := rd.Session(r.ChildTerminalID); !present || !b.host.CanReadScreen() {
		return false
	}
	screen, ok := b.host.CaptureScreen(ctx, r.ChildTerminalID)
	if !ok {
		return false
	}
	assistant := session.Assistant(r.Assistant)
	state, _ := session.ReadState(screen, assistant)
	return state == session.StateIdle && !brokerstate.Choosing(screen, assistant) &&
		brokerstate.ReadComposer(screen, assistant) == outboxsvc.ComposerEmpty
}

// nudge records the one nudge and then types it, through the same lane every
// typed line takes (b.Type). A typing that fails is recorded and not retried.
func (b *Service) nudge(ctx context.Context, r brokerstate.Record, p *brokerstate.Pulse) {
	now := b.tasks.Now()
	// Recorded by this call and no other: a beat that read the task before
	// another's nudge was written finds it there, and types nothing.
	recorded := false
	_, err := b.tasks.Mutate(ctx, r.ID, "task.nudged", func(t *brokerstate.Record) error {
		recorded = false
		if !StallCandidate(*t) || (t.Stall != nil && !t.Stall.NudgedAt.IsZero()) {
			return brokerstate.ErrUnchanged
		}
		t.Stall = &brokerstate.Stall{NudgedAt: now}
		recorded = true
		return nil
	})
	if err != nil || !recorded {
		return
	}
	p.Nudged++
	if err := b.host.TypeLine(ctx, r.ChildTerminalID, b.nudgeLine(r)); err != nil {
		_, _ = b.tasks.Mutate(ctx, r.ID, "task.nudge.failed", func(t *brokerstate.Record) error {
			if t.Stall == nil {
				return brokerstate.ErrUnchanged
			}
			t.Stall.NudgeError = brokerstate.Truncate(err.Error(), 300)
			return nil
		})
	}
}

// nudgeLine is the one line typed at a child that stopped after its briefing.
func (b *Service) nudgeLine(r brokerstate.Record) string {
	return fmt.Sprintf("You stopped after your Clawdline briefing without signing for it, and this tab has been idle "+
		"for %d minutes. Read %s and follow it exactly, starting with the receipt; the task secret is in your "+
		"first message.", int(StallIdleLimit/time.Minute), filepath.Join(b.tasks.Resources.Tasks.Path(r.ID), "CHILD.md"))
}

// reportStall ends a stalled task and opens its root's notice, in one
// settlement, and closes the tab it leaves when this pass's reading shows it.
func (b *Service) reportStall(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, p *brokerstate.Pulse) bool {
	_, present := rd.Session(r.ChildTerminalID)
	_, ids, err := b.dispatch.SettleResult(ctx, r.ID, model.StateSpawnFailed, stalledVerdict(r), nil, b.CloseChild(r, present)...)
	if err != nil {
		return false
	}
	b.stalls.forget(r.ID)
	b.heldBriefs.drop(r.ID)
	p.Stalled++
	p.SpawnFail++
	for _, res := range b.runtime.RunRecorded(ctx, ids) {
		if res.State == ledger.EffectDone && res.Outcome == "closed" {
			p.Closed++
		}
	}
	return true
}

// stalledVerdict is the sentence the task ends with.
func stalledVerdict(r brokerstate.Record) string {
	if br := r.Briefing; br != nil && !br.HeldSince.IsZero() && (r.Stall == nil || r.Stall.NudgedAt.IsZero()) {
		return heldVerdict(*br)
	}
	nudge := "was nudged once"
	if r.Stall != nil && r.Stall.NudgeError != "" {
		nudge = "could not be nudged (" + r.Stall.NudgeError + ")"
	}
	return fmt.Sprintf("The child stalled: its briefing was typed, it never signed for it, and its tab sat idle at an "+
		"empty prompt for %d minutes, %s, and stayed idle %d minutes more. Respawn it, or dispatch it again.",
		int(StallIdleLimit/time.Minute), nudge, int(stallReportLimit/time.Minute))
}

// heldVerdict says what happened to a briefing that never left the composer:
// how many times the beat pressed Enter on it and whether the last press
// failed, whether a dialog covered it for a while, and whether the daemon was
// not running for part of the time it was held.
func heldVerdict(br brokerstate.Briefing) string {
	presses := fmt.Sprintf("the broker pressed Enter on it %d %s", br.Enters, plural(br.Enters, "time", "times"))
	if br.Enters == 0 {
		presses = "the broker could not press Enter on it"
	}
	if br.EnterError != "" {
		presses += " (the last press failed: " + br.EnterError + ")"
	}
	var also []string
	if !br.CoveredAt.IsZero() {
		also = append(also, "a dialog covered it for a while, and those minutes were not counted")
	}
	if !br.ResumedAt.IsZero() {
		also = append(also, "the daemon was not running for part of the time it was held, and that time was not counted")
	}
	extra := ""
	if len(also) > 0 {
		extra = " Meanwhile " + strings.Join(also, "; ") + "."
	}
	return fmt.Sprintf("The child stalled: its briefing was typed into its composer and never submitted. After the "+
		"send's own presses, %s, and %d seconds after the last press it was still held there, unsigned.%s "+
		"Respawn it, or dispatch it again.", presses, BriefHeldGraceSecondsLimit, extra)
}

// latestHeld is the last time the record shows the briefing held.
func latestHeld(br brokerstate.Briefing) time.Time {
	at := br.HeldSince
	for _, t := range []time.Time{br.LastEnterAt, br.CoveredAt, br.ResumedAt} {
		if t.After(at) {
			at = t
		}
	}
	return at
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// NoticeKind is the `kind` a task's notice is typed and listed with.
func NoticeKind(r brokerstate.Record) string {
	if r.Stalled() {
		return "task_stalled"
	}
	return "task_finished"
}

const (
	// briefEnterLimit is how many times the beat presses Enter on a held
	// briefing. The send itself already pressed it up to four times in a
	// second; these are spread over a minute and a half, past a redraw.
	BriefEnterLimit = 3
	// briefHeldGraceSecondsLimit is how long after the last press — read
	// held, continuously, by this process — an unsigned task is ended. It
	// gives the last press time to show what it did.
	BriefHeldGraceSecondsLimit = 60
	// briefEnterEvery is the least time between two presses, and between the
	// first held reading and the first press.
	briefEnterEvery = 20 * time.Second
)

// heldReading is one reading of a child's screen as a held briefing.
type heldReading int

const (
	heldNot        heldReading = iota // no evidence the composer holds it
	heldInComposer                    // the composer holds this task's briefing
	heldCovered                       // a dialog is up over a briefing already seen held
)

// briefingHeld is one reading of the child's own screen: heldInComposer only
// on positive evidence that its composer still holds this task's briefing —
// the tab is in the reading, its screen answered, no dialog is up, and the
// input line is a composer an Enter submits to that holds the task's id or a
// paste placeholder (terminal.HoldsTyped). A dialog over a briefing the
// record already holds is heldCovered. Anything else is heldNot.
func (b *Service) briefingHeld(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record) heldReading {
	if _, present := rd.Session(r.ChildTerminalID); !present || !b.host.CanReadScreen() {
		return heldNot
	}
	screen, ok := b.host.CaptureScreen(ctx, r.ChildTerminalID)
	if !ok {
		return heldNot
	}
	if brokerstate.Choosing(screen, session.Assistant(r.Assistant)) {
		if r.Briefing != nil && !r.Briefing.HeldSince.IsZero() {
			return heldCovered
		}
		return heldNot
	}
	if b.host.TerminalIO != nil && b.host.TerminalIO.HoldsTyped(screen, r.ID) {
		return heldInComposer
	}
	return heldNot
}

// markCovered records, once, that a dialog was seen over a held briefing.
func (b *Service) markCovered(ctx context.Context, r brokerstate.Record) {
	if r.Briefing == nil || !r.Briefing.CoveredAt.IsZero() {
		return
	}
	now := b.tasks.Now()
	_, _ = b.tasks.Mutate(ctx, r.ID, "task.brief.covered", func(t *brokerstate.Record) error {
		if !StallCandidate(*t) || t.Briefing == nil || t.Briefing.HeldSince.IsZero() || !t.Briefing.CoveredAt.IsZero() {
			return brokerstate.ErrUnchanged
		}
		t.Briefing.CoveredAt = now
		return nil
	})
}

// heldWatch is this process's memory of its held briefings: since when each
// has read held without a break, which it has read held at all, and when the
// process first passed. In memory on purpose, as stallWatch is: a restart
// forgets it, and the grace starts again, which only ever waits longer.
type heldWatch struct {
	mu   sync.Mutex
	born time.Time
	held map[string]time.Time
	seen map[string]bool
}

// boot records when this process first passed.
func (w *heldWatch) boot(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.born.IsZero() {
		w.born = now
	}
}

// read records one held reading. It answers since when the task has read
// held without a break, when this process began, and whether this is the
// first held reading of the task by this process.
func (w *heldWatch) read(id string, now time.Time) (since, born time.Time, first bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.held == nil {
		w.held, w.seen = map[string]time.Time{}, map[string]bool{}
	}
	if w.born.IsZero() {
		w.born = now
	}
	at, ok := w.held[id]
	if !ok {
		w.held[id], at = now, now
	}
	first = !w.seen[id]
	w.seen[id] = true
	return at, w.born, first
}

// forget ends a run of held readings; the task stays seen.
func (w *heldWatch) forget(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.held, id)
}

// drop lets go of a task that is no longer a candidate.
func (w *heldWatch) drop(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.held, id)
	delete(w.seen, id)
}

// tendHeld is the beat's answer to a held briefing: record when it was first
// seen held, press Enter, recorded first, at most briefEnterLimit times, and
// end the task only once every press was made and it has read held for
// briefHeldGraceSecondsLimit since the last one. It answers true when the
// task became terminal.
func (b *Service) tendHeld(ctx context.Context, rd brokerstate.Reading, r brokerstate.Record, p *brokerstate.Pulse) bool {
	now := b.tasks.Now()
	watched, born, first := b.heldBriefs.read(r.ID, now)
	if first && r.Briefing != nil && !r.Briefing.HeldSince.IsZero() && r.Briefing.ResumedAt.IsZero() &&
		born.Sub(latestHeld(*r.Briefing)) > briefEnterEvery {
		// Held before this process began: the daemon was not running for
		// part of it. Recorded for the verdict; the grace starts again anyway.
		if marked, err := b.tasks.Mutate(ctx, r.ID, "task.brief.resumed", func(t *brokerstate.Record) error {
			if !StallCandidate(*t) || t.Briefing == nil || !t.Briefing.ResumedAt.IsZero() {
				return brokerstate.ErrUnchanged
			}
			t.Briefing.ResumedAt = now
			return nil
		}); err == nil && marked.Briefing != nil {
			r = marked
		}
	}
	if r.Briefing == nil || r.Briefing.HeldSince.IsZero() {
		marked, err := b.tasks.Mutate(ctx, r.ID, "task.brief.held", func(t *brokerstate.Record) error {
			if !StallCandidate(*t) || (t.Briefing != nil && !t.Briefing.HeldSince.IsZero()) {
				return brokerstate.ErrUnchanged
			}
			if t.Briefing == nil {
				t.Briefing = &brokerstate.Briefing{}
			}
			t.Briefing.HeldSince = now
			return nil
		})
		if err != nil || marked.Briefing == nil {
			return false
		}
		r = marked
	}
	br := *r.Briefing
	last := br.HeldSince
	if br.LastEnterAt.After(last) {
		last = br.LastEnterAt
	}
	if !b.host.CanSubmitHeld() || br.Enters >= BriefEnterLimit {
		graceFrom := last
		if watched.After(graceFrom) {
			graceFrom = watched
		}
		if now.Sub(graceFrom) >= BriefHeldGraceSecondsLimit*time.Second {
			return b.markStalled(ctx, rd, r, now, p)
		}
		return false
	}
	if now.Sub(last) < briefEnterEvery {
		return false
	}
	recorded := false
	_, err := b.tasks.Mutate(ctx, r.ID, "task.brief.enter", func(t *brokerstate.Record) error {
		recorded = false
		if !StallCandidate(*t) || t.Briefing == nil || t.Briefing.Enters >= BriefEnterLimit ||
			now.Sub(t.Briefing.LastEnterAt) < briefEnterEvery {
			return brokerstate.ErrUnchanged
		}
		t.Briefing.Enters++
		t.Briefing.LastEnterAt = now
		t.Briefing.EnterError = ""
		recorded = true
		return nil
	})
	if err != nil || !recorded {
		return false
	}
	if err := b.host.TerminalIO.SubmitHeld(ctx, r.ChildTerminalID, r.ID); err != nil {
		_, _ = b.tasks.Mutate(ctx, r.ID, "task.brief.enter.failed", func(t *brokerstate.Record) error {
			if t.Briefing == nil {
				return brokerstate.ErrUnchanged
			}
			t.Briefing.EnterError = brokerstate.Truncate(err.Error(), 300)
			return nil
		})
	}
	return false
}
