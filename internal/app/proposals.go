package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// Participation keeps the points where a person takes part in the board
// (design-decisions T4; the rules are internal/domain/work/proposals.go).
//
// Few and exact, and the server decides, never the agent:
//
//   - a proposal comes in through one door (Propose). The rules decide
//     whether it is recorded at all — the refusals of board-redesign §4.4 —
//     and whether the session may ask in the conversation, from facts the
//     session cannot supply: the broker's tasks and to-dos, and when a person
//     last sent that session a message through this daemon (Heard). The
//     session reports when it did ask (ReportAsked), so what was decided and
//     what was done can be counted against each other;
//   - a person answers it (Answer): track or later makes the work item, and
//     the move that records it, in the answer's own transaction;
//   - a decision (OpenDecision) is a session's question to a person. It names
//     the answer that stands if nobody gives one. Only a blocking one is
//     pushed, once, after its row is written, and the push's outcome is a
//     second write (DG-4: sent and delivered are two records);
//   - the sweep (Sweep, run on the board's own clock) lets each safe default
//     stand when its wait is over, and writes the daily and weekly digest.
type Participation struct {
	Board     *WorkBoard
	Proposals work.ProposalPolicy
	Decisions work.DecisionPolicy
	Digests   work.DigestPolicy
	// Heard is when a person last sent a session a message through this
	// daemon. Nil, or nothing heard, is a person not known to be there.
	Heard *Heard
	// Push sends one notification to every device that asked for them. Nil
	// is a daemon with no push path: a blocking decision is then recorded as
	// not_subscribed.
	Push func(ctx context.Context, title, body, tag string) (sent, failed int, err error)
	// PushEnabled reads the person's Board decision notification preference.
	PushEnabled func() bool
	// ProductLanguage is read when a blocking decision's push is rendered.
	// Nil uses English and does not affect the decision's authored question.
	ProductLanguage func() string
	// The register's limits: proposals.open, decisions.open, work.digests.
	// Zero is the store's default; an override may only lower them.
	ProposalLimit int64
	DecisionLimit int64
	DigestLimit   int64
	// Bind puts a broker task on a line of work (orchestrator.BindWork). Nil
	// is a daemon with no broker: a proposal about a task still records, and
	// a task still owed is bound when a broker next starts on the same store.
	Bind func(ctx context.Context, task, workID, from string) error
	// DecisionClosed tells the owning Session that the decision its item's
	// waiting_user pointed at ended, after the write that cleared it
	// committed. Best effort: the decision row and the item's event are the
	// durable facts. Nil tells nobody.
	DecisionClosed func(ctx context.Context, c DecisionClosure)
}

// DecisionClosure is a decision whose end cleared the waiting_user of the
// Board item it was about: what the owning Session is told, and where.
type DecisionClosure struct {
	Decision work.Decision
	ItemID   string
	Title    string
	// Owner is the item's active assignment when the decision ended; its
	// terminal is where the notice goes.
	Owner work.AssignmentV2
}

// Notice is the line typed to the owning Session: the option the person
// chose, or the default that stood, by id and label.
func (c DecisionClosure) Notice() string {
	d := c.Decision
	label := d.OptionLabel(d.Answer)
	if d.State == work.DecisionWithdrawn {
		return fmt.Sprintf("The person dismissed decision %s on Board item %s: %s, without choosing an option. "+
			"The item is no longer waiting_user; do not wait for this answer. Continue without it, or ask a new "+
			"question if the choice is still needed.", d.ID, c.ItemID, c.Title)
	}
	how := fmt.Sprintf("The person answered decision %s", d.ID)
	if d.State == work.DecisionDefaulted {
		how = fmt.Sprintf("Nobody answered decision %s by its due, so its default stands", d.ID)
	}
	return fmt.Sprintf("%s on Board item %s: %s. Answer: %q (option %s, %s). The item is no longer waiting_user; "+
		"continue from this answer.", how, c.ItemID, c.Title, label, d.Answer, d.State)
}

func (p *Participation) tellClosed(ctx context.Context, c *DecisionClosure) {
	if c != nil && p.DecisionClosed != nil {
		p.DecisionClosed(context.WithoutCancel(ctx), *c)
	}
}

// NewParticipation is the participation points on a board, with the default
// clocks.
func NewParticipation(b *WorkBoard) *Participation {
	loc := b.Policy.Location
	p := &Participation{Board: b, Proposals: work.DefaultProposalPolicy(), Decisions: work.DefaultDecisionPolicy(),
		Digests: work.DefaultDigestPolicy(), Heard: NewHeard(30 * time.Minute)}
	if loc != nil {
		p.Proposals.Location, p.Digests.Location = loc, loc
	}
	return p
}

// Bounds of what a session sends, and of what one digest lists.
const (
	// decisionPushHourLimit is how many decisions this machine pushes in an
	// hour: the agent notifications' 30 (board-redesign §4.3), counted apart
	// from them.
	decisionPushHourLimit = 30
	// stalePush is how long a push recorded as pending may go without an
	// outcome before it is recorded as unknown, never sent twice.
	stalePush = 10 * time.Minute
	// digestLineLimit is the most lines one section of a digest lists; its
	// total is always there.
	digestLineLimit = 50
	// digestMoveLimit is the most moves one digest reads.
	digestMoveLimit = 2_000
	// weeklyLookback is how many earlier weekly digests are read to ask about
	// a stale Backlog item once in its thirty days.
	weeklyLookback = 5
	// ruleLineLimit is the most named lines one pass proposes by rule; the
	// rest are the next pass's.
	ruleLineLimit = 50
	// withdrawLimit is the most pending proposals one pass re-decides against
	// their subjects; the rest are the next pass's. It is above the register's
	// pending cap for a single project's worth of questions, so a day's pile
	// clears in one pass rather than 15 seconds at a time.
	withdrawLimit = 200
)

func (p *Participation) now() time.Time { return seconds(p.Board.now()) }

func limitOr(v, def int64) int64 {
	if v > 0 && v < def {
		return v
	}
	return def
}

// ——— Hearing a person ———

// Heard is when a person last sent each session a message through this
// daemon — an observation, kept in memory and never stored (D04): after a
// restart nobody has been heard, and a proposal goes to the "to confirm"
// area, which is the side that interrupts nobody. It holds only what is
// inside its window; older entries are let go on every write, so it is
// bounded by how many sessions a person wrote to in that window.
type Heard struct {
	window time.Duration
	mu     sync.Mutex
	at     map[string]time.Time
}

// NewHeard is a ledger that remembers a message for window.
func NewHeard(window time.Duration) *Heard {
	return &Heard{window: window, at: map[string]time.Time{}}
}

// Mark records that a person sent a message to the session known by each of
// ids — its conversation id, and its terminal id.
func (h *Heard) Mark(at time.Time, ids ...string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, when := range h.at {
		if at.Sub(when) > h.window {
			delete(h.at, id)
		}
	}
	for _, id := range ids {
		if id != "" {
			h.at[id] = at
		}
	}
}

// At is when a person last sent the session a message; zero when not
// inside the window.
func (h *Heard) At(id string) time.Time {
	if h == nil {
		return time.Time{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.at[id]
}

// ——— Refusals ———

// participationRefusal turns a failure into the refusal its route answers.
func participationRefusal(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrProposalsFull):
		return workRefusal(429, "proposals_full",
			"The \"to confirm\" area holds as many proposals as this machine keeps waiting; nothing was recorded. The work stays with its to-dos.")
	case errors.Is(err, store.ErrDecisionsFull):
		return workRefusal(429, "decisions_full",
			"As many decisions wait for a person as this machine keeps; nothing was recorded. Decide it in the session, or wait for one to be answered.")
	case errors.Is(err, store.ErrNoProposal):
		return workRefusal(404, "proposal_not_found", "No proposal has that id.")
	case errors.Is(err, store.ErrNoDecision):
		return workRefusal(404, "decision_not_found", "No decision has that id.")
	}
	return storeRefusal(err)
}

func checkSession(session string) error {
	if session == "" || utf8.RuneCountInString(session) > workOwnerLimit || strings.Contains(session, "/") {
		return workRefusal(400, "session_required",
			"session_id names the root conversation the work belongs to (at most "+strconv.Itoa(workOwnerLimit)+" characters).")
	}
	return nil
}

// ——— Proposals ———

// ProposalRequest is one proposal as its route decoded it.
type ProposalRequest struct {
	// Session is the root conversation the line of work belongs to. For a
	// child it is the child's own root, read from the broker's record.
	Session string
	WorkID  string
	TaskID  string
	Title   string
	Project string
	Effects []string
	// Leftover is the title of one row of TaskID's `result.json` leftovers:
	// something a child reported it did not do (work.Leftover). It makes the
	// proposal's subject that leftover rather than TaskID's own line of work,
	// so TaskID is provenance here — which delivery said so — and never a
	// dispatch of the work being proposed.
	Leftover string
	// NeedsUser is the concrete dependency that makes a leftover a question:
	// what only the person can do, and what that action unblocks. With no
	// complete dependency, the leftover is filed in the Backlog instead.
	NeedsUser work.UserNeed
	// FromChild says the caller authenticated with a child's task secret;
	// ChildTask is that task. ByRule says the rules made it (RuleProposals).
	FromChild bool
	ChildTask string
	ByRule    bool
}

// ProposalView is a proposal as its routes answer it.
type ProposalView struct {
	Proposal work.Proposal
	// Ignored is the tasks the signals did not count, and why.
	Ignored []work.Ignored
	// Item is the work item an answer made, or found already there.
	Item *WorkView
}

// ProposalFiler files a route's answer inside the change's transaction.
type ProposalFiler func(ProposalView) (store.ReceiptKey, store.ReceiptAnswer, bool)

func mergeRows(rows []store.BrokerRow, more []store.BrokerRow) []store.BrokerRow {
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.ID] = true
	}
	for _, r := range more {
		if !seen[r.ID] {
			seen[r.ID] = true
			rows = append(rows, r)
		}
	}
	return rows
}

func validateProposalRequest(req *ProposalRequest) (leftover, needsUser bool, effects []work.Effect, err error) {
	req.Title, req.Project = strings.TrimSpace(req.Title), strings.TrimSpace(req.Project)
	req.Leftover = strings.TrimSpace(req.Leftover)
	need, needsUser, needErr := work.ParseUserNeed(req.NeedsUser)
	req.NeedsUser = need
	// A leftover takes its title, and its project, from the delivery that
	// named it: what is proposed is what the child wrote, not a sentence the
	// proposing session made up about it.
	leftover = req.Leftover != ""
	switch {
	case checkSession(req.Session) != nil:
		return false, false, nil, checkSession(req.Session)
	case needErr != nil:
		return false, false, nil, participationRefusal(needErr)
	case needsUser && !leftover:
		return false, false, nil, workRefusal(400, "invalid_user_need",
			"needs_user belongs to a leftover; an ordinary line of work uses a decision when it cannot proceed without a person.")
	case needsUser && req.FromChild:
		return false, false, nil, workRefusal(400, "user_need_requires_root",
			"Only the root that will ask the person supplies needs_user. A child's leftover without it is filed in the root's Backlog.")
	case leftover && req.TaskID == "":
		return false, false, nil, workRefusal(400, "subject_required",
			"A leftover is proposed with the task_id of the delivery whose result.json named it.")
	case leftover && req.WorkID != "":
		return false, false, nil, workRefusal(400, "invalid_work_id",
			"A leftover has no line of work yet: one is named when a person answers, so work_id is not given here.")
	case leftover && len(req.Effects) > 0:
		return false, false, nil, workRefusal(400, "invalid_leftover",
			"A leftover has no effects yet: nothing has been done towards it. Declare effects on the line of work that had them.")
	case leftover && utf8.RuneCountInString(req.Leftover) > work.LeftoverTitleLimit:
		return false, false, nil, workRefusal(400, "invalid_leftover",
			"leftover is the title of one row of that task's leftovers, at most "+
				strconv.Itoa(work.LeftoverTitleLimit)+" characters.")
	case leftover && work.OutcomeTitleRefusal(req.Leftover) != "":
		return false, false, nil, workRefusal(400, "invalid_leftover", work.OutcomeTitleRefusal(req.Leftover))
	case !leftover && work.OutcomeTitleRefusal(req.Title) != "":
		return false, false, nil, workRefusal(400, "invalid_title", work.OutcomeTitleRefusal(req.Title))
	case !leftover && (req.Project == "" || utf8.RuneCountInString(req.Project) > workProjectLimit):
		return false, false, nil, workRefusal(400, "project_required", "project names the work's project.")
	case utf8.RuneCountInString(req.Project) > workProjectLimit:
		return false, false, nil, workRefusal(400, "project_required", "project names the work's project.")
	case req.WorkID != "" && !orchestrator.IsTaskID(req.WorkID):
		return false, false, nil, workRefusal(400, "invalid_work_id", "work_id is a lowercase UUID, the one the line's dispatches carry.")
	case req.TaskID != "" && !orchestrator.IsTaskID(req.TaskID):
		return false, false, nil, workRefusal(400, "invalid_task_id", "task_id is a broker task id.")
	case req.WorkID == "" && req.TaskID == "":
		return false, false, nil, workRefusal(400, "subject_required",
			"A proposal names its line of work: work_id, or the task_id of the dispatch it is about.")
	}
	effects, err = work.ParseEffects(req.Effects)
	if err != nil {
		return false, false, nil, participationRefusal(err)
	}
	return leftover, needsUser, effects, nil
}

func resolveProposalTaskLine(tx *store.WorkTx, req ProposalRequest, workID string) (string, *lineBinding, store.BrokerRow, error) {
	row, err := tx.BrokerTask(req.TaskID)
	if errors.Is(err, store.ErrNoTask) {
		return "", nil, store.BrokerRow{}, workRefusal(404, "task_not_found", "No broker task has that id.")
	}
	if err != nil {
		return "", nil, store.BrokerRow{}, err
	}
	r, err := orchestrator.Decode(row.Record)
	if err != nil {
		return "", nil, store.BrokerRow{}, workRefusal(409, "facts_unknown", "That task's record could not be read; nothing was recorded.")
	}
	facts, _ := Facts([]store.BrokerRow{row})
	if facts[0].Owner != req.Session {
		return "", nil, store.BrokerRow{}, workRefusal(409, "not_the_root",
			"A line of work is proposed for the root it belongs to, and that task's root is another session.")
	}
	var bind *lineBinding
	line, from, bound := orchestrator.LineOf(r)
	switch {
	case bound && workID == "":
		workID = line
	case bound && line != workID:
		return "", nil, store.BrokerRow{}, workRefusalRaw(409, "work_id_mismatch", "That task is on another line of work ("+line+").")
	case bound:
	case workID != "":
		// The root names the line this unbound task is part of.
		bind = &lineBinding{task: r.ID, workID: workID, from: work.WorkNamed}
	default:
		// The line an earlier proposal about it named, or else the
		// one the broker's rules put it on (lines.go); a step of
		// other work the root chose to propose begins its own.
		earlier, err := tx.PriorProposals("", r.ID)
		if err != nil {
			return "", nil, store.BrokerRow{}, err
		}
		if named := work.ProposedLine(earlier, r.ID); named != "" {
			line, from = named, work.WorkProposal
		}
		if line == "" {
			line, from = r.ID, work.WorkDispatch
		}
		workID = line
		bind = &lineBinding{task: r.ID, workID: workID, from: from}
	}
	return workID, bind, row, nil
}

type proposalSubjectFacts struct {
	workID             string
	title              string
	project            string
	question           string
	leftoverAcceptance string
	subjectStatus      work.SubjectStatus
	signals            []work.Signal
	ignored            []work.Ignored
	prior              []work.Proposal
	bind               *lineBinding
}

func collectProposalSubjectFacts(tx *store.WorkTx, req ProposalRequest, leftover, needsUser bool, effects []work.Effect, now time.Time) (proposalSubjectFacts, error) {
	out := proposalSubjectFacts{
		workID:        req.WorkID,
		title:         req.Title,
		project:       req.Project,
		subjectStatus: work.SubjectUnknown,
	}
	if leftover {
		sub, err := leftoverSubject(tx, req)
		if err != nil {
			return proposalSubjectFacts{}, err
		}
		// A line of its own, named now. Nothing is dispatched on it yet,
		// and the task that raised it stays on its own line: it is where
		// this came from, not work done towards it.
		out.workID, out.title = newWorkID(), sub.leftover.Title
		if needsUser {
			out.question = work.UserNeedQuestion(sub.leftover, req.TaskID, req.NeedsUser)
		}
		out.leftoverAcceptance = sub.leftover.Acceptance
		out.project, out.signals, out.prior = sub.project, []work.Signal{work.SignalLeftover}, sub.prior
		if req.Project != "" {
			out.project = req.Project
		}
		return out, nil
	}
	rows := []store.BrokerRow{}
	if req.TaskID != "" {
		var row store.BrokerRow
		var err error
		out.workID, out.bind, row, err = resolveProposalTaskLine(tx, req, out.workID)
		if err != nil {
			return proposalSubjectFacts{}, err
		}
		rows = append(rows, row)
	}
	if out.workID == "" {
		// No task and no line named: the proposal names a new line,
		// and the root's dispatches for it carry it.
		out.workID = newWorkID()
	} else {
		bound, err := tx.Tasks(out.workID)
		if err != nil {
			return proposalSubjectFacts{}, err
		}
		rows = mergeRows(rows, bound)
	}
	facts, unknown := Facts(rows)
	if unknown > 0 {
		return proposalSubjectFacts{}, workRefusal(409, "facts_unknown",
			"A task of this line of work could not be read, so its signals are unknown; nothing was recorded.")
	}
	ids := make([]string, 0, len(facts))
	for _, f := range facts {
		ids = append(ids, f.Task)
	}
	todos, err := tx.TodosOf(ids)
	if err != nil {
		return proposalSubjectFacts{}, err
	}
	out.subjectStatus = work.SubjectStatusOf(todos)
	out.signals, out.ignored = work.SignalsOf(facts, todos, effects, now)
	if out.prior, err = tx.PriorProposals(out.workID, req.TaskID); err != nil {
		return proposalSubjectFacts{}, err
	}
	return out, nil
}

// Propose is the one door a proposal comes in by (board-redesign §4.4). It is
// recorded, or refused and nothing is written; and whether the session may
// ask in the conversation is this answer's, decided from facts.
func (p *Participation) Propose(ctx context.Context, req ProposalRequest, file ProposalFiler) (ProposalView, error) {
	leftover, needsUser, effects, err := validateProposalRequest(&req)
	if err != nil {
		return ProposalView{}, err
	}
	heard := p.Heard.At(req.Session)
	now := p.now()
	source := work.SourceSession
	switch {
	case req.ByRule:
		source, heard = work.SourceRule, time.Time{}
	case req.FromChild:
		source = work.SourceChild + req.ChildTask
	}
	var out ProposalView
	// bind is the task this proposal puts on its line, when the broker had
	// not: a task stored before lines were bound at admission, or a step of
	// other work the root chose to propose. It is written after the proposal,
	// and only if the proposal was recorded (bindAfter).
	var bind *lineBinding
	err = p.Board.Store.WriteWork(ctx, func(tx *store.WorkTx) error {
		bind = nil
		sub, err := collectProposalSubjectFacts(tx, req, leftover, needsUser, effects, now)
		if err != nil {
			return err
		}
		bind = sub.bind
		item, err := tx.Item(sub.workID)
		hasItem := err == nil
		if err != nil && !errors.Is(err, store.ErrNoWork) {
			return err
		}
		inTurn, inDay, err := tx.AskCounts(req.Session, heard, p.Proposals.DayStart(now))
		if err != nil {
			return err
		}
		verdict, err := work.GateProposal(work.ProposalFacts{FromChild: req.FromChild, ByRule: req.ByRule,
			Item: item, HasItem: hasItem,
			Prior: sub.prior, Signals: sub.signals, HeardAt: heard, AskedThisTurn: inTurn, AskedToday: inDay}, p.Proposals, now)
		if err != nil {
			return err
		}
		prop := work.Proposal{ID: newWorkID(), WorkID: sub.workID, TaskID: req.TaskID, Session: req.Session,
			Source: source, Project: sub.project, Title: sub.title, Signals: sub.signals, Effects: effects,
			SubjectStatus: sub.subjectStatus,
			Ask:           verdict.Ask, AskReason: verdict.Reason, Channel: verdict.Channel, State: work.ProposalPending,
			CreatedAt: now, ExpiresAt: now.Add(p.Proposals.Expiry)}
		switch {
		case leftover:
			// A leftover's sentence is recorded whether or not it may be
			// asked: it is what a person reads in the "to confirm" area, and
			// what the child wrote is the whole of the question.
			prop.Question = sub.question
		case prop.Ask:
			prop.Question = work.Question(prop.Title, sub.signals, effects)
		}
		proposalLimit := limitOr(p.ProposalLimit, store.ProposalOpenLimit)
		if leftover && !needsUser {
			// A named unfinished thing needs no bookkeeping decision. Keep the
			// proposal as the durable provenance and duplicate guard, but close
			// it immediately with the Backlog default and make the item in this
			// same transaction. Zero skips the pending-proposal register: this
			// row never waits for a person and must not be refused because that
			// register is full.
			prop.Ask, prop.Channel, prop.Question = false, work.ChannelToConfirm, ""
			prop.State, prop.Answer = work.ProposalAnswered, work.AnswerLater
			prop.AnsweredBy, prop.AnsweredAt = work.ActorBroker, now
			proposalLimit = 0
		}
		if err := tx.PutProposal(prop, nil, proposalLimit); err != nil {
			return err
		}
		out = ProposalView{Proposal: prop, Ignored: sub.ignored}
		if leftover && !needsUser {
			item, change, ok := work.Placing(prop, nil, now)
			if !ok {
				return errors.New("the Backlog default did not place its leftover")
			}
			item.Acceptance = sub.leftoverAcceptance
			change.Trigger = "leftover_backlog"
			change.Evidence["default"] = "backlog"
			if err := tx.Create(item, store.MoveOf(item.ID, change, now), p.Board.openLimit()); err != nil {
				return err
			}
			v := p.Board.view(item, nil, 0)
			out.Item = &v
		}
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	if err == nil {
		p.bindAfter(ctx, bind)
	}
	return out, participationRefusal(err)
}

// leftoverOf is the subject of a leftover's proposal, read inside the
// transaction that will record it.
type leftoverSubjectRow struct {
	leftover work.Leftover
	project  string
	// prior is every earlier proposal of **this** leftover — the same task
	// and the same title — and nothing else. A delivery that named three
	// leftovers is three subjects, not one proposed three times, so the
	// duplicate rules must not read its siblings as earlier attempts.
	prior []work.Proposal
}

// leftoverSubject reads the delivery a leftover was named in, and the leftover
// itself. The task belongs to the proposing root or nothing is read: a
// proposal is put to one root, and a delivery of another root's is not this
// root's to raise.
func leftoverSubject(tx *store.WorkTx, req ProposalRequest) (leftoverSubjectRow, error) {
	row, err := tx.BrokerTask(req.TaskID)
	if errors.Is(err, store.ErrNoTask) {
		return leftoverSubjectRow{}, workRefusal(404, "task_not_found", "No broker task has that id.")
	}
	if err != nil {
		return leftoverSubjectRow{}, err
	}
	r, err := orchestrator.Decode(row.Record)
	if err != nil {
		return leftoverSubjectRow{}, workRefusal(409, "facts_unknown",
			"That task's record could not be read; nothing was recorded.")
	}
	facts, _ := Facts([]store.BrokerRow{row})
	if facts[0].Owner != req.Session {
		return leftoverSubjectRow{}, workRefusal(409, "not_the_root",
			"A leftover is raised for the root the delivery belongs to, and that task's root is another session.")
	}
	var named []work.Leftover
	if r.Result != nil {
		named = r.Result.Leftovers
	}
	// Read again here rather than trusted from the file: the child's own
	// validator refuses a malformed list (taskdir.ValidateResult), and a
	// result that reached the record another way is still not allowed to put
	// an unbounded string in front of a person.
	list, err := work.ParseLeftovers(named)
	if err != nil {
		return leftoverSubjectRow{}, err
	}
	lo, ok := work.FindLeftover(list, req.Leftover)
	if !ok {
		return leftoverSubjectRow{}, workRefusal(404, "leftover_not_found",
			"That delivery's result.json names no leftover with that title.")
	}
	all, err := tx.PriorProposals("", req.TaskID)
	if err != nil {
		return leftoverSubjectRow{}, err
	}
	return leftoverSubjectRow{leftover: lo, project: r.ProjectDir, prior: work.PriorLeftovers(all, lo.Title)}, nil
}

// lineBinding is a task to be put on a line of work by the broker.
type lineBinding struct{ task, workID, from string }

// bindAfter puts a task on the line a recorded proposal or answer named, in
// the broker's own transaction (orchestrator.BindWork), after the change that
// named it committed. Nothing is refused for it: the proposal stands, and the
// same binding is asked again when the proposal is answered and, for a task
// still owed, when the daemon starts — each time to the same line, so a
// binding that did not happen once is not a different one later.
func (p *Participation) bindAfter(ctx context.Context, b *lineBinding) {
	if b == nil || p.Bind == nil {
		return
	}
	if err := p.Bind(context.WithoutCancel(ctx), b.task, b.workID, b.from); err != nil {
		log.Printf("proposals: task %s was not put on line %s: %v", b.task, b.workID, err)
	}
}

// ReportAsked records that the session asked a proposal in the
// conversation. It is recorded whatever the server had said — refusing it
// would hide exactly what the count is for — and once: a second report
// changes nothing.
func (p *Participation) ReportAsked(ctx context.Context, id, session string) (ProposalView, error) {
	now := p.now()
	var out ProposalView
	err := p.Board.Store.WriteWork(ctx, func(tx *store.WorkTx) error {
		prev, err := tx.Proposal(id)
		if err != nil {
			return err
		}
		subject, err := tx.SubjectOf(prev.WorkID)
		if err != nil {
			return err
		}
		prev.SubjectStatus = work.SubjectStatusOf(subject.Todos)
		if session != "" && prev.Session != session {
			return workRefusal(409, "not_your_proposal", "That proposal belongs to another session.")
		}
		out = ProposalView{Proposal: prev}
		if !prev.AskedInlineAt.IsZero() {
			return nil
		}
		next := prev
		next.AskedInlineAt = now
		if err := tx.PutProposal(next, &prev, 0); err != nil {
			return err
		}
		next.Version++
		out.Proposal = next
		return nil
	})
	return out, participationRefusal(err)
}

// Answer is a person's answer to a proposal. Track and later make the work
// item where the answer put it, with the move that records it, in this
// transaction; no leaves the work with its to-dos.
//
// via is the run a session relayed the answer under (runs.go), already found
// and checked as a run; nil when the person answered themselves. A proposal
// is a question put to one root, so only a message to that root answers it.
func (p *Participation) Answer(ctx context.Context, id string, answer work.Answer, actor, principal string,
	via *work.Run, file ProposalFiler) (ProposalView, error) {
	if err := checkRelay(actor, via); err != nil {
		return ProposalView{}, err
	}
	now := p.now()
	var out ProposalView
	var bind *lineBinding
	err := p.Board.Store.WriteWork(ctx, func(tx *store.WorkTx) error {
		bind = nil
		prev, err := tx.Proposal(id)
		if err != nil {
			return err
		}
		subject, err := tx.SubjectOf(prev.WorkID)
		if err != nil {
			return err
		}
		prev.SubjectStatus = work.SubjectStatusOf(subject.Todos)
		if via != nil {
			if err := work.RelayTo(*via, prev.Session, prev.CreatedAt); err != nil {
				return err
			}
		}
		next, err := work.AnswerProposal(prev, answer, actor, now)
		if err != nil {
			return err
		}
		out = ProposalView{Proposal: next}
		if answer != work.AnswerNo {
			rows, err := tx.Tasks(next.WorkID)
			if err != nil {
				return err
			}
			facts, unknown := Facts(rows)
			existing, err := tx.Item(next.WorkID)
			switch {
			case err == nil:
				// Somebody made the work item since: the answer is recorded,
				// and the item is where it already is.
				v := p.Board.view(existing, facts, unknown)
				out.Item = &v
			case errors.Is(err, store.ErrNoWork):
				if unknown > 0 {
					return workRefusal(409, "facts_unknown",
						"A task of this line of work could not be read; nothing was done.")
				}
				item, change, _ := work.Placing(next, facts, now)
				if principal != "" {
					change.Evidence["principal"] = principal
				}
				if via != nil {
					change.Evidence["run"] = via.Evidence()
				}
				if err := tx.Create(item, store.MoveOf(item.ID, change, now), p.Board.openLimit()); err != nil {
					return err
				}
				v := p.Board.view(item, facts, 0)
				out.Item = &v
			default:
				return err
			}
			// The task the proposal was about is on the line the item now
			// holds; asked again here in case the proposal's own binding
			// did not happen (bindAfter). A leftover's task is not that: it
			// is the delivery that reported the work was **not** done, and
			// binding it here would move a finished task onto a line nothing
			// has been done on.
			if next.TaskID != "" && !next.Leftover() {
				from := work.WorkProposal
				if next.TaskID == next.WorkID {
					from = work.WorkDispatch
				}
				bind = &lineBinding{task: next.TaskID, workID: next.WorkID, from: from}
			}
		}
		if err := tx.PutProposal(next, &prev, 0); err != nil {
			return err
		}
		out.Proposal.Version = prev.Version + 1
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	if err == nil {
		p.bindAfter(ctx, bind)
	}
	return out, participationRefusal(err)
}

// ResolveProposal closes a pending proposal, or a leftover the broker filed
// in the Backlog, after somebody inspected its subject and recorded both the
// conclusion and its source. Resolving the latter also closes its item as
// done elsewhere, in the same transaction, so the Backlog does not retain a
// condition the evidence says is over. A person may do that directly; a root
// may do it for a proposal belonging to that root, because the claim is made
// reviewable by evidence rather than made true by a person's authority.
// session is empty for the person and the owning root's conversation id for
// a root.
func (p *Participation) ResolveProposal(ctx context.Context, id, resolution, evidence, actor, session string,
	file ProposalFiler) (ProposalView, error) {
	now := p.now()
	var out ProposalView
	err := p.Board.Store.WriteWork(ctx, func(tx *store.WorkTx) error {
		prev, err := tx.Proposal(id)
		if err != nil {
			return err
		}
		if session != "" && prev.Session != session {
			return workRefusal(409, "not_your_proposal", "That proposal belongs to another session.")
		}
		autoFiled := prev.AutoFiledLeftover()
		next, err := work.ResolveProposal(prev, resolution, evidence, actor, now)
		if err != nil {
			return err
		}
		out = ProposalView{Proposal: next}
		if autoFiled {
			item, err := tx.Item(prev.WorkID)
			if err != nil {
				return err
			}
			rows, err := tx.Tasks(prev.WorkID)
			if err != nil {
				return err
			}
			facts, unknown := Facts(rows)
			if unknown > 0 {
				return workRefusal(409, "facts_unknown",
					"A task bound to this item could not be read, so what it is now is unknown; nothing was done.")
			}
			change, err := work.Decide(item, facts, work.Command{Op: work.OpDoneElsewhere, Actor: actor,
				Reason: strings.TrimSpace(resolution)}, p.Board.Policy, now)
			if err != nil {
				return err
			}
			change.Evidence["proposal"] = prev.ID
			change.Evidence["resolution_evidence"] = strings.TrimSpace(evidence)
			closed := change.Apply(item, now)
			if err := tx.Put(item, closed, store.MoveOf(item.ID, change, now)); err != nil {
				return err
			}
			closed.Version = item.Version + 1
			v := p.Board.view(closed, facts, 0)
			out.Item = &v
		}
		if err := tx.PutProposal(next, &prev, 0); err != nil {
			return err
		}
		out.Proposal.Version = prev.Version + 1
		if file != nil {
			if k, a, ok := file(out); ok {
				return tx.CompleteReceipt(k, a)
			}
		}
		return nil
	})
	return out, participationRefusal(err)
}

// ProposalPage is one read of the proposals — the "to confirm" area when
// narrowed to pending.
type ProposalPage struct {
	Counts map[work.ProposalState]int64
	Rows   []work.Proposal
	Next   string
}

// ProposalList reads one page of proposals, newest first.
func (p *Participation) ProposalList(ctx context.Context, state work.ProposalState, project, cursor string) (ProposalPage, error) {
	q := store.ProposalQuery{State: state, Project: project, Limit: WorkPageSize + 1}
	if cursor != "" {
		at, id, err := parseCreatedCursor(cursor)
		if err != nil {
			return ProposalPage{}, err
		}
		q.AfterCreated, q.AfterID = at, id
	}
	rows, err := p.Board.Store.Proposals(ctx, q)
	if err != nil {
		return ProposalPage{}, participationRefusal(err)
	}
	tally, err := p.Board.Store.ProposalTally(ctx)
	if err != nil {
		return ProposalPage{}, participationRefusal(err)
	}
	page := ProposalPage{Counts: tally.ByState, Rows: rows}
	if len(rows) > WorkPageSize {
		page.Rows = rows[:WorkPageSize]
		last := page.Rows[len(page.Rows)-1]
		page.Next = strconv.FormatInt(last.CreatedAt.Unix(), 10) + ":" + last.ID
	}
	if err := p.subjectStatuses(ctx, page.Rows); err != nil {
		return ProposalPage{}, participationRefusal(err)
	}
	return page, nil
}

// Proposal reads one proposal.
func (p *Participation) Proposal(ctx context.Context, id string) (work.Proposal, error) {
	prop, err := p.Board.Store.ProposalRow(ctx, id)
	if err != nil {
		return prop, participationRefusal(err)
	}
	rows := []work.Proposal{prop}
	if err := p.subjectStatuses(ctx, rows); err != nil {
		return work.Proposal{}, participationRefusal(err)
	}
	return rows[0], nil
}

// subjectStatuses adds the current three-way reading of each proposal's
// to-dos. It is deliberately derived on read: persisting it would make the
// screen repeat the proposal-time answer after the subject changed.
func (p *Participation) subjectStatuses(ctx context.Context, rows []work.Proposal) error {
	for i := range rows {
		todos, err := p.Board.Store.TodosOfWork(ctx, rows[i].WorkID)
		if err != nil {
			return err
		}
		rows[i].SubjectStatus = work.SubjectStatusOf(todos)
	}
	return nil
}

func parseCreatedCursor(cursor string) (int64, string, error) {
	created, id, ok := strings.Cut(cursor, ":")
	at, err := strconv.ParseInt(created, 10, 64)
	if !ok || err != nil || id == "" {
		return 0, "", errCursor
	}
	return at, id, nil
}
