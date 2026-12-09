package beatsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// LingerDefault is the Swift app's `orchestrator_child_linger`, 180 seconds
// (Config.swift:478).
const LingerDefault = 180 * time.Second

// lingerRestartGrace is the Swift app's `restartGrace` (Orchestrator.swift:6567).
const lingerRestartGrace = 20 * time.Second

// ItermCloseQuiet is how long no iTerm2 close is made after one iTerm2 did not
// answer. Such a close has already held the beat for its whole limit, and
// while iTerm2 is that busy — or holding a dialog for a person — the next
// close would only do the same.
const ItermCloseQuiet = time.Minute

// LingerGiveUp is how long past its deadline a linger nothing could decide is
// still asked about. An iTerm2 tab a person closed is never seen again, and on
// a Mac where one window will not list, never seen gone either; after a day
// the row is dropped with the reason, and the tab — if it is there at all — is
// left as it is.
const LingerGiveUp = 24 * time.Hour

func (b *Service) ChildLinger() time.Duration {
	if b.host.Settings != nil {
		if d, ok := b.host.Settings.ChildLinger(); ok {
			return d
		}
	}
	return LingerDefault
}

// TabEnd is one way a task can end, and what that end does to its tab.
type TabEnd struct {
	End  model.State
	Plan brokerstate.TabPlan
}

// The two settings a task's tab rules come from, named wherever the policy is
// read so that a reader knows which one to change.
const (
	TabSettingLinger          = "orchestrator_child_linger"
	TabSettingCloseTab        = "close_tab"
	TabSettingAssistantReview = "bot_work_continuation"
)

// TabEndStates are the ends a task that started can reach, in the order both
// CHILD.md and the task's answer state them. spawn_failed is not one of them:
// it is an end that happened instead of the work, and it reaches
// TabPolicy.Applied on its own.
var TabEndStates = []model.State{model.StateSuccess, model.StateFailure, model.StateTimeout, model.StateCancelled}

// TabPolicy is one task's whole tab policy: which setting decided it, what
// each way of ending does, and — once the task has ended — the rule that
// applied and when the close it asks for falls due.
//
// One value, and that is the point. The task's answer on the wire is
// projected from it (contract.BrokerTab, brokerTab) and the settlement's event
// carries the plan it chose: neither is a description of the other, so there
// is no second description to drift. What they could still both be is wrong
// together, and the only place that can be fixed is tabPolicy's own table.
// CHILD.md no longer states it: the briefing a child copies from holds only
// the work.
type TabPolicy struct {
	// Setting is `orchestrator_child_linger` or a schedule's `close_tab`, and
	// Value is what it was set to: the linger's seconds, "-1" when it is off,
	// or one of close_tab's three words.
	Setting string
	Value   string
	// Ends is what each of tabEndStates does to this tab.
	Ends []TabEnd
	// Decided says the task has ended, and Applied is the end that happened
	// with the rule it chose. Before that there is no single rule to name:
	// which one applies is still the task's to decide by how it ends.
	Decided bool
	Applied TabEnd
	// CloseAt is when the close falls due. For a child linger, it comes from
	// the pending store row and is zero once that row has been consumed.
	CloseAt time.Time
}

// TabPolicyOf answers one task's whole policy, the value CHILD.md and the
// task's answer are both made of.
func TabPolicyOf(r brokerstate.Record, linger time.Duration) TabPolicy {
	p := TabPolicy{Setting: TabSettingLinger, Value: strconv.FormatInt(int64(linger/time.Second), 10)}
	if linger < 0 {
		p.Value = "-1"
	}
	if r.ScheduleID != "" {
		p.Setting, p.Value = TabSettingCloseTab, r.ScheduleTabClosePolicy()
	}
	if r.AssistantReview != nil {
		p.Setting, p.Value = TabSettingAssistantReview, "true"
	}
	for _, end := range TabEndStates {
		p.Ends = append(p.Ends, TabEnd{End: end, Plan: brokerstate.TabPolicy(r, end, linger)})
	}
	if r.State.Terminal() {
		p.Decided = true
		p.Applied = TabEnd{End: r.State, Plan: brokerstate.TabPolicy(r, r.State, linger)}
		if p.Applied.Plan.Close && p.Applied.Plan.Rule != brokerstate.TabRuleLinger && !r.FinishedAt.IsZero() {
			p.CloseAt = r.FinishedAt.Add(p.Applied.Plan.After)
		}
	}
	return p
}

// TabPolicy answers the current rules and the stored deadline of a pending
// child close. A later settings change cannot move or cancel that deadline.
func (b *Service) TabPolicy(ctx context.Context, r brokerstate.Record) TabPolicy {
	linger := b.ChildLinger()
	if b.tasks.Store != nil && r.KeepsChildRecord() {
		if pending, err := b.tasks.Store.Handovers.Lingers(ctx); err == nil {
			for _, row := range pending {
				if row.Task == r.ID {
					p := TabPolicyOf(r, row.Deadline.Sub(row.CreatedAt))
					p.CloseAt = row.Deadline
					return p
				}
			}
		}
	}
	return TabPolicyOf(r, linger)
}

// TabPlanSentence is one plan in words — the same words in the task's answer
// and in anything else that reads a plan back to a person.
func TabPlanSentence(p brokerstate.TabPlan) string {
	switch {
	case p.Rule == brokerstate.TabRuleOwnedTimeout:
		return "stopped when its timeout expires; history is retained"
	case p.Rule == brokerstate.TabRuleAssistantReview && p.Close:
		return "stopped when the dispatcher closes the task or its deadline expires"
	case p.Rule == brokerstate.TabRuleCancelled:
		return "stopped and closed when it is cancelled"
	case p.Close && p.After > 0:
		return fmt.Sprintf("closed about %d seconds after it ends", int64(p.After/time.Second))
	case p.Close:
		return "closed as soon as it is at rest"
	}
	return "left open"
}

// LingerFor is the close a settlement owes its child's tab, if any: what
// tabPolicy asks for, of a tab this broker can prove it opened and can close.
// A spawn_failed child is closed by the settlement itself (closeChild), and
// owes no linger.
func (b *Service) LingerFor(r brokerstate.Record, now time.Time) (ledger.Linger, bool) {
	plan := brokerstate.TabPolicy(r, r.State, b.ChildLinger())
	if !plan.Close || plan.Rule == brokerstate.TabRuleAssistantReview || r.State == model.StateSpawnFailed || r.State == model.StateCancelled || (r.ChildBackend == "owned" && r.State == model.StateTimeout) || r.ChildTerminalID == "" || (r.ChildBackend != "owned" && b.host.Launcher == nil) {
		return ledger.Linger{}, false
	}
	l := ledger.Linger{Task: r.ID, Backend: r.ChildBackend, Pane: r.ChildTerminalID,
		Deadline: now.Add(plan.After), CreatedAt: now}
	switch r.ChildBackend {
	case "owned":
		if r.ChildConversationID == "" {
			return ledger.Linger{}, false
		}
		l.Session = r.ChildConversationID
	case "tmux":
		l.Session = brokerstate.ChildSessionName(r.ID)
	case "iterm":
		if _, ok := b.host.Launcher.(brokerstate.ItermCloser); !ok {
			return ledger.Linger{}, false
		}
	default:
		return ledger.Linger{}, false
	}
	return l, true
}

// LingerWatch is what the beat has seen of one lingering tab since its task
// ended. It is how "nobody has used it since" is told: the child's last turn
// ends at rest, so a turn that begins after the tab was seen at rest, or a
// different conversation in it, is somebody else's — a person who went on
// working in the tab, a root that sent it a message. Such a tab is left to
// them. Waiting is not counted: an assistant can put a question or a notice on
// its own screen without anybody having typed, and it only holds the close
// back. It is kept in memory: a restart forgets it, and the next close is then
// decided on the tab's state alone, as before.
type LingerWatch struct {
	idle         bool
	conversation string
	takenOver    string
}

func (w *LingerWatch) see(s session.Session) {
	if s.ConversationID != "" {
		switch {
		case w.conversation == "":
			w.conversation = s.ConversationID
		case s.ConversationID != w.conversation && w.takenOver == "":
			w.takenOver = "another conversation is running in it"
		}
	}
	switch s.State {
	case session.StateIdle:
		w.idle = true
	case session.StateWorking:
		if w.idle && w.takenOver == "" {
			w.takenOver = "a turn began in it after the child's last one had ended"
		}
	}
}

// LingerMemory is what closeLingers keeps between passes: each lingering tab's
// lingerWatch, and when an iTerm2 close may next be made. It is locked because
// a pass that overlaps another is counted, not refused (observe.go), and two
// passes writing one map at once would stop the daemon.
type LingerMemory struct {
	mu         sync.Mutex
	watch      map[string]*LingerWatch
	quietUntil time.Time
}

// observe records what this reading shows of every lingering tab, due or not,
// and forgets the tabs no longer owed a close.
func (m *LingerMemory) observe(rows []ledger.Linger, rd brokerstate.Reading) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.watch == nil {
		m.watch = map[string]*LingerWatch{}
	}
	owed := make(map[string]bool, len(rows))
	for _, l := range rows {
		owed[l.Task] = true
		w := m.watch[l.Task]
		if w == nil {
			w = &LingerWatch{}
			m.watch[l.Task] = w
		}
		if s, present := rd.Session(l.Pane); present {
			w.see(s)
		}
	}
	for task := range m.watch {
		if !owed[task] {
			delete(m.watch, task)
		}
	}
}

// seen is a copy of what has been seen of one tab.
func (m *LingerMemory) seen(task string) LingerWatch {
	m.mu.Lock()
	defer m.mu.Unlock()
	if w := m.watch[task]; w != nil {
		return *w
	}
	return LingerWatch{}
}

func (m *LingerMemory) forget(task string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.watch, task)
}

// quiet is whether an iTerm2 close must wait at now; quietFor starts the wait.
func (m *LingerMemory) quiet(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return now.Before(m.quietUntil)
}

func (m *LingerMemory) quietFor(now time.Time, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.quietUntil = now.Add(d)
}

// lingerStep is what one due linger becomes on one reading.
type lingerStep int

const (
	lingerWait  lingerStep = iota // decide on a later reading
	LingerGone                    // nothing of the child's is left to close
	lingerLeave                   // somebody else is using it; it is theirs
	lingerClose
)

// LingerStepFor decides one due linger, for either backend.
//
//   - Absent is decided only by a reading that saw terminals and whose source
//     for this tab answered completely. On a Mac where iTerm2 will not list
//     one window, an iTerm2 tab not seen is not a tab gone, and it waits.
//   - Present needs no complete answer: the tab was seen, by its own id. It is
//     left alone for good when a different assistant is running in it or it
//     has been used since the task ended (lingerWatch), and closed only while
//     it is plainly at rest. Working is the child still finishing a turn;
//     waiting is a question somebody may be about to answer; unknown is a
//     screen this daemon could not read — and a close on unknown is the
//     removal on unknown DG-7 forbids.
func LingerStepFor(l ledger.Linger, rd brokerstate.Reading, w LingerWatch, assistant string) (lingerStep, string) {
	s, present := rd.Session(l.Pane)
	if !present {
		if (l.Backend == "owned" || len(rd.Sessions) > 0) && rd.SourceComplete(l.Backend) {
			return LingerGone, "its terminal answered completely and the tab is not there"
		}
		return lingerWait, ""
	}
	if l.Backend == "owned" && (s.ConversationID != l.Session || s.Backend != session.BackendOwned || s.Binding != session.BindingProtocol) {
		return lingerLeave, "another native conversation is bound to the owned row"
	}
	if s.IsAssistant() && assistant != "" && string(s.Assistant) != assistant {
		return lingerLeave, "a different assistant is running in it"
	}
	if w.takenOver != "" {
		return lingerLeave, w.takenOver
	}
	if s.State != session.StateIdle {
		return lingerWait, ""
	}
	return lingerClose, ""
}

// CloseLingers closes the tabs whose linger is over, and answers how many
// closes it recorded. It runs on the beat, against the pass's one reading.
//
// At most one iTerm2 close is made per pass, and none for itermCloseQuiet
// after one iTerm2 did not answer: an iTerm2 close holds the beat for as long
// as iTerm2 takes, and a busy iTerm2 would otherwise hold it once per tab.
func (b *Service) CloseLingers(ctx context.Context, rd brokerstate.Reading) int {
	now := b.tasks.Now()
	if b.LingerStarted.IsZero() {
		b.LingerStarted = now
	}
	rows, err := b.tasks.Store.Handovers.Lingers(ctx)
	if err != nil {
		return 0
	}
	b.Lingers.observe(rows, rd)
	n := 0
	itermTaken := false
	for _, l := range rows {
		due := l.Deadline
		if !due.After(b.LingerStarted) {
			// It passed while no broker was watching: the first reading of
			// this one decides, not the clock that ran out in the dark.
			due = b.LingerStarted.Add(lingerRestartGrace)
		}
		if now.Before(due) {
			continue
		}
		iterm := l.Backend == "iterm"
		// The record is read only for a tab that is there: a row nothing can
		// decide yet costs the pass nothing but this lookup.
		var r brokerstate.Record
		_, present := rd.Session(l.Pane)
		// A tab that is gone is read too when it may owe its conversation's
		// archive: that is decided from the record (conversation_archive.go).
		if present || rd.SourceComplete(l.Backend) {
			if held, _, err := b.tasks.Record(ctx, l.Task); err == nil {
				r = held
			}
		}
		step, why := LingerStepFor(l, rd, b.Lingers.seen(l.Task), r.Assistant)
		if r.BotWorker() || (present && r.ID == "") {
			step, why = lingerLeave, "work_close_requires_audit"
		}
		if step == lingerClose && iterm && (itermTaken || b.Lingers.quiet(now)) {
			continue
		}
		body := map[string]any{"task": l.Task, "backend": l.Backend, "pane": l.Pane, "session": l.Session,
			"deadline": l.Deadline.Unix(), "present": present}
		if why != "" {
			body["why"] = why
		}
		var effects []ledger.Effect
		var kind string
		// archive is the effect, beside the close, that archives the run's
		// conversation; it is left for the beat's recovery (see
		// conversation_archive.go), so it is not run below.
		archive, archiving := ledger.Effect{}, false
		switch step {
		case lingerWait:
			if now.Sub(l.Deadline) < LingerGiveUp {
				continue
			}
			kind = "task.child.linger.expired"
			body["why"] = "nothing decided it within a day of its deadline; the tab is left as it is"
		case LingerGone:
			kind = "task.child.linger.gone"
			archive, archiving = brokerstate.ArchiveEffectFor(r)
		case lingerLeave:
			kind = "task.child.linger.left"
		case lingerClose:
			kind = "task.child.linger.due"
			c := brokerstate.CloseChildEffect{Pane: l.Pane, Session: l.Session}
			if l.Backend == "owned" {
				if r.ID == "" {
					continue
				}
				c = brokerstate.CloseChildEffect{Backend: "owned", Pane: l.Pane, NativeID: l.Session, CWD: brokerstate.ChildCWD(r)}
			}
			if iterm {
				c = brokerstate.CloseChildEffect{Backend: "iterm", Pane: l.Pane}
				if !r.FinishedAt.IsZero() {
					c.Before = r.FinishedAt.Unix()
				}
			}
			raw, _ := json.Marshal(c)
			effects = []ledger.Effect{{Kind: brokerstate.EffectCloseChild, Subject: l.Task, Payload: raw}}
			archive, archiving = brokerstate.ArchiveEffectFor(r)
		}
		run := len(effects)
		if archiving {
			effects = append(effects, archive)
		}
		payload, _ := json.Marshal(body)
		ids, err := b.tasks.Store.Handovers.TakeLinger(ctx, l.Task, []ledger.Event{{Kind: kind, Subject: l.Task, Payload: payload}}, effects)
		if err != nil {
			continue
		}
		b.tasks.TaskListChanged()
		b.Lingers.forget(l.Task)
		if iterm && step == lingerClose {
			itermTaken = true
		}
		if run < len(ids) {
			ids = ids[:run]
		}
		for _, res := range b.runtime.RunRecorded(ctx, ids) {
			if res.State == ledger.EffectDone && res.Outcome == "closed" {
				n++
			}
			if iterm && res.State == ledger.EffectUnknown {
				b.Lingers.quietFor(b.tasks.Now(), ItermCloseQuiet)
			}
		}
	}
	return n
}

// LingerReasonPersonMessage is why a close is given up when a person writes
// to the tab: the conversation is theirs again.
const LingerReasonPersonMessage = "a person sent it a message"

// KeepAfterPersonMessage gives up the close owed to the tab a person just
// sent a message to, at the moment the send route typed it, and answers how
// many closes it gave up.
//
// lingerWatch can tell the same thing only by seeing the tab at rest and then
// working on two beats; a turn that begins and ends between them, or a daemon
// restart in between, leaves that unseen and the tab closes under the person
// who was still talking to it. The send route is the one place that knows for
// certain, so it writes the decision down, in the store, as it happens.
func (b *Service) KeepAfterPersonMessage(ctx context.Context, terminalID string) (int, error) {
	if b.tasks.Store == nil || terminalID == "" {
		return 0, nil
	}
	rows, err := b.tasks.Store.Handovers.Lingers(ctx)
	if err != nil {
		return 0, err
	}
	kept := 0
	for _, l := range rows {
		if l.Pane != terminalID {
			continue
		}
		payload, _ := json.Marshal(map[string]any{"task": l.Task, "backend": l.Backend, "pane": l.Pane,
			"session": l.Session, "deadline": l.Deadline.Unix(), "present": true, "why": LingerReasonPersonMessage})
		if _, err := b.tasks.Store.Handovers.TakeLinger(ctx, l.Task, []ledger.Event{{Kind: "task.child.linger.left", Subject: l.Task, Payload: payload}}, nil); err != nil {
			if errors.Is(err, ledger.ErrNoLinger) {
				continue
			}
			return kept, err
		}
		b.Lingers.forget(l.Task)
		kept++
	}
	if kept > 0 {
		b.tasks.TaskListChanged()
	}
	return kept, nil
}
