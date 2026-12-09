package orchestratorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// The rest of the coordination plane's routes (design-decisions §6 W5): file
// waits, the completion ledger's manual path, and detached tasks.
// Every change here needs the orchestrator token (gate.go writePolicy); the
// reads a phone has a use for — the waits — are read-level.

// --- file waits ---------------------------------------------------------------

func (s *Service) waitsRoute(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimSuffix(httptransport.RoutePath(r), "/")
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	switch {
	case p == "/v1/orchestrator/waits" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		rows, err := s.broker().Coordination.Waits(ctx)
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		out := contract.WaitList{Waits: make([]contract.Wait, 0, len(rows)), At: time.Now().Unix()}
		for _, row := range rows {
			out.Waits = append(out.Waits, wireWait(row))
		}
		httptransport.WriteJSON(w, out)
	case p == "/v1/orchestrator/waits" && r.Method == http.MethodPost:
		if !httptransport.MachineAuthed(r) {
			httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "Registering a wait needs the orchestrator token.")
			return
		}
		var body contract.WaitRequest
		if !daemonports.DecodeClosed(w, r, &body, "repository", "paths", "owner_session_id", "waiter_session_id", "reason", "release_condition") {
			return
		}
		out, err := s.broker().Coordination.RegisterWait(ctx, dispatchsvc.WaitRequest{
			Repository: body.Repository, Paths: body.Paths, Owner: strings.TrimSpace(body.OwnerSessionID),
			Waiter: strings.TrimSpace(body.WaiterSessionID), Reason: body.Reason, ReleaseCondition: body.ReleaseCondition,
		})
		if err != nil {
			if ref, ok := err.(model.Refusal); ok && out.Wait.ID != "" {
				if ref.Extra == nil {
					ref.Extra = map[string]any{}
				}
				ref.Extra["wait"] = wireWait(out.Wait)
				httptransport.WriteBrokerRefusal(w, ref)
				return
			}
			daemonports.WriteBrokerError(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.WaitResult{OK: true, Deduplicated: out.Deduplicated, Wait: wireWait(out.Wait)})
	case strings.HasPrefix(p, "/v1/orchestrator/waits/") && r.Method == http.MethodPost:
		if !httptransport.MachineAuthed(r) {
			httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "Moving a wait needs the orchestrator token.")
			return
		}
		rest := strings.TrimPrefix(p, "/v1/orchestrator/waits/")
		id, action, _ := strings.Cut(rest, "/")
		id = httptransport.DecodeSegment(id)
		switch action {
		case "release":
			var body contract.WaitReleaseRequest
			if !daemonports.DecodeClosed(w, r, &body, "owner_session_id", "commit", "note") {
				return
			}
			n, err := s.broker().Coordination.ReleaseWait(ctx, id, strings.TrimSpace(body.OwnerSessionID), body.Commit, body.Note)
			if err != nil {
				daemonports.WriteBrokerError(w, err)
				return
			}
			httptransport.WriteJSON(w, contract.WaitReleaseResult{OK: true, ID: id, Released: int64(n)})
		case "cancel":
			var body contract.WaitCancelRequest
			if !daemonports.DecodeClosed(w, r, &body, "waiter_session_id") {
				return
			}
			if err := s.broker().Coordination.CancelWait(ctx, id, strings.TrimSpace(body.WaiterSessionID)); err != nil {
				daemonports.WriteBrokerError(w, err)
				return
			}
			httptransport.WriteJSON(w, contract.WaitCancelResult{OK: true, ID: id})
		default:
			httptransport.WriteNoSuchRoute(w, r)
		}
	default:
		httptransport.WriteNoSuchRoute(w, r)
	}
}

func wireWait(row ledger.WaitRow) contract.Wait {
	out := contract.Wait{
		ID: row.ID, Repository: row.Repository, Paths: append([]string{}, row.Paths...),
		OwnerSessionID: row.Owner, ReleaseCondition: row.ReleaseCondition, CreatedAt: row.CreatedAt.Unix(),
		Waiters: []contract.WaitWaiter{},
	}
	for _, x := range row.Waiters {
		if !x.Open() {
			continue
		}
		ww := contract.WaitWaiter{SessionID: x.Waiter, Reason: x.Reason, CreatedAt: x.CreatedAt.Unix()}
		if !x.RequestDeliveredAt.IsZero() {
			ww.RequestDeliveredAt = x.RequestDeliveredAt.Unix()
		}
		if !x.ReleaseDeliveredAt.IsZero() {
			ww.ReleaseDeliveredAt = x.ReleaseDeliveredAt.Unix()
		}
		out.Waiters = append(out.Waiters, ww)
	}
	return out
}

// --- the completion ledger's manual path --------------------------------------

func (s *Service) completionsRoute(w http.ResponseWriter, r *http.Request) {
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "The completion ledger needs the orchestrator token.")
		return
	}
	p := strings.TrimSuffix(httptransport.RoutePath(r), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	switch {
	case p == "/v1/orchestrator/completions" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		pending := true
		switch r.URL.Query().Get("pending") {
		case "", "true", "1":
		case "false", "0":
			pending = false
		default:
			httptransport.WriteBrokerRefusal(w, model.Refusal{Status: http.StatusBadRequest, Code: "bad_request",
				Message: "pending is true, false, 1 or 0."})
			return
		}
		rows, err := s.broker().Ledger.Completions(ctx, !pending)
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		out := contract.CompletionList{Completions: make([]contract.CompletionRow, 0, len(rows)), PendingOnly: pending,
			At: time.Now().Unix()}
		for _, c := range rows {
			row := contract.CompletionRow{TaskID: c.Record.ID, TaskState: string(c.Record.State), Title: c.Record.Title,
				Delivery: wireNotice(c.Notice)}
			if c.Record.Root != nil {
				row.RootSessionID = c.Record.Root.SessionID
			}
			out.Completions = append(out.Completions, row)
		}
		httptransport.WriteJSON(w, out)
	case p == "/v1/orchestrator/completions/reconcile" && r.Method == http.MethodPost:
		var body contract.CompletionReconcileRequest
		if !daemonports.DecodeClosed(w, r, &body, "task_id", "include_dead_letter") {
			return
		}
		rearmed, limited, err := s.broker().Beat.Rearm(ctx, strings.TrimSpace(body.TaskID), body.IncludeDeadLetter)
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		httptransport.WriteJSON(w, contract.CompletionReconcileResult{OK: true, Rearmed: rearmed, Limited: limited, BatchLimit: 25})
	default:
		httptransport.WriteNoSuchRoute(w, r)
	}
}

// wireNotice is one envelope on the wire.
func wireNotice(n model.Notice) contract.BrokerNotice {
	stamp := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.Unix()
	}
	out := contract.BrokerNotice{
		NoticeID: n.ID, State: contract.BrokerNoticeState(n.State), Attempts: int64(n.Attempts),
		CreatedAt: stamp(n.CreatedAt), LastAttemptAt: stamp(n.LastAttemptAt), NextRetryAt: stamp(n.NextRetryAt),
		TransportDeliveredAt: stamp(n.DeliveredAt), ObservedAt: stamp(n.ObservedAt),
		AcknowledgedAt: stamp(n.AcknowledgedAt), DeadLetterAt: stamp(n.DeadLetterAt), Recipient: n.Recipient,
	}
	if e := n.LastError; e != nil {
		out.LastError = &contract.BrokerNoticeError{Code: e.Code, Message: e.Message, At: stamp(e.At)}
	}
	return out
}

// --- detached automation ------------------------------------------------------

// brokerDetached is POST /v1/orchestrator/detached-tasks: the one route that
// accepts `root.session_id: null` with `root.poll_only: true`. Unattended
// automation only: nobody is told when it finishes; whoever started it polls
// GET /v1/orchestrator/tasks/<id> and reads result.json.
func (s *Service) brokerDetached(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Detached tasks are dispatched with POST.")
		return
	}
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "Dispatching needs the orchestrator token.")
		return
	}
	var body struct {
		TaskID     string           `json:"task_id"`
		Secret     string           `json:"secret"`
		Generation *json.RawMessage `json:"inventory_generation"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.TaskID == "" || body.Secret == "" {
		httptransport.WriteAuthRefusal(w, http.StatusBadRequest, "bad_request", "task_id and secret are required.")
		return
	}
	req := dispatchsvc.DispatchRequest{TaskID: body.TaskID, Secret: body.Secret, Detached: true}
	if body.Generation != nil {
		var generation string
		if json.Unmarshal(*body.Generation, &generation) == nil {
			req.Generation = generation
			req.Offered = true
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Minute)
	defer cancel()
	out, err := s.broker().Dispatch.Dispatch(ctx, req)
	if err != nil {
		daemonports.WriteBrokerError(w, err)
		return
	}
	httptransport.WriteJSON(w, contract.BrokerDispatchResult{
		OK: true, Task: s.TaskRow(ctx, out.Record), Replayed: out.Replayed, Warnings: daemonports.BrokerWarnings(out.Warnings),
	})
}
