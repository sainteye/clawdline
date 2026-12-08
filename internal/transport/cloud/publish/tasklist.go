package publish

// Task list projection for the `orch/` snapshot, ported from
// `RemoteServer.cloudOrchestratorProjection` (`OrchestratorPersistence.swift`).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/app/cloudops"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

const (
	TaskListLimit              = 100
	TaskListBytesLimit         = 128 << 10
	taskReadLimit              = 50
	TaskListRereadSecondsLimit = 240
)

var cloudTaskFields = [][]string{
	{"id"}, {"state"}, {"title"}, {"created"}, {"finishedAt"}, {"childHistory"}, {"lingerCloseAt"},
	{"child", "terminalId"}, {"root", "terminalId"},
	{"usage", "total"}, {"usage", "costUsd"},
}

// TaskListChanged marks the local task list dirty and nudges the publisher to
// re-read it on the next pass.
func (p *Publisher) TaskListChanged() {
	p.tasks.moved.Store(true)
	if p.Watched() {
		p.Settle()
	}
}

func (p *Publisher) takeTaskListMoved() bool {
	if p.TaskListMoved != nil {
		return p.TaskListMoved() || p.tasks.moved.Swap(false)
	}
	return p.tasks.moved.Swap(false)
}

func (p *Publisher) readTasks(ctx context.Context) ([]map[string]any, bool) {
	p.tasks.reads.Add(1)
	p.tasks.readUnix.Store(p.now().Unix())
	res, err := p.Router.Do(ctx, cloudops.LocalRequest{
		Method: http.MethodGet, Path: "/v1/orchestrator/tasks",
		Query: map[string]string{"limit": strconv.Itoa(taskReadLimit)},
	})
	if err != nil || res.Status != http.StatusOK {
		p.logf("cloud: this machine's own task list could not be read: status=%d err=%v", res.Status, err)
		return nil, false
	}
	var root struct {
		Tasks []map[string]any `json:"tasks"`
	}
	decoder := json.NewDecoder(bytes.NewReader(res.Body))
	decoder.UseNumber()
	if err := decoder.Decode(&root); err != nil {
		p.logf("cloud: this machine's own task list was unreadable: %v", err)
		return nil, false
	}
	return root.Tasks, true
}

func projectTasks(rows []map[string]any, listed map[string]bool, roots map[string]string) ([]map[string]any, int) {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if cloudTaskRelevant(row, listed) {
			projected := cloudTaskProjection(row)
			child, _ := row["child"].(map[string]any)
			terminal, _ := child["terminalId"].(string)
			if row["childHistory"] == true && !listed[terminal] {
				delete(projected, "child")
				delete(projected, "root")
				out = append(out, projected)
				continue
			}
			out = append(out, withResolvedRoot(projected, roots))
		}
	}
	relevant := len(out)
	if len(out) > TaskListLimit {
		out = out[:TaskListLimit]
	}
	size := 0
	for i, row := range out {
		size += len(mustJSON(row))
		if i > 0 {
			size++
		}
		if size > TaskListBytesLimit {
			out = out[:i]
			break
		}
	}
	return out, relevant - len(out)
}

func withResolvedRoot(projected map[string]any, roots map[string]string) map[string]any {
	id, _ := projected["id"].(string)
	owner := roots[id]
	if owner == "" {
		return projected
	}
	root, _ := projected["root"].(map[string]any)
	if root == nil {
		root = map[string]any{}
		projected["root"] = root
	}
	root["terminalId"] = owner
	return projected
}

func cloudTaskRelevant(row map[string]any, listed map[string]bool) bool {
	state, _ := row["state"].(string)
	if !orchestrator.State(state).Terminal() {
		return true
	}
	if row["childHistory"] == true {
		return true
	}
	child, _ := row["child"].(map[string]any)
	terminal, _ := child["terminalId"].(string)
	return terminal != "" && listed[terminal]
}

func cloudTaskProjection(row map[string]any) map[string]any {
	out := map[string]any{}
	for _, path := range cloudTaskFields {
		if len(path) == 1 {
			if value, ok := row[path[0]]; ok {
				out[path[0]] = value
			}
			continue
		}
		parent, ok := row[path[0]].(map[string]any)
		if !ok {
			continue
		}
		value, ok := parent[path[1]]
		if !ok {
			continue
		}
		nested, _ := out[path[0]].(map[string]any)
		if nested == nil {
			nested = map[string]any{}
			out[path[0]] = nested
		}
		nested[path[1]] = value
	}
	return out
}

func (p *Publisher) noteListed(ids []string, authoritative bool) {
	if authoritative || p.index.listed == nil {
		p.index.listed = map[string]bool{}
	}
	for _, id := range ids {
		p.index.listed[id] = true
	}
}

func (p *Publisher) refreshTasks(ctx context.Context, rows map[string]map[string]any) {
	p.tasks.passes.Add(1)
	if p.takeTaskListMoved() {
		p.tasks.stale = true
	}
	if p.taskReadDue() {
		if read, ok := p.readTasks(ctx); ok {
			p.tasks.rows, p.tasks.readAt, p.tasks.stale = read, p.now(), false
			p.tasks.listed = nil
		}
	}
	if rows != nil {
		p.resolveTaskRoots(rows)
		p.detachReusedTaskTerminals(rows)
	}
	p.projectKeptTasks()
}

func (p *Publisher) detachReusedTaskTerminals(rows map[string]map[string]any) {
	for _, task := range p.tasks.rows {
		if task["childHistory"] != true {
			continue
		}
		child, _ := task["child"].(map[string]any)
		terminal, _ := child["terminalId"].(string)
		expected, _ := child["sessionId"].(string)
		observed, _ := rows[terminal]["sessionId"].(string)
		if expected != "" && observed != "" && observed != expected {
			delete(child, "terminalId")
			p.tasks.listed = nil
		}
	}
}

func sessionRowsByID(sessions []map[string]any) map[string]map[string]any {
	rows := make(map[string]map[string]any, len(sessions))
	for _, row := range sessions {
		if id, _ := row["id"].(string); id != "" {
			rows[id] = row
		}
	}
	return rows
}

const (
	rootCauseOffScreen  = "the root's tab was not on screen when the task list was read, and no listed row holds its conversation"
	rootCauseNotListed  = "the root's tab %s is not a listed row, and no listed row holds its conversation"
	rootCauseAmbiguous  = "more than one listed row holds the root's conversation"
	rootCauseNoSession  = ""
	rootCauseIsTheChild = "the root's tab is the child's own"
)

func conversationOwners(rows map[string]map[string]any) map[string]string {
	owners := make(map[string]string)
	for id, row := range rows {
		if conversation, _ := row["sessionId"].(string); conversation != "" {
			if _, exists := owners[conversation]; exists {
				owners[conversation] = ""
			} else {
				owners[conversation] = id
			}
		}
	}
	return owners
}

func taskRootIn(task map[string]any, rows map[string]map[string]any, owners map[string]string) (string, string) {
	root, _ := task["root"].(map[string]any)
	terminal, _ := root["terminalId"].(string)
	conversation, _ := root["sessionId"].(string)
	if terminal != "" && rows[terminal] != nil {
		return terminal, ""
	}
	if conversation == "" && terminal == "" {
		return "", rootCauseNoSession
	}
	owner, named := owners[conversation]
	switch {
	case conversation != "" && owner != "":
		return owner, ""
	case conversation != "" && named:
		return "", rootCauseAmbiguous
	case terminal != "":
		return "", fmt.Sprintf(rootCauseNotListed, terminal)
	default:
		return "", rootCauseOffScreen
	}
}

func (p *Publisher) resolveTaskRoots(rows map[string]map[string]any) {
	owners := conversationOwners(rows)
	roots := make(map[string]string, len(p.tasks.rows))
	for _, task := range p.tasks.rows {
		id, _ := task["id"].(string)
		if id == "" {
			continue
		}
		owner, _ := taskRootIn(task, rows, owners)
		if owner == "" {
			owner = carriedRootIn(task, p.tasks.roots, rows)
		}
		if owner != "" {
			roots[id] = owner
		}
	}
	p.tasks.roots = roots
}

func carriedRootIn(task map[string]any, kept map[string]string, rows map[string]map[string]any) string {
	id, _ := task["id"].(string)
	held := kept[id]
	if held == "" || rows[held] == nil {
		return ""
	}
	root, _ := task["root"].(map[string]any)
	want, _ := root["sessionId"].(string)
	if listed, _ := rows[held]["sessionId"].(string); listed != "" && listed != want {
		return ""
	}
	return held
}

func (p *Publisher) taskReadDue() bool {
	switch {
	case p.tasks.rows == nil || p.tasks.readAt.IsZero():
		return true
	case p.tasks.stale:
		return true
	case p.restating():
		return true
	default:
		return p.now().Sub(p.tasks.readAt) >= TaskListRereadSecondsLimit*time.Second
	}
}

func (p *Publisher) restating() bool {
	_, stated := p.index.published[descriptorKey]
	return !stated
}

func (p *Publisher) projectKeptTasks() {
	if p.tasks.rows == nil {
		return
	}
	if p.tasks.listed != nil && sameListed(p.tasks.listed, p.index.listed) && sameRoots(p.tasks.rootsProjected, p.tasks.roots) {
		return
	}
	projected, omitted := projectTasks(p.tasks.rows, p.index.listed, p.tasks.roots)
	if omitted != p.tasks.omitted {
		if omitted > 0 {
			p.logf("cloud: the orch snapshot carries %d task records and leaves out the %d oldest, past %d records or %d bytes",
				len(projected), omitted, TaskListLimit, TaskListBytesLimit)
		} else {
			p.logf("cloud: the orch snapshot carries every task record a viewer can reach again (%d)", len(projected))
		}
		p.tasks.omitted = omitted
	}
	p.tasks.tasks = projected
	p.tasks.listed = make(map[string]bool, len(p.index.listed))
	for id := range p.index.listed {
		p.tasks.listed[id] = true
	}
	p.tasks.rootsProjected = p.tasks.roots
}

func sameRoots(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for id, owner := range a {
		if b[id] != owner {
			return false
		}
	}
	return true
}

func sameListed(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for id := range a {
		if !b[id] {
			return false
		}
	}
	return true
}

// TaskListReading reports `cloud.task_list_reread_seconds` from atomic counters.
func (p *Publisher) TaskListReading() capacity.Reading {
	reads, passes := p.tasks.reads.Load(), p.tasks.passes.Load()
	cost := fmt.Sprintf("%d read(s) of this machine's own task list in %d pass(es)", reads, passes)
	at := p.tasks.readUnix.Load()
	if at == 0 {
		return capacity.Reading{Known: true, Note: "the task list has not been read yet; " + cost}
	}
	read := time.Unix(at, 0)
	return capacity.Reading{Known: true, Used: int64(p.now().Sub(read).Seconds()),
		OldestAt: read, Note: cost}
}
