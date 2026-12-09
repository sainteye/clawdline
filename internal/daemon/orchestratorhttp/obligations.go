package orchestratorhttp

import (
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/task"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// obligations publishes everything still owed, loudest first.
//
// This is the route that replaces asking. Every row names who can clear it, how
// long it has been owed and how loud it has become, so "what is stuck and who
// has to move" is read rather than broadcast — the alternative costs one turn
// from every recipient and has already produced seventeen replies all saying
// nothing was wrong.
//
// What is owed is read off the broker's own records — one row per landing
// still pending — and not off a table of its own (D01): the table this used to
// read was written by a dispatch path the broker never took, so a delivery
// waiting to land was never on it.
func (s *Service) obligations(w http.ResponseWriter, r *http.Request) {
	open, err := s.broker().Maintenance.Owed(r.Context(), s.reading(r.Context()).Sessions)
	if err != nil {
		httptransport.WriteRawRefusal(w, http.StatusInternalServerError, "store_unreadable", err.Error())
		return
	}

	now := time.Now()
	rows := make([]contract.Obligation, 0, len(open))
	for _, o := range open {
		rows = append(rows, contract.Obligation{
			ID:         o.ID,
			Kind:       contract.ObligationKind(o.Kind),
			Subject:    o.Subject,
			Mover:      daemonports.WireMover(o.Mover),
			OpenedAt:   o.OpenedAt.Unix(),
			AgeSeconds: int64(o.Age(now).Seconds()),
			Escalation: contract.Escalation(o.Escalate(now, task.DefaultThresholds)),
			Evidence:   contract.Evidence(o.Evidence),
			Note:       o.Note,
		})
	}
	httptransport.WriteJSON(w, contract.ObligationList{
		Obligations: rows,
		Stuck:       int64(len(task.Stuck(open, now, task.DefaultThresholds))),
		At:          now.Unix(),
	})
}
