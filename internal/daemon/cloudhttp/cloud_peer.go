package cloudhttp

// Local and paired-viewer routes for a fixed machine peer exchange. The
// target inbox is structured work, never injected into ordinary chat.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	peerapp "github.com/sainteye/clawdline/internal/app/agenthandoff"
	peercontract "github.com/sainteye/clawdline/internal/domain/agenthandoff"
	"github.com/sainteye/clawdline/internal/domain/auth"
	cloudtransport "github.com/sainteye/clawdline/internal/transport/cloud"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

type CloudPeerLine interface {
	PublishPeer(context.Context, peercontract.Request, []byte) (peerapp.Result, error)
	ControlPeer(context.Context, cloudtransport.PeerControlInput) (cloudtransport.PeerControlResult, error)
}

func (s *Service) cloudPeerControlRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "bad_request", "A peer pair or grant is changed with POST.")
		return
	}
	access := httptransport.AccessOf(r).Verdict()
	if !access.Allowed || !(access.Local || access.Caps.Has(auth.Send)) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This device may not manage machine peer grants.")
		return
	}
	line := s.peerLine()
	if line == nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "peer_unavailable", "The machine peer line is unavailable.")
		return
	}
	var input cloudtransport.PeerControlInput
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&input); err != nil {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The peer control request is invalid.")
		return
	}
	answer, err := line.ControlPeer(r.Context(), input)
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, "peer_control_refused", "The machine peer action was refused.")
		return
	}
	httptransport.WriteJSON(w, answer)
}

func (s *Service) peerLine() CloudPeerLine {
	line, ok := httptransport.RegisteredCloudLine(s.stateDir)
	if !ok {
		return nil
	}
	peer, _ := line.(CloudPeerLine)
	return peer
}

// PeerReceipts gives the machine peer receiver this daemon's existing durable
// idempotency table. The Cloud link never receives a viewer credential here.
func (s *Service) PeerReceipts() peerapp.Receipts {
	if s.runtime.Store == nil {
		return nil
	}
	return s.runtime.Store.Tasks.Receipts
}

// PeerExecute is called only after authenticated envelope opening, two fresh
// authority reads and a receipt claim. A message or handoff lands in a
// separate inbox with its exact source and target execution identity.
func (s *Service) PeerExecute(ctx context.Context, request peercontract.Request, body []byte) error {
	if err := s.CloudAdmitExecution(ctx, request.Target.MachineID, request.Target.SessionID, request.Target.ExecutionGeneration); err != nil {
		return err
	}
	st, err := s.openPeerStore()
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.putMessage(ctx, request, body); err != nil {
		return err
	}
	if s.runtime.Broker == nil {
		return errors.New("peer_session_delivery_unavailable")
	}
	// The broker's durable idempotency receipt prevents an uncertain send from
	// being injected twice. Recheck the exact execution at the effect boundary.
	if err := s.CloudAdmitExecution(ctx, request.Target.MachineID, request.Target.SessionID, request.Target.ExecutionGeneration); err != nil {
		return err
	}
	notice, err := json.Marshal(map[string]any{"protocol": "clawdline.peer_message", "request": request,
		"read_with": "clawdline remote inbox " + request.RequestID})
	if err != nil {
		return err
	}
	_, err = s.runtime.Broker.RemoteTaskNotice(ctx, request.Target.SessionID, string(notice), "peer-message-"+request.RequestID)
	return err
}

func (s *Service) cloudPeerSendRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "bad_request", "A peer message is sent with POST.")
		return
	}
	access := httptransport.AccessOf(r).Verdict()
	if !access.Allowed || !(access.Local || access.Caps.Has(auth.Send)) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This device may not send peer work.")
		return
	}
	line := s.peerLine()
	if line == nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "peer_unavailable", "The machine peer line is unavailable.")
		return
	}
	var input struct {
		Request peercontract.Request `json:"request"`
		Body    string               `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, peercontract.MaxBodyBytes+4096)).Decode(&input); err != nil ||
		len(input.Body) == 0 || len(input.Body) > peercontract.MaxBodyBytes {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The peer request or body is invalid.")
		return
	}
	result, err := line.PublishPeer(r.Context(), input.Request, []byte(input.Body))
	if err != nil {
		code := "peer_send_unavailable"
		var refusal peercontract.Refusal
		if errors.As(err, &refusal) {
			code = refusal.Error()
		}
		httptransport.WriteJSON(w, peerapp.Result{RequestID: input.Request.RequestID, Code: code,
			MachineExecution: "unknown", RelayAccepted: "unknown", RelayDelivered: "unknown",
			SessionDelivered: "unknown", AgentObserved: "unknown", AgentAcknowledged: "unknown"})
		return
	}
	httptransport.WriteJSON(w, result)
}

func (s *Service) cloudPeerInboxRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "bad_request", "A peer inbox is read with GET.")
		return
	}
	access := httptransport.AccessOf(r).Verdict()
	if !access.Allowed || !(access.Local || access.Caps.Has(auth.Read)) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This device may not read the peer inbox.")
		return
	}
	query := r.URL.Query()
	machine, session, generation := query.Get("machine_id"), query.Get("session_id"), query.Get("execution_generation")
	if len(query.Get("before")) > 128 {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "The peer inbox cursor is invalid.")
		return
	}
	if err := s.CloudAdmitExecution(r.Context(), machine, session, generation); err != nil {
		httptransport.WriteRefusal(w, http.StatusConflict, "execution_generation_changed", "The target Session execution changed or could not be verified.")
		return
	}
	st, err := s.openPeerStore()
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "peer_unavailable", "The peer inbox is unavailable.")
		return
	}
	defer st.Close()
	items, nextBefore, err := st.InboxPage(r.Context(), peercontract.Endpoint{
		MachineID: machine, SessionID: session, ExecutionGeneration: generation,
	}, query.Get("before"))
	if err != nil {
		if isMissingPeerRecord(err) {
			httptransport.WriteRefusal(w, http.StatusNotFound, "peer_cursor_not_found", "The peer inbox cursor does not belong to this execution.")
			return
		}
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "peer_unavailable", "The peer inbox is unavailable.")
		return
	}
	type inboxDelivery struct {
		Request    peercontract.Request `json:"request"`
		BodyBase64 string               `json:"body_base64"`
		At         time.Time            `json:"at"`
		Receipt    peerapp.Result       `json:"receipt"`
	}
	filtered := make([]inboxDelivery, 0, len(items))
	for _, item := range items {
		actor, key, _ := peercontract.ReceiptIdentity(item.Request)
		claim, err := s.runtime.Store.Tasks.Receipts.LookupReceipt(r.Context(), store.ReceiptKey{
			Scope: peercontract.ReceiptScope, Actor: actor, Key: key,
		})
		if err != nil {
			httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "peer_receipt_unavailable", "The target receipt is unavailable.")
			return
		}
		receipt := peerapp.Result{RequestID: item.Request.RequestID, Code: "handoff_receipt_unavailable",
			MachineExecution: "unknown", RelayAccepted: "unknown", RelayDelivered: "unknown",
			SessionDelivered: "unknown", AgentObserved: "unknown", AgentAcknowledged: "unknown"}
		if claim.Outcome == store.ReceiptReplay {
			var saved peerapp.Result
			if json.Unmarshal(claim.Answer.Body, &saved) == nil && saved.RequestID == item.Request.RequestID {
				receipt = saved
			}
		} else if claim.Outcome == store.ReceiptPending {
			receipt.Code, receipt.MachineExecution = "handoff_receipt_pending", "pending"
		}
		filtered = append(filtered, inboxDelivery{Request: item.Request,
			BodyBase64: base64.StdEncoding.EncodeToString([]byte(item.Body)), At: item.At, Receipt: receipt})
	}
	httptransport.WriteJSON(w, struct {
		MachineID          string          `json:"machine_id"`
		SessionID          string          `json:"session_id"`
		ExpectedGeneration string          `json:"expected_generation"`
		NextBefore         string          `json:"next_before,omitempty"`
		Items              []inboxDelivery `json:"items"`
	}{MachineID: machine, SessionID: session, ExpectedGeneration: generation, NextBefore: nextBefore, Items: filtered})
}

func (s *Service) cloudPeerOutboxRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "bad_request", "A peer relay receipt is read with GET.")
		return
	}
	access := httptransport.AccessOf(r).Verdict()
	if !access.Allowed || !(access.Local || access.Caps.Has(auth.Read)) {
		httptransport.WriteRefusal(w, http.StatusForbidden, "forbidden", "This device may not read peer relay receipts.")
		return
	}
	rawID := strings.TrimPrefix(httptransport.RoutePath(r), "/v1/cloud/peer/outbox/")
	if rawID == "" || strings.Contains(rawID, "/") {
		httptransport.WriteRefusal(w, http.StatusBadRequest, "bad_request", "A peer request ID is required.")
		return
	}
	id := httptransport.DecodeSegment(rawID)
	st, err := s.openPeerStore()
	if err != nil {
		httptransport.WriteRefusal(w, http.StatusServiceUnavailable, "peer_unavailable", "The peer relay receipt is unavailable.")
		return
	}
	defer st.Close()
	item, err := st.Outbox(r.Context(), id)
	if err != nil || item.Request.Source.MachineID != s.executionMachine() {
		httptransport.WriteRefusal(w, http.StatusNotFound, "peer_request_missing", "This machine has no such peer request.")
		return
	}
	httptransport.WriteJSON(w, item)
}
