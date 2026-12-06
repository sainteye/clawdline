package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/store"

	"github.com/sainteye/clawdline/internal/app"
	"github.com/sainteye/clawdline/internal/app/orchestrator"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// sessionDeliveryRequestBodyBytesLimit bounds one POST /v1/orchestrator/sessions/:id/complete
// JSON body (covering up to 256 KiB delivery evidence + 256 KiB attached report files + escaping overhead).
const sessionDeliveryRequestBodyBytesLimit = 1 << 20

func (s *Server) recordSessionDelivery(w http.ResponseWriter, r *http.Request, terminal, summary, evidence string, landing *orchestrator.SessionDeliveryLanding, decision json.RawMessage, reportFiles []session.ReportFile) {
	close, err := session.ParseReportClose(decision)
	if err != nil {
		writeAuthRefusal(w, http.StatusBadRequest, "work_close_invalid", "Use ready, or keep with a reason and optional until landing.",
			workArgumentDetails("work_close_invalid"))
		return
	}
	var proof orchestrator.SessionDeliveryLanding
	if landing != nil {
		proof = *landing
	}
	out, err := s.broker.ReportSessionDeliveryWithReport(r.Context(), terminal, summary, evidence, proof, close, reportFiles)
	if err != nil {
		writeWorkCommunicationRefusal(w, err, "session_report")
		return
	}
	s.workClose.changed()
	answer := contract.BrokerSessionDelivery{
		OK:                      true,
		Created:                 out.Created,
		Close:                   &out.Close,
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

// receiptSuperseded compares durable events, not the terminal's current
// activity. A run belongs to this conversation and assistant; a resumed
// conversation may have used another terminal before its current receipt.
func receiptSuperseded(in rowInput, receipt *contract.WorkDisposition) (bool, bool) {
	if in.latestRunErr != nil || in.latestDeliveryErr != nil {
		return false, false
	}
	if in.latestRun.Seq == 0 || receipt == nil || receipt.Scope != "session" {
		return false, true
	}
	var run struct {
		Session   string `json:"session_id"`
		Assistant string `json:"assistant"`
		At        int64  `json:"at"`
	}
	if json.Unmarshal(in.latestRun.Payload, &run) != nil || run.Session != in.live.ConversationID ||
		run.Assistant != in.live.Assistant {
		return false, false
	}
	// The current daemon writes both facts into one event ledger. Its sequence
	// distinguishes the order even when both timestamps share a second. A
	// retired Swift receipt has no sequence; only a strictly later time wins.
	if in.latestDelivery.Seq != 0 {
		var delivered struct {
			Conversation string `json:"conversation"`
			Assistant    string `json:"assistant"`
			At           int64  `json:"at"`
		}
		if json.Unmarshal(in.latestDelivery.Payload, &delivered) != nil {
			return false, false
		}
		if delivered.Conversation == in.live.ConversationID && delivered.Assistant == in.live.Assistant &&
			delivered.At == receipt.ReceiptAt {
			return in.latestRun.Seq > in.latestDelivery.Seq, true
		}
	}
	return run.At > receipt.ReceiptAt, true
}

func (s *Server) brokerWorkCloseAmendment(w http.ResponseWriter, r *http.Request, id string) {
	secret := taskSecret(r)
	record, _, err := s.broker.Authenticate(r.Context(), id, secret)
	if err != nil {
		writeWorkCommunicationRefusal(w, err, "credential")
		return
	}
	if r.URL.Query().Get("mode") == "close_revision" {
		writeJSON(w, map[string]int64{"input_revision": record.WorkInputRevision})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, keyBodyLimit)
	var body struct {
		Close         json.RawMessage `json:"close"`
		InputRevision *int64          `json:"input_revision"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || decoder.Decode(new(any)) != io.EOF ||
		body.InputRevision == nil || *body.InputRevision < 0 {
		writeAuthRefusal(w, http.StatusBadRequest, "bad_request", "Provide the close decision and the input revision from this task. / 請提供關閉決策與這個任務的輸入版號。",
			map[string]any{"field": "input_revision"})
		return
	}
	close, err := session.ParseReportClose(body.Close)
	if err != nil || close.Unstated {
		writeAuthRefusal(w, http.StatusBadRequest, "work_close_invalid", "Use ready, or keep with a reason and optional until landing.",
			workArgumentDetails("work_close_invalid"))
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		writeAuthRefusal(w, http.StatusBadRequest, "bad_request", "Use an Idempotency-Key for the close amendment. / 請提供關閉補報的冪等鍵。",
			map[string]any{"field": "idempotency_key"})
		return
	}
	raw, _ := json.Marshal(body)
	s.receipted(w, r, store.ReceiptKey{Scope: "task-close-amendment", Actor: id, Key: key}, requestDigest(raw),
		func(status int) bool { return status < 500 }, func(w http.ResponseWriter) {
			if err := s.broker.AmendWorkerClose(r.Context(), id, secret, close, *body.InputRevision); err != nil {
				writeWorkCommunicationRefusal(w, err, "close")
				return
			}
			s.workClose.changed()
			writeJSON(w, contract.BrokerAccepted{OK: true})
		})
}

func completionTaskSecret(r *http.Request) string {
	if secret := taskSecret(r); secret != "" {
		return secret
	}
	var body struct {
		Secret string `json:"secret"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	return body.Secret
}
