package brokerstate

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// TodoPageLimit is the most to-dos one read of a session's list answers; the
// rest are a cursor away.
const TodoPageLimit = 100

// TaskFacts is what the to-do rules read of a record: facts only.
func TaskFacts(r Record) work.TaskFacts {
	f := work.TaskFacts{
		Task: r.ID, WorkID: r.WorkID, Title: r.Title, Kind: r.Kind, Project: r.ProjectDir,
		CreatedAt: r.CreatedAt, State: string(r.State), Ended: r.State.Terminal(),
		Attempt: r.RespawnGeneration,
	}
	if r.Root != nil && !r.Root.PollOnly {
		f.Owner, f.OwnerAssistant = r.Root.SessionID, r.Root.Assistant
	}
	if r.Landing != nil {
		f.Landing = workLandingState(r.Landing.State)
	}
	return f
}

// FollowTodo applies a record's facts to its to-do inside the transaction
// that holds the record, and — when owner is not nil — the owner's presence
// after them. A task with a root and no to-do yet is given one as the facts
// now stand: open, or already done — recorded either way, so it is never
// examined as new again.
func FollowTodo(tx ports.BrokerTaskTx, r Record, at time.Time, owner *work.Liveness) error {
	f := TaskFacts(r)
	id := work.TodoID(work.OriginDispatch, r.ID)
	prev, err := tx.Todo(id)
	if errors.Is(err, ledger.ErrNoTodo) {
		t, owes := work.DispatchTodo(f, at)
		if !owes {
			return nil
		}
		kind := "todo.opened"
		if !t.State.Outstanding() {
			kind = "todo." + string(t.State)
		}
		return tx.PutTodo(t, nil, todoEvent(kind, t, nil))
	}
	if err != nil {
		return err
	}
	next, first := work.Follow(prev.Todo, f, at)
	var second *work.Transition
	if owner != nil {
		next, second = work.Tend(next, *owner, at)
	}
	events := []ledger.Event{}
	for _, tr := range []*work.Transition{first, second} {
		if tr != nil {
			events = append(events, todoEvent("todo."+string(tr.To), next, tr))
		}
	}
	// The to-do is on the line its task is on (lines.go): a task bound after
	// its to-do was made takes the to-do with it.
	if bound, ok := work.Bound(next, f, at); ok {
		next = bound
		events = append(events, todoEvent("todo.bound", next, nil))
	}
	if len(events) == 0 {
		return nil
	}
	return tx.PutTodo(next, &prev, events...)
}

// todoEvent is the journal line for a to-do's change. The subject is the
// to-do's id, so a to-do's history is one query.
func todoEvent(kind string, t work.Todo, tr *work.Transition) ledger.Event {
	body := map[string]any{"todo": t.ID, "task": t.Task, "owner": t.Owner, "state": t.State, "reason": t.Reason}
	if t.WorkID != "" {
		body["work_id"] = t.WorkID
	}
	if tr != nil {
		body["from"] = tr.From
	}
	payload, _ := json.Marshal(body)
	return ledger.Event{Kind: kind, Subject: t.ID, Payload: payload}
}

// TodoFilter is which of a session's to-dos a read answers.
type TodoFilter string

const (
	TodosOutstanding TodoFilter = "outstanding"
	TodosClosed      TodoFilter = "closed"
	TodosAll         TodoFilter = "all"
)

func (f TodoFilter) States() ([]work.TodoState, bool) {
	switch f {
	case TodosOutstanding, "":
		return []work.TodoState{work.TodoStateOpen, work.TodoStateHandedOff}, true
	case TodosClosed:
		return []work.TodoState{work.TodoStateDone, work.TodoStateDropped}, true
	case TodosAll:
		return nil, true
	}
	return nil, false
}

// TodoView is one to-do as a session reads it: the row, and the signals that
// make it worth asking a person about — which this broker only reports. T4
// decides whether anybody is asked.
type TodoView struct {
	work.Todo
	Escalation []work.Signal `json:"escalation"`
	// Landing is the ledger's exact state. The to-do reason deliberately
	// maps incorporated to landed so the older rule vocabulary still closes
	// it; this field lets a reader show the distinction without guessing.
	Landing model.LandingState `json:"landing_state,omitempty"`
}

// TodoPage is one read of a session's to-do list.
type TodoPage struct {
	Session string
	Filter  TodoFilter
	// Counts are every state's count for this session, whatever the filter.
	Counts map[work.TodoState]int
	Todos  []TodoView
	// Next is the cursor for the page after this one, empty when there is none.
	Next     string
	PageSize int
}

func lineFacts(r Record) work.LineFacts {
	f := work.LineFacts{Task: r.ID, Named: r.WorkID, Kind: r.Kind}
	if r.Root != nil && !r.Root.PollOnly {
		f.Owner = r.Root.SessionID
	}
	if r.Graph != nil {
		f.Graph = r.Graph.ID
	}
	return f
}

// BindLine decides the line a record being admitted is on. A respawn whose
// copied brief named no line is on the line of the task it retries, if that
// one was bound after its brief was written. An original that cannot be read
// refuses the dispatch: guessing its line would bind the respawn to a line it
// can never leave.
func (b *TaskLedger) BindLine(ctx context.Context, r *Record) error {
	f := lineFacts(*r)
	if r.WorkID == "" && r.RespawnOf != "" {
		origin, _, err := b.Record(ctx, r.RespawnOf)
		switch {
		case err == nil:
			f.RespawnLine = origin.WorkID
		case !model.IsNotFound(err):
			return err
		}
	}
	r.WorkID, r.WorkFrom = work.LineOf(f)
	return nil
}

func (b *TaskLedger) LineFor(ctx context.Context, r Record) (string, string, error) {
	return outboxsvc.LineFor(ctx, b.Store.LineStore(), lineFacts(r))
}

// LineOf is the line a stored task is on, or would be bound to by the rules
// if it is on none yet: the second answer says which.
func LineOf(r Record) (workID, from string, bound bool) {
	if r.WorkID != "" {
		from = r.WorkFrom
		if from == "" {
			from = work.WorkNamed
		}
		return r.WorkID, from, true
	}
	workID, from = work.LineOf(lineFacts(r))
	return workID, from, false
}

// TaskFactsOf is what the board's rules read of one task record. It is here,
// beside Decode, so that the broker and the board read a task the same way:
// app.Facts is this function over the stored rows.
func TaskFactsOf(r Record) work.TaskFacts {
	f := work.TaskFacts{
		Task: r.ID, WorkID: r.WorkID, Title: r.Title, Kind: r.Kind, Project: r.ProjectDir,
		CreatedAt: atSecond(r.CreatedAt), State: string(r.State), Ended: r.State.Terminal(),
		Attempt: r.RespawnGeneration, FinishedAt: atSecond(r.FinishedAt),
	}
	if r.Root != nil && !r.Root.PollOnly {
		f.Owner, f.OwnerAssistant = r.Root.SessionID, r.Root.Assistant
	}
	if r.Landing != nil {
		f.Landing, f.LandedAt = workLandingState(r.Landing.State), atSecond(r.Landing.At)
		f.LandingTarget = r.Landing.Target
	}
	return f
}

// workLandingState maps the richer landing ledger onto the board and to-do
// rules' older outcome vocabulary. Incorporated is a proved settlement, so it
// closes the obligation as landed while the landing record keeps the exact
// distinction for task and console readers.
func workLandingState(state model.LandingState) string {
	if state == model.LandingIncorporated {
		return string(model.LandingLanded)
	}
	return string(state)
}

// atSecond is a time at the store's resolution, so a task's time and an
// item's compare the way the store's own queries compare them.
func atSecond(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return time.Unix(t.Unix(), 0)
}

func lineTask(r Record) outboxsvc.LineTask {
	return outboxsvc.LineTask{WorkID: r.WorkID, WorkFrom: r.WorkFrom, Kind: r.Kind, ProjectDir: r.ProjectDir, AlsoWorkIDs: r.AlsoWorkIDs}
}

func (b *TaskLedger) CheckNamedWork(ctx context.Context, r Record) error {
	return outboxsvc.CheckNamedWork(ctx, b.Store.LineStore(), lineTask(r), func(raw json.RawMessage) (work.PlanReviewSummary, bool) {
		rec, err := Decode(raw)
		if err != nil || rec.Result == nil {
			return work.PlanReviewSummary{}, false
		}
		return work.ReadPlanReview(rec.Result.Review), true
	})
}

func (b *TaskLedger) CommitNamedWork(ctx context.Context, r Record) error {
	return outboxsvc.CommitNamedWork(ctx, b.Store.LineStore(), lineTask(r), TaskFactsOf(r), b.Now)
}
