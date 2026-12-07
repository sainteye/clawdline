package workmetrics

import (
	"time"

	"github.com/sainteye/clawdline/internal/app/workmetrics"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (b graphBuilder) addInterruptions(s snapshot) {
	for id, m := range b.messages {
		if m.DecisionReply != nil {
			b.Link(scoped("offer", keyOf(id), m.DecisionReply.OfferID), turnRef(keyOf(id), m.TurnID))
		}
	}
	turnsByBot := make(map[pa.BotKey][]ref)
	for id := range b.turns {
		turnsByBot[keyOf(id)] = append(turnsByBot[keyOf(id)], id)
	}
	for _, row := range s.permissions {
		p := row.val
		id := scoped("offer", row.key, p.ID)
		at := s.offeredAt[id]
		if p.Kind == pa.DecisionOfferKind {
			if p.Decision == nil || p.Decision.Memory != "" {
				continue
			}
			b.linkDecision(id, p, turnsByBot[row.key])
			if at.IsZero() && !p.ExpiresAt.IsZero() {
				at = p.ExpiresAt.Add(-pa.DecisionOfferTTL)
			}
		} else {
			b.Link(turnRef(row.key, p.TurnID), id)
		}
		b.AddAttention(id, id, at)
	}
	for _, d := range s.decisions {
		id := workmetrics.Named("decision", d.id)
		at := timestamp(d.at)
		if d.task != "" {
			b.AddAttention(task(d.task), id, at)
		} else {
			b.AddAttention(b.sessionOwner(d.session), id, at)
		}
	}
	for _, n := range s.notes {
		id := workmetrics.Named("note", n.id)
		at := timestamp(n.at)
		b.AddAttention(b.sessionOwner(n.source), id, at)
	}
}

func (b graphBuilder) linkDecision(id ref, p pa.PermissionOffer, candidates []ref) {
	d := p.Decision
	key := keyOf(id)
	switch {
	case d.ExchangeID != "":
		b.Link(workmetrics.Exchange(key.MachineID, d.ExchangeID), id)
	case d.RequestTurnID != "":
		b.Link(turnRef(key, d.RequestTurnID), id)
	case p.TurnID != "":
		b.Link(turnRef(key, p.TurnID), id)
	default:
		// Legacy direct offers did not store the requester turn. The old
		// deterministic ID can prove the link without guessing from order.
		for _, candidate := range candidates {
			if pa.DecisionOfferID(candidate.ID, d.Question, d.Memory) == p.ID {
				b.Link(candidate, id)
				return
			}
		}
	}
}

func timestamp(seconds int64) time.Time {
	if seconds <= 0 {
		return time.Time{}
	}
	return time.Unix(seconds, 0).UTC()
}
