package sessionlifecycle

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
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/domain/work"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

func (s *Service) RecordSessionDelivery(w http.ResponseWriter, r *http.Request, terminal, summary, evidence string, landing *orchestrator.SessionDeliveryLanding, decision json.RawMessage, reportFiles []session.ReportFile) {
	close, err := session.ParseReportClose(decision)
	if err != nil {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "work_close_invalid", "Use ready, or keep with a reason and optional until landing.",
			daemonports.WorkArgumentDetails("work_close_invalid"))
		return
	}
	var proof orchestrator.SessionDeliveryLanding
	if landing != nil {
		proof = *landing
	}
	out, err := s.runtime.Broker.ReportSessionDeliveryWithReport(r.Context(), terminal, summary, evidence, proof, close, reportFiles)
	if err != nil {
		daemonports.WriteWorkCommunicationRefusal(w, err, "session_report")
		return
	}
	s.runtime.WorkViewerChanged()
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
	if s.runtime.Store != nil {
		rows, truncated, err = s.runtime.OpenDeliveredTodos(r.Context(), out.Conversation)
	}
	if err != nil {
		answer.OpenTodosUnknown = true
	} else {
		answer.OpenTodosTruncated = truncated
		for _, td := range rows {
			answer.OpenTodos = append(answer.OpenTodos, contract.BrokerOpenTodo{
				ID: td.ID, Text: app.TodoPreview(td.Text), SentAt: daemonports.OptionalUnix(td.SentAt), ReadAt: daemonports.OptionalUnix(td.ReadAt)})
		}
	}
	httptransport.WriteJSON(w, answer)
}

func (s *Service) WorkCloseAmendment(w http.ResponseWriter, r *http.Request, id string) {
	secret := daemonports.TaskSecret(r)
	record, _, err := s.runtime.Broker.Authenticate(r.Context(), id, secret)
	if err != nil {
		daemonports.WriteWorkCommunicationRefusal(w, err, "credential")
		return
	}
	if r.URL.Query().Get("mode") == "close_revision" {
		httptransport.WriteJSON(w, map[string]int64{"input_revision": record.WorkInputRevision})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, daemonports.WorkCloseAmendmentBodyBytes())
	var body struct {
		Close         json.RawMessage `json:"close"`
		InputRevision *int64          `json:"input_revision"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || decoder.Decode(new(any)) != io.EOF ||
		body.InputRevision == nil || *body.InputRevision < 0 {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "Provide the close decision and the input revision from this task. / 請提供關閉決策與這個任務的輸入版號。",
			map[string]any{"field": "input_revision"})
		return
	}
	close, err := session.ParseReportClose(body.Close)
	if err != nil || close.Unstated {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "work_close_invalid", "Use ready, or keep with a reason and optional until landing.",
			daemonports.WorkArgumentDetails("work_close_invalid"))
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "Use an Idempotency-Key for the close amendment. / 請提供關閉補報的冪等鍵。",
			map[string]any{"field": "idempotency_key"})
		return
	}
	raw, _ := json.Marshal(body)
	daemonports.WriteReceipted(s.runtime.Store.Tasks.Receipts, w, r, store.ReceiptKey{Scope: "task-close-amendment", Actor: id, Key: key}, httptransport.RequestDigest(raw),
		func(status int) bool { return status < 500 }, func(w http.ResponseWriter) {
			if err := s.runtime.Broker.AmendWorkerClose(r.Context(), id, secret, close, *body.InputRevision); err != nil {
				daemonports.WriteWorkCommunicationRefusal(w, err, "close")
				return
			}
			s.runtime.WorkViewerChanged()
			httptransport.WriteJSON(w, contract.BrokerAccepted{OK: true})
		})
}

func (s *Service) SessionDelivery(w http.ResponseWriter, r *http.Request, id string) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden",
			"Reporting root delivery needs the orchestrator token.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, daemonports.SessionDeliveryBodyBytes())
	var body struct {
		Summary     string                               `json:"summary"`
		Evidence    json.RawMessage                      `json:"delivery_evidence,omitempty"`
		Landing     *orchestrator.SessionDeliveryLanding `json:"landing,omitempty"`
		Close       json.RawMessage                      `json:"close,omitempty"`
		ReportFiles []session.ReportFile                 `json:"report_files,omitempty"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || decoder.Decode(new(any)) != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httptransport.WriteAuthRefusal(w, http.StatusRequestEntityTooLarge, "request_too_large", "The delivery report body exceeds the maximum allowed size.")
			return
		}
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "The body must contain string summary and optional string delivery_evidence.")
		return
	}
	evidence := ""
	if body.Evidence != nil {
		if json.Unmarshal(body.Evidence, &evidence) != nil || string(body.Evidence) == "null" {
			httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "delivery_evidence_invalid", "delivery_evidence_invalid")
			return
		}
		if evidence == "" {
			httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "delivery_evidence_invalid", "delivery_evidence_invalid")
			return
		}
		if r.Header.Get("Idempotency-Key") == "" {
			httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "idempotency_key_required", "idempotency_key_required")
			return
		}
	}
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		payload, _ := json.Marshal(body)
		daemonports.WriteReceipted(s.runtime.Store.Tasks.Receipts, w, r, store.ReceiptKey{Scope: "session-delivery", Actor: id, Key: key}, httptransport.RequestDigest(payload),
			func(status int) bool { return status < 500 }, func(w http.ResponseWriter) {
				s.RecordSessionDelivery(w, r, id, body.Summary, evidence, body.Landing, body.Close, body.ReportFiles)
			})
		return
	}
	s.RecordSessionDelivery(w, r, id, body.Summary, evidence, body.Landing, body.Close, body.ReportFiles)
}
