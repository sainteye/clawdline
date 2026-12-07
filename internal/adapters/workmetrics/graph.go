package workmetrics

import (
	"cmp"
	"sort"
	"time"

	"github.com/sainteye/clawdline/internal/app/workmetrics"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type ref = workmetrics.Ref

type graphBuilder struct {
	*workmetrics.Graph
	turns       map[ref]pa.Turn
	messages    map[ref]pa.Message
	sessions    map[string][]ref
	terminals   map[string][]ref
	turnMachine map[string][]ref
}

func (s snapshot) graph() *workmetrics.Graph {
	b := graphBuilder{
		Graph: workmetrics.NewGraph(), turns: map[ref]pa.Turn{}, messages: map[ref]pa.Message{},
		sessions: map[string][]ref{}, terminals: map[string][]ref{},
		turnMachine: map[string][]ref{},
	}
	for _, row := range s.turns {
		b.turns[turnRef(row.key, row.val.ID)] = row.val
	}
	for _, row := range s.messages {
		b.messages[scoped("message", row.key, row.val.ID)] = row.val
	}
	for id := range b.turns {
		b.turnMachine[id.ID] = append(b.turnMachine[id.ID], id)
	}
	b.addTurns()
	b.addExchanges(s.exchanges)
	b.addWork(s)
	b.addInterruptions(s)
	return b.Graph
}

func scoped(kind string, key pa.BotKey, id string) ref {
	return ref{Kind: kind, ID: id, MachineID: key.MachineID, BotID: key.BotID}
}

func task(id string) ref                   { return workmetrics.Named("task", id) }
func board(id string) ref                  { return workmetrics.Named("board_item", id) }
func turnRef(key pa.BotKey, id string) ref { return scoped("turn", key, id) }

func keyOf(id ref) pa.BotKey {
	return pa.BotKey{MachineID: id.MachineID, BotID: id.BotID}
}

func (b graphBuilder) turn(key pa.BotKey, id string) ref {
	exact := turnRef(key, id)
	if _, ok := b.turns[exact]; ok {
		return exact
	}
	var found ref
	for _, candidate := range b.turnMachine[id] {
		if candidate.MachineID == key.MachineID {
			if found.ID != "" {
				return exact
			}
			found = candidate
		}
	}
	if found.ID != "" {
		return found
	}
	return exact
}

func (b graphBuilder) addTurns() {
	for _, id := range sortedRefs(b.turns) {
		t := b.turns[id]
		key := keyOf(id)
		m := b.messages[scoped("message", key, t.MessageID)]
		if t.ID != "" && t.Origin == pa.UserOrigin && !m.At.IsZero() &&
			m.Kind == pa.UserMessage && m.DecisionReply == nil {
			b.Starts = append(b.Starts, workmetrics.Start{Ref: id, At: m.At})
		}
		b.Link(b.turn(key, pa.RestartSourceTurn(t)), id)
		b.Link(id, b.turn(key, t.JoinedTurnID))
		b.Link(task(pa.WorkCompletionTask(t)), id)
		for _, exchangeID := range []string{t.ExchangeID, t.DecisionExchangeID} {
			b.Link(workmetrics.Exchange(id.MachineID, exchangeID), id)
		}
	}
}

func sortedRefs[T any](m map[ref]T) []ref {
	out := make([]ref, 0, len(m))
	for r := range m {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.MachineID != b.MachineID:
			return a.MachineID < b.MachineID
		case a.BotID != b.BotID:
			return a.BotID < b.BotID
		case a.Kind != b.Kind:
			return a.Kind < b.Kind
		default:
			return a.ID < b.ID
		}
	})
	return out
}

func (b graphBuilder) addExchanges(rows []record[pa.Exchange]) {
	for _, row := range rows {
		x := row.val
		id := workmetrics.Exchange(row.key.MachineID, x.ID)
		from := b.turn(x.Source.Key, x.SourceTurnID)
		to := b.turn(x.Recipient().Key, x.RequestTurnID)
		b.Link(from, id)
		b.Link(id, to)
		b.Link(id, b.turn(x.Source.Key, x.ReplyTurnID))
		if accepted := b.turns[to].StartedAt; accepted != nil && x.Source.Key != x.Target.Key {
			// A supplement can point to the same recipient turn.
			b.Handoffs[to] = *accepted
		}
		b.Link(workmetrics.Exchange(row.key.MachineID, x.ReplyTo), id)
	}
}

func (b graphBuilder) bindSession(owner ref, conversation, terminal string) {
	if conversation != "" {
		b.sessions[conversation] = append(b.sessions[conversation], owner)
	}
	if terminal != "" {
		b.terminals[terminal] = append(b.terminals[terminal], owner)
	}
}

func (b graphBuilder) addWork(s snapshot) {
	for _, row := range s.roots {
		a := row.val
		id := task(a.ID)
		if a.Executor != nil && a.Executor.TerminalID != "" {
			b.Handoffs[id] = timestamp(a.Executor.OpenedAt)
			b.bindSession(id, "", a.Executor.TerminalID)
		}
		if a.BotOwner != nil {
			owner := a.BotOwner
			b.Link(b.turn(owner.Fence.Key, owner.TurnID), id)
			b.Link(id, board(owner.BoardItemID))
			d := s.reports[owner.DeliveryID]
			if d.Repository != "" {
				d.Repository = a.ProjectDir
			}
			b.addDelivery(id, d)
		}
	}
	for _, row := range s.tasks {
		t := row.val
		id := task(t.ID)
		if t.ChildTerminalID != "" || t.ChildConversationID != "" {
			b.Handoffs[id] = t.SpawnedAt
		}
		if t.AssistantOwner != nil {
			owner := t.AssistantOwner
			b.Link(b.turn(owner.Fence.Key, owner.TurnID), id)
		}
		b.bindSession(id, t.ChildConversationID, t.ChildTerminalID)
		for _, workID := range append([]string{t.WorkID}, t.AlsoWorkIDs...) {
			b.Link(id, board(workID))
		}
		if l := t.Landing; l != nil && (l.State == "landed" || l.State == "incorporated") && l.Target == "main" {
			b.addCommit(id, cmp.Or(l.Repo, t.Repository), l.Commit, l.At, l.TargetCommit != "")
		}
	}
	for _, row := range s.work {
		w := row.val
		id := task(w.TaskID)
		b.Link(b.turn(row.key, w.TurnID), id)
		b.Link(workmetrics.Exchange(row.key.MachineID, w.PeerExchangeID), id)
		b.Link(id, board(w.BoardItemID))
		b.bindSession(id, w.WorkerSession, w.WorkerTerminal)
		b.addDelivery(id, s.reports[w.RootReportID])
	}
	// Bind all worker identities before joining descendants. Their receipts
	// can arrive in a different order from the terminals being opened.
	for _, row := range s.tasks {
		t := row.val
		id := task(t.ID)
		var parents []ref
		if t.Root != nil {
			parents = b.sessions[t.Root.SessionID]
		}
		if len(parents) == 0 {
			parents = b.terminals[t.RootTerminalID]
		}
		for _, parent := range parents {
			b.Link(parent, id)
		}
	}
	for _, a := range s.landings {
		b.addCommit(board(a.work), a.repository, a.commit, timestamp(a.at), true)
	}
}

func (b graphBuilder) addDelivery(id ref, d delivery) {
	b.bindSession(id, d.conversation, "")
	b.addCommit(id, d.Repository, d.SHA, d.at, false)
}

func (b graphBuilder) addCommit(id ref, repo, sha string, at time.Time, verified bool) {
	if id.ID != "" && sha != "" {
		b.Landings[id] = append(b.Landings[id], workmetrics.Landing{
			Commit: workmetrics.Commit{Repository: repo, SHA: sha}, RecordedAt: at, Verified: verified,
		})
	}
}
