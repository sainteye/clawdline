package workmetrics

import (
	"cmp"
	"time"

	"github.com/sainteye/clawdline/internal/app/workmetrics"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type ref = workmetrics.Ref

type graphBuilder struct {
	*workmetrics.Graph
	turns    map[ref]pa.Turn
	messages map[ref]pa.Message
	sessions map[string][]ref
}

func (s snapshot) graph() *workmetrics.Graph {
	b := graphBuilder{
		Graph: workmetrics.NewGraph(), turns: map[ref]pa.Turn{}, messages: map[ref]pa.Message{},
		sessions: map[string][]ref{},
	}
	for _, row := range s.turns {
		b.turns[turnRef(row.key, row.val.ID)] = row.val
	}
	for _, row := range s.messages {
		b.messages[scoped("message", row.key, row.val.ID)] = row.val
	}
	b.addTurns(s.hiddenWorkers)
	b.addExchanges(s.exchanges)
	b.addBackground(s.background)
	b.addWork(s)
	b.addInterruptions(s)
	return b.Graph
}

func scoped(kind string, key pa.BotKey, id string) ref {
	return ref{Kind: kind, ID: id, MachineID: key.MachineID, BotID: key.BotID}
}

func task(id string) ref                   { return workmetrics.Named("task", id) }
func turnRef(key pa.BotKey, id string) ref { return scoped("turn", key, id) }

func keyOf(id ref) pa.BotKey {
	return pa.BotKey{MachineID: id.MachineID, BotID: id.BotID}
}

func (b graphBuilder) addTurns(hiddenWorkers map[pa.BotKey]bool) {
	for id, t := range b.turns {
		key := keyOf(id)
		m := b.messages[scoped("message", key, t.MessageID)]
		if pa.DirectUserTurn(t) && !hiddenWorkers[key] && !m.At.IsZero() &&
			m.Kind == pa.UserMessage && m.DecisionReply == nil {
			b.Starts = append(b.Starts, workmetrics.Start{Ref: id, At: m.At})
		}
		b.Link(turnRef(key, pa.RestartSourceTurn(t)), id)
		b.Link(id, turnRef(key, t.JoinedTurnID))
		b.Link(task(pa.WorkCompletionTask(t)), id)
		for _, exchangeID := range []string{t.ExchangeID, t.DecisionExchangeID} {
			b.Link(workmetrics.Exchange(id.MachineID, exchangeID), id)
		}
	}
}

func (b graphBuilder) addBackground(workers []backgroundWorker) {
	for _, w := range workers {
		if w.origin != "" {
			key := pa.BotKey{MachineID: w.owner.MachineID, BotID: w.worker}
			b.Link(turnRef(w.owner, w.origin), turnRef(key, pa.BackgroundBriefTurnID(w.task)))
		}
	}
}

func (b graphBuilder) addExchanges(rows []record[pa.Exchange]) {
	for _, row := range rows {
		x := row.val
		id := workmetrics.Exchange(row.key.MachineID, x.ID)
		from := turnRef(x.Source.Key, x.SourceTurnID)
		to := turnRef(x.Recipient().Key, x.RequestTurnID)
		b.Link(from, id)
		b.Link(id, to)
		b.Link(id, turnRef(x.Source.Key, x.ReplyTurnID))
		if accepted := b.turns[to].StartedAt; accepted != nil && x.Source.Key != x.Target.Key {
			// A supplement can point to the same recipient turn.
			b.Handoffs[to] = *accepted
		}
		b.Link(workmetrics.Exchange(row.key.MachineID, x.ReplyTo), id)
	}
}

func (b graphBuilder) bindSession(owner ref, conversation string) {
	if conversation == "" || owner.ID == "" {
		return
	}
	for _, known := range b.sessions[conversation] {
		if known == owner {
			return
		}
	}
	b.sessions[conversation] = append(b.sessions[conversation], owner)
}

func (b graphBuilder) sessionOwner(conversation string) ref {
	if owners := b.sessions[conversation]; len(owners) == 1 {
		return owners[0]
	}
	return ref{}
}

func (b graphBuilder) addWork(s snapshot) {
	b.addRoots(s)
	for _, row := range s.tasks {
		t := row.val
		id := task(t.ID)
		if t.ChildTerminalID != "" || t.ChildConversationID != "" {
			b.Handoffs[id] = t.SpawnedAt
		}
		if t.AssistantOwner != nil {
			owner := t.AssistantOwner
			b.Link(turnRef(owner.Fence.Key, owner.TurnID), id)
		}
		b.bindSession(id, t.ChildConversationID)
		if l := t.Landing; l != nil && (l.State == "landed" || l.State == "incorporated") && l.Target == "main" {
			b.addCommit(id, cmp.Or(l.Repo, t.Repository), l.Commit, l.At, l.TargetCommit != "")
		}
	}
	for _, row := range s.work {
		w := row.val
		id := task(w.TaskID)
		b.Link(turnRef(row.key, w.TurnID), id)
		b.Link(workmetrics.Exchange(row.key.MachineID, w.PeerExchangeID), id)
		b.bindSession(id, w.WorkerSession)
	}
	for _, row := range s.tasks {
		t := row.val
		id := task(t.ID)
		if t.ParentRootAssignmentID != "" {
			b.Link(task(t.ParentRootAssignmentID), id)
		} else if t.Root != nil && t.Root.SessionID != "" {
			b.Link(b.sessionOwner(t.Root.SessionID), id)
		}
	}
	for _, a := range s.landings {
		b.addCommit(b.sessionOwner(a.session), a.repository, a.commit, timestamp(a.at), true)
	}
}
func (b graphBuilder) addCommit(id ref, repo, sha string, at time.Time, verified bool) {
	if id.ID != "" && sha != "" {
		b.Landings[id] = append(b.Landings[id], workmetrics.Landing{
			Commit: workmetrics.Commit{Repository: repo, SHA: sha}, RecordedAt: at, Verified: verified,
		})
	}
}
