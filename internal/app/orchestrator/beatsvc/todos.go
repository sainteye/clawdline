package beatsvc

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// applyTodo re-decides one task's to-do inside a write transaction, from the
// record and the to-do as they are then, and writes it if it moved. The task
// row itself is not rewritten. False when nothing was written — including a
// record nobody can decode, whose facts are unknown and so move nothing.
func (b *Service) applyTodo(ctx context.Context, taskID string, owner *work.Liveness) bool {
	at := b.tasks.Now()
	moved := false
	_, _, err := b.tasks.Store.Tasks.UpdateBrokerTask(ctx, taskID, func(tx ports.BrokerTaskTx, row ledger.BrokerRow) (*ledger.BrokerWrite, error) {
		r, err := brokerstate.Decode(row.Record)
		if err != nil {
			return nil, nil
		}
		id := work.TodoID(work.OriginDispatch, taskID)
		before, missing := tx.Todo(id)
		if err := brokerstate.FollowTodo(tx, r, at, owner); err != nil {
			return nil, err
		}
		after, err := tx.Todo(id)
		moved = err == nil && (missing != nil || after.Version != before.Version)
		return nil, nil
	})
	return err == nil && moved
}

// ReconcileTodos makes the to-dos a fact was stored without, and follows the
// ones still owed against the facts as they are now. Run owes it once when
// the daemon starts; running it again changes nothing.
//
// A task whose to-do is still owed and that is on no line of work — stored
// before the broker bound lines at admission — is bound here: to the line a
// proposal about it named, if one did, or else by the rule an admission would
// have used (lines.go), so every owed to-do a session reads names the work it
// is part of. A binding that fails leaves the reconcile owed, and the next
// beat asks again. A task whose to-do is over is left as it is:
// nothing is owed on it, and rewriting a finished record buys nobody anything.
//
// Its cost is the tasks with a root and no row — every one of them once in
// its life, because it leaves each with a row — plus the to-dos still owed;
// never the whole history. Each is decided from a read first and written only
// when that read says something is due, then decided again inside the write.
func (b *Service) ReconcileTodos(ctx context.Context) (int, error) {
	missing, err := b.tasks.Store.Todos.TasksWithoutTodo(ctx, work.OriginDispatch)
	if err != nil {
		return 0, model.StoreError(err)
	}
	owed, err := b.tasks.Store.Todos.OutstandingTodos(ctx)
	if err != nil {
		return 0, model.StoreError(err)
	}
	held := map[string]ledger.TodoRow{}
	ids := append([]string{}, missing...)
	for _, t := range owed {
		held[t.Task] = t
		ids = append(ids, t.Task)
	}
	rows, err := b.tasks.Store.Tasks.BrokerTaskRecords(ctx, ids)
	if err != nil {
		return 0, model.StoreError(err)
	}
	now := b.tasks.Now()
	moved, unbound := 0, 0
	for _, id := range ids {
		row, ok := rows[id]
		if !ok {
			continue
		}
		r, err := brokerstate.Decode(row.Record)
		if err != nil {
			continue
		}
		f := brokerstate.TaskFacts(r)
		owing := false
		if t, ok := held[id]; ok {
			next, tr := work.Follow(t.Todo, f, now)
			_, rebound := work.Bound(next, f, now)
			if (tr != nil || rebound) && b.applyTodo(ctx, id, nil) {
				moved++
			}
			owing = next.State.Outstanding()
		} else if t, owes := work.DispatchTodo(f, now); owes {
			if b.applyTodo(ctx, id, nil) {
				moved++
			}
			owing = t.State.Outstanding()
		}
		if r.WorkID != "" || !owing {
			continue
		}
		line, from, err := b.tasks.LineFor(ctx, r)
		if err == nil && line != "" {
			err = b.BindWork(ctx, id, line, from)
		}
		if err != nil {
			// Kept owed: the next beat reconciles again rather than leave the
			// task off its line until another start.
			log.Printf("todos: task %s was not put on its line: %v", id, err)
			unbound++
			continue
		}
		if line != "" {
			moved++
		}
	}
	if unbound > 0 {
		return moved, fmt.Errorf("%d owed task(s) were not put on their line", unbound)
	}
	return moved, nil
}

// tendTodos is the beat's part: the reconcile a start owes, until it has
// succeeded once, then hand off, return or drop each owed to-do whose owner a
// fresh reading positively places. It writes only when a rule says something
// moved; a pass in which every owner is where they were writes nothing.
func (b *Service) tendTodos(ctx context.Context) int {
	moved := 0
	if b.todosOwed.Load() {
		if n, err := b.ReconcileTodos(ctx); err == nil {
			b.todosOwed.Store(false)
			moved += n
		}
	}
	owed, err := b.tasks.Store.Todos.OutstandingTodos(ctx)
	if err != nil {
		return moved
	}
	now := b.tasks.Now()
	for _, t := range owed {
		owner := b.maintenance.OwnerLiveness(t.Owner, t.OwnerAssistant)
		if _, tr := work.Tend(t.Todo, owner, now); tr == nil {
			continue
		}
		if b.applyTodo(ctx, t.Task, &owner) {
			moved++
		}
	}
	return moved
}

// BindWork puts a task on a line of work — its record's work_id — and its
// root's to-do with it, in one transaction, with a `task.bound` event that
// says how. A task already on that line is left as it is; one on another line
// is refused (409 work_id_mismatch): a task is bound once, and moving it would
// move every fact it has to a different item.
func (b *Service) BindWork(ctx context.Context, taskID, workID, from string) error {
	if !model.IsTaskID(taskID) || !model.IsTaskID(workID) {
		return model.Refuse(http.StatusUnprocessableEntity, "bad_task", "task_id and work_id are lowercase UUIDs.")
	}
	_, _, err := b.tasks.MutateEvent(ctx, taskID, "task.bound", map[string]any{"work_id": workID, "work_from": from},
		func(_ ports.BrokerTaskTx, r *brokerstate.Record) ([]ledger.Effect, error) {
			switch r.WorkID {
			case workID:
				return nil, brokerstate.ErrUnchanged
			case "":
				r.WorkID, r.WorkFrom = workID, from
				return nil, nil
			}
			return nil, model.RefuseWith(http.StatusConflict, "work_id_mismatch",
				"That task is already on another line of work; a task is bound once.",
				map[string]any{"task": taskID, "work_id": r.WorkID})
		})
	return err
}

// SessionTodos reads one page of what a session owes, newest first.
//
// The session is named by its conversation id — the value a dispatch sends
// as `root.session_id` — never by a terminal id. A terminal id would find no
// to-dos, and an empty list for the wrong spelling reads exactly like a
// session that owes nothing, so it is refused by name instead (DG-5, DG-7).
func (b *Service) SessionTodos(ctx context.Context, session string, filter brokerstate.TodoFilter, cursor string) (brokerstate.TodoPage, error) {
	session = strings.TrimSpace(session)
	if session == "" || strings.Contains(session, "/") {
		return brokerstate.TodoPage{}, model.Refuse(http.StatusBadRequest, "bad_request", "The route must name one session id.")
	}
	states, ok := filter.States()
	if !ok {
		return brokerstate.TodoPage{}, model.Refuse(http.StatusBadRequest, "bad_request",
			"state must be outstanding, closed or all.")
	}
	if filter == "" {
		filter = brokerstate.TodosOutstanding
	}
	q := ledger.TodoQuery{Owner: session, States: states, Limit: brokerstate.TodoPageLimit + 1}
	if cursor != "" {
		created, id, ok := strings.Cut(cursor, ":")
		at, err := strconv.ParseInt(created, 10, 64)
		if !ok || err != nil || id == "" {
			return brokerstate.TodoPage{}, model.Refuse(http.StatusBadRequest, "bad_request", "cursor is not one this route wrote.")
		}
		q.AfterCreated, q.AfterID = at, id
	}
	counts, err := b.tasks.Store.Todos.TodoCounts(ctx, session)
	if err != nil {
		return brokerstate.TodoPage{}, model.StoreError(err)
	}
	if len(counts) == 0 {
		if s, ok := b.host.SessionByTerminal(ctx, session); ok && s.ConversationID != session {
			return brokerstate.TodoPage{}, model.RefuseWith(http.StatusConflict, "session_id_is_terminal",
				"That is a terminal id. To-dos belong to a conversation — the root.session_id a dispatch sends — "+
					"because the conversation outlives the tab it is drawn in. Resolve it with "+
					"GET /v1/orchestrator/whoami and ask again.",
				map[string]any{"terminal": session, "session_id": outboxsvc.Nullable(s.ConversationID)})
		}
	}
	rows, err := b.tasks.Store.Todos.Todos(ctx, q)
	if err != nil {
		return brokerstate.TodoPage{}, model.StoreError(err)
	}
	page := brokerstate.TodoPage{Session: session, Filter: filter, Counts: counts, Todos: []brokerstate.TodoView{}, PageSize: brokerstate.TodoPageLimit}
	if len(rows) > brokerstate.TodoPageLimit {
		rows = rows[:brokerstate.TodoPageLimit]
		last := rows[len(rows)-1]
		page.Next = strconv.FormatInt(last.CreatedAt.Unix(), 10) + ":" + last.ID
	}
	facts := map[string]work.TaskFacts{}
	landings := map[string]model.LandingState{}
	ids := []string{}
	outstanding := map[string]bool{}
	for _, t := range rows {
		ids = append(ids, t.Task)
		if t.State.Outstanding() {
			outstanding[t.Task] = true
		}
	}
	if len(ids) > 0 {
		records, err := b.tasks.Store.Tasks.BrokerTaskRecords(ctx, ids)
		if err != nil {
			return brokerstate.TodoPage{}, model.StoreError(err)
		}
		for id, row := range records {
			if r, err := brokerstate.Decode(row.Record); err == nil {
				if outstanding[id] {
					facts[id] = brokerstate.TaskFacts(r)
				}
				if r.Landing != nil {
					landings[id] = r.Landing.State
				}
			}
		}
	}
	now := b.tasks.Now()
	held := map[string]bool{}
	for _, t := range rows {
		if _, asked := held[t.WorkID]; !t.State.Outstanding() || t.WorkID == "" || asked {
			continue
		}
		it, err := b.tasks.Store.WorkBoard.WorkItem(ctx, t.WorkID)
		switch {
		case err == nil:
			held[t.WorkID] = it.Place == work.PlaceBoard || it.Place == work.PlaceBacklog
		case errors.Is(err, ledger.ErrNoWork):
			held[t.WorkID] = false
		default:
			return brokerstate.TodoPage{}, model.StoreError(err)
		}
	}
	for _, t := range rows {
		signals := []work.Signal{}
		if f, ok := facts[t.Task]; ok {
			signals = work.Escalation(t.Todo, f, held[t.WorkID], now)
		}
		page.Todos = append(page.Todos, brokerstate.TodoView{Todo: t.Todo, Escalation: signals, Landing: landings[t.Task]})
	}
	return page, nil
}

// lineFacts is what a record says about its line.
