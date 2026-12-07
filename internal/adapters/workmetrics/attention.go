package workmetrics

import (
	"time"

	"github.com/sainteye/clawdline/internal/app/workmetrics"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (b graphBuilder) addInterruptions(s snapshot) {
	for _, id := range sortedRefs(b.messages) {
		m := b.messages[id]
		turn := b.turn(keyOf(id), m.TurnID)
		if m.DecisionReply != nil {
			b.Link(scoped("offer", keyOf(id), m.DecisionReply.OfferID), turn)
		}
	}
	for _, row := range s.permissions {
		p := row.val
		// A decision offer with no memory payload is an ask_person question.
		// Native permission prompts are also presented to the person.
		if p.Kind == pa.DecisionOfferKind && (p.Decision == nil || p.Decision.Memory != "") {
			continue
		}
		id := scoped("offer", row.key, p.ID)
		b.Link(b.turn(row.key, p.TurnID), id)
		if p.Decision != nil {
			b.Link(workmetrics.Exchange(row.key.MachineID, p.Decision.ExchangeID), id)
		}
		b.AddAttention(id, id, s.offeredAt[id])
	}
	for _, d := range s.decisions {
		id := workmetrics.Named("decision", d.id)
		at := timestamp(d.at)
		b.AddAttention(task(d.task), id, at)
		b.AddAttention(board(d.work), id, at)
		for _, ref := range b.sessions[d.session] {
			b.AddAttention(ref, id, at)
		}
	}
	for _, n := range s.notes {
		id := workmetrics.Named("note", n.id)
		at := timestamp(n.at)
		owners := b.sessions[n.source]
		if len(owners) == 0 && n.source != "" && n.source == n.target {
			owners = b.terminals[n.terminal]
		}
		for _, ref := range owners {
			b.AddAttention(ref, id, at)
		}
	}
}

func timestamp(seconds int64) time.Time {
	if seconds <= 0 {
		return time.Time{}
	}
	return time.Unix(seconds, 0).UTC()
}
