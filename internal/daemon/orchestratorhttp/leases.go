package orchestratorhttp

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/dispatchsvc"
	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// leasesRoute is the compile slot and the landing leases (D06 ②, D20).
//
//	GET  /v1/orchestrator/leases            every lease with a holder or a waiter
//	POST /v1/orchestrator/leases            ask, or ask again (idempotent on request_id)
//	POST /v1/orchestrator/leases/renew      the holder proving it is alive
//	POST /v1/orchestrator/leases/release    the holder giving it back
//	POST /v1/orchestrator/leases/cancel     a waiter leaving the line
func (s *Service) leasesRoute(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimSuffix(httptransport.RoutePath(r), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if p != "/v1/orchestrator/leases" {
			httptransport.WriteNoSuchRoute(w, r)
			return
		}
		views, err := s.broker().Coordination.Leases(ctx)
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		out := contract.LeaseList{Leases: make([]contract.LeaseRecord, 0, len(views)), At: time.Now().Unix()}
		for _, v := range views {
			out.Leases = append(out.Leases, wireLease(v))
		}
		httptransport.WriteJSON(w, out)
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteRefusal(w, http.StatusMethodNotAllowed, "method_not_allowed", "Leases are asked for with POST.")
		return
	}
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "A lease needs the orchestrator token.")
		return
	}
	var answer dispatchsvc.LeaseAnswer
	var err error
	switch p {
	case "/v1/orchestrator/leases":
		var body contract.LeaseRequest
		if !daemonports.DecodeClosed(w, r, &body, "request_id", "resource", "checkout", "holder", "reason", "session_id", "callback_task_id",
			"pid", "process_start", "phase") {
			return
		}
		req := brokerstate.LeaseRequest{
			Resource: string(body.Resource), Checkout: body.Checkout, RequestID: strings.TrimSpace(body.RequestID),
			Holder: body.Holder, Reason: body.Reason, Session: strings.TrimSpace(body.SessionID), CallbackTaskID: strings.TrimSpace(body.CallbackTaskID),
			PID: int(body.PID), Phase: body.Phase,
		}
		if body.ProcessStart > 0 {
			req.ProcessStart = time.Unix(body.ProcessStart, 0)
		}
		answer, err = s.broker().Coordination.Acquire(ctx, req)
	case "/v1/orchestrator/leases/renew", "/v1/orchestrator/leases/release", "/v1/orchestrator/leases/cancel":
		var body contract.LeaseOwnerRequest
		if !daemonports.DecodeClosed(w, r, &body, "request_id", "resource", "checkout", "phase") {
			return
		}
		o := dispatchsvc.LeaseOwner{Resource: string(body.Resource), Checkout: body.Checkout,
			RequestID: strings.TrimSpace(body.RequestID), Phase: body.Phase}
		switch p {
		case "/v1/orchestrator/leases/renew":
			answer, err = s.broker().Coordination.Renew(ctx, o)
		case "/v1/orchestrator/leases/release":
			answer, err = s.broker().Coordination.Release(ctx, o)
		default:
			answer, err = s.broker().Coordination.Cancel(ctx, o)
		}
	default:
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	if err != nil {
		daemonports.WriteBrokerError(w, err)
		return
	}
	out := contract.LeaseReply{OK: true, State: answer.State, LeaseID: answer.LeaseID, Lease: wireLease(answer.View)}
	if answer.State == "queued" {
		out.Position = int64(answer.Position)
		out.HoldReason = answer.HoldReason
		out.RetryAfterSeconds = int64(answer.RetryAfter)
	}
	httptransport.WriteJSON(w, out)
}

func wireLease(v brokerstate.LeaseView) contract.LeaseRecord {
	out := contract.LeaseRecord{Resource: contract.LeaseResource(v.Resource), Key: v.Key, Queue: []contract.LeaseWaiter{}}
	if h := v.Holder; h != nil {
		out.Holder = &contract.LeaseHolder{
			LeaseID: h.LeaseID, RequestID: h.RequestID, Holder: h.Holder, Reason: h.Reason, SessionID: h.Session, CallbackTaskID: h.CallbackTaskID,
			PID: int64(h.PID), AcquiredAt: h.AcquiredAt.Unix(), RenewedAt: h.RenewedAt.Unix(), Phase: h.Phase,
			HeldSeconds: int64(h.HeldSeconds), RenewalAgeSeconds: int64(h.RenewalAge),
			Liveness: contract.LeaseLiveness(h.Liveness), LivenessReason: h.LivenessWhy,
		}
	}
	for _, q := range v.Queue {
		out.Queue = append(out.Queue, contract.LeaseWaiter{
			RequestID: q.RequestID, Holder: q.Holder, Reason: q.Reason, SessionID: q.Session, PID: int64(q.PID),
			Position: int64(q.Position), RequestedAt: q.RequestedAt.Unix(), WaitedSeconds: int64(q.Waited),
			Proving: q.Proving,
		})
		if q.Proving {
			out.QueueDepth++
		}
	}
	return out
}
