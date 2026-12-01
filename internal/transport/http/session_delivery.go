package http

import (
	"errors"
	"net/http"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/work"
)

func (s *Server) recordSessionDelivery(w http.ResponseWriter, r *http.Request, terminal, summary, evidence string, landing *orchestrator.SessionDeliveryLanding) {
	var proof orchestrator.SessionDeliveryLanding
	if landing != nil {
		proof = *landing
	}
	out, err := s.broker.ReportSessionDeliveryWithEvidence(r.Context(), terminal, summary, evidence, proof)
	if err != nil {
		writeBrokerError(w, err)
		return
	}
	s.workClose.changed()
	answer := contract.BrokerSessionDelivery{
		OK:                      true,
		Created:                 out.Created,
		DeliveryEvidenceSha256:  out.EvidenceSHA256,
		DeliveryEvidenceCommits: int64(out.EvidenceCommits),
		Disposition: contract.BrokerDisposition{
			Scope:     out.Scope,
			Title:     out.Summary,
			Evidence:  out.Evidence,
			ReceiptAt: out.At.Unix(),
		},
		OpenTodos: []contract.BrokerOpenTodo{},
	}
	// The receipt is already recorded. What follows only reminds the Session
	// of to-dos the person sent that it has not checked off, so a failed read
	// is said as unknown and never turns the receipt into a refusal.
	var rows []work.DirectTodoV2
	var truncated bool
	err = errors.New("no store")
	if s.store != nil {
		rows, truncated, err = s.workV2().OpenDeliveredTodos(r.Context(), out.Conversation)
	}
	if err != nil {
		answer.OpenTodosUnknown = true
	} else {
		answer.OpenTodosTruncated = truncated
		for _, td := range rows {
			answer.OpenTodos = append(answer.OpenTodos, contract.BrokerOpenTodo{
				ID: td.ID, Text: app.TodoPreview(td.Text), SentAt: optionalUnix(td.SentAt), ReadAt: optionalUnix(td.ReadAt)})
		}
	}
	writeJSON(w, answer)
}
