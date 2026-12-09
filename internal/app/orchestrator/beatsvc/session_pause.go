package beatsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/lane"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// A pause is a request to stop at a safe turn boundary. Only the addressed
// Session can acknowledge observing it and reaching that boundary. A typed
// command alone never makes a Session paused.
type PauseRequest struct {
	ID, Requester, Target, Reason, WakeCondition string
}

type pauseEffect struct {
	ID, Target, Kind string
}

func PauseWire(p ledger.PauseRow, kind string) string {
	text := "Pause request " + p.ID + " from Session " + p.Requester + ": " + p.Reason + ". Finish any important command, then run `clawdline coordination observed " + p.ID + "` and `clawdline coordination safe " + p.ID + "`; end this model turn. Wake condition: " + p.WakeCondition + ". Do not run resource work until the lease is granted or the named wait is released."
	if kind == "wake" {
		text = "Resume request " + p.ID + ": the wake condition is ready. Run `clawdline coordination resumed " + p.ID + "`, then acquire the required lease or confirm the wait is released before work."
	}
	encoded, _ := json.Marshal(map[string]any{"protocol": "clawdline.coordination", "version": 1,
		"kind": kind, "request_id": p.ID, "body": text,
		"requester_session_id": p.Requester, "reason": p.Reason, "wake_condition": p.WakeCondition})
	return "<clawdline-notice>" + string(encoded) + "</clawdline-notice>"
}

func PauseDelivery(p ledger.PauseRow, kind string) ledger.Effect {
	body, _ := json.Marshal(pauseEffect{ID: p.ID, Target: p.Target, Kind: kind})
	return ledger.Effect{Kind: brokerstate.EffectPauseDelivery, Subject: p.ID, Payload: body}
}

func (b *Service) RequestPause(ctx context.Context, req PauseRequest) (ledger.PauseRow, error) {
	if !brokerstate.IsLowercaseUUID(req.ID) || !brokerstate.IsLowercaseUUID(req.Requester) || !brokerstate.IsLowercaseUUID(req.Target) ||
		req.Requester == req.Target || strings.TrimSpace(req.Reason) == "" || len(req.Reason) > brokerstate.LeaseReasonLabel ||
		strings.TrimSpace(req.WakeCondition) == "" || len(req.WakeCondition) > brokerstate.LeaseReasonLabel {
		return ledger.PauseRow{}, model.Refuse(http.StatusBadRequest, "bad_pause", "Name one request id, requester and target conversation id, reason and wake condition.")
	}
	now := b.tasks.Now()
	row, ids, err := b.tasks.Store.SessionPauses.DecidePause(ctx, req.Target, func(old *ledger.PauseRow) (*ledger.PauseRow, []ledger.Effect, error) {
		if old != nil {
			if old.ID == req.ID {
				if old.Requester != req.Requester || old.Reason != req.Reason || old.WakeCondition != req.WakeCondition {
					return nil, nil, model.Refuse(http.StatusConflict, "pause_request_conflict", "That request id already names different pause details.")
				}
				return nil, nil, nil
			}
			if old.ResumedAt.IsZero() {
				return nil, nil, model.Refuse(http.StatusConflict, "session_pause_active", "That Session already has a pause request; inspect it before requesting another.")
			}
		}
		p := ledger.PauseRow{Target: req.Target, ID: req.ID, Requester: req.Requester,
			Reason: req.Reason, WakeCondition: req.WakeCondition, AcceptedAt: now}
		return &p, []ledger.Effect{PauseDelivery(p, "pause")}, nil
	})
	if err != nil {
		return ledger.PauseRow{}, brokerstate.LeaseStoreError(err)
	}
	for _, res := range b.runtime.RunRecorded(ctx, ids) {
		if res.State != ledger.EffectDone {
			break
		}
	}
	return b.tasks.Store.SessionPauses.Pause(ctx, row.ID)
}

func (b *Service) PauseReceipt(ctx context.Context, id, target, stage string) (ledger.PauseRow, error) {
	if !brokerstate.IsLowercaseUUID(id) || !brokerstate.IsLowercaseUUID(target) {
		return ledger.PauseRow{}, model.Refuse(http.StatusBadRequest, "bad_pause", "A pause receipt names its request and receiver conversation ids.")
	}
	row, _, err := b.tasks.Store.SessionPauses.DecidePause(ctx, target, func(old *ledger.PauseRow) (*ledger.PauseRow, []ledger.Effect, error) {
		if old == nil || old.ID != id {
			return nil, nil, model.Refuse(http.StatusNotFound, "pause_not_found", "No current pause has that id for this Session.")
		}
		p := *old
		switch stage {
		case "observed":
			if p.DeliveredAt.IsZero() {
				return nil, nil, model.Refuse(http.StatusConflict, "pause_not_delivered", "The pause request has not been delivered.")
			}
			if !p.ObservedAt.IsZero() {
				return nil, nil, nil
			}
			p.ObservedAt = b.tasks.Now()
		case "safe":
			if p.ObservedAt.IsZero() {
				return nil, nil, model.Refuse(http.StatusConflict, "pause_not_observed", "A safe point follows the receiver's observation receipt.")
			}
			if !p.SafeAt.IsZero() {
				return nil, nil, nil
			}
			p.SafeAt = b.tasks.Now()
		case "resumed":
			if p.WakeDeliveredAt.IsZero() {
				return nil, nil, model.Refuse(http.StatusConflict, "wake_not_delivered", "The wake request has not been delivered.")
			}
			if !p.ResumedAt.IsZero() {
				return nil, nil, nil
			}
			p.ResumedAt = b.tasks.Now()
		default:
			return nil, nil, model.Refuse(http.StatusBadRequest, "bad_pause_stage", "Use observed, safe or resumed.")
		}
		return &p, nil, nil
	})
	if err != nil {
		return ledger.PauseRow{}, brokerstate.LeaseStoreError(err)
	}
	return row, nil
}

func (b *Service) WakePause(ctx context.Context, id, requester string) (ledger.PauseRow, error) {
	if !brokerstate.IsLowercaseUUID(id) || !brokerstate.IsLowercaseUUID(requester) {
		return ledger.PauseRow{}, model.Refuse(http.StatusBadRequest, "bad_pause", "A wake names its request and requester conversation ids.")
	}
	old, err := b.tasks.Store.SessionPauses.Pause(ctx, id)
	if err != nil {
		return ledger.PauseRow{}, model.Refuse(http.StatusNotFound, "pause_not_found", "No current pause has that id.")
	}
	if !old.WakeRequestedAt.IsZero() || !old.ResumedAt.IsZero() {
		return old, nil
	}
	if err := b.wakeReady(ctx, old); err != nil {
		return ledger.PauseRow{}, err
	}
	row, ids, err := b.tasks.Store.SessionPauses.DecidePause(ctx, old.Target, func(current *ledger.PauseRow) (*ledger.PauseRow, []ledger.Effect, error) {
		if current == nil || current.ID != id {
			return nil, nil, model.Refuse(http.StatusConflict, "pause_changed", "The pause changed before the wake request.")
		}
		// HTTP verifies the live requester or current Clawdfather. A new
		// binding may wake a request left by its offline predecessor.
		if current.SafeAt.IsZero() {
			return nil, nil, model.Refuse(http.StatusConflict, "not_at_safe_point", "The Session has not acknowledged a safe point.")
		}
		if !current.ResumedAt.IsZero() || !current.WakeRequestedAt.IsZero() {
			return nil, nil, nil
		}
		p := *current
		p.WakeRequestedAt = b.tasks.Now()
		return &p, []ledger.Effect{PauseDelivery(p, "wake")}, nil
	})
	if err != nil {
		return ledger.PauseRow{}, brokerstate.LeaseStoreError(err)
	}
	b.runtime.RunRecorded(ctx, ids)
	return b.tasks.Store.SessionPauses.Pause(ctx, row.ID)
}

// wakeReady checks a typed wait or lease condition before sending a wake.
// Availability is only a hint: the receiver still acquires the lease before
// doing work, since another asker can race this read.
func (b *Service) wakeReady(ctx context.Context, p ledger.PauseRow) error {
	condition := strings.TrimSpace(p.WakeCondition)
	if strings.HasPrefix(condition, "wait:") {
		id := strings.TrimSpace(strings.TrimPrefix(condition, "wait:"))
		if !brokerstate.IsLowercaseUUID(id) {
			return model.Refuse(http.StatusBadRequest, "bad_wake_condition", "A wait condition is wait:<wait id>.")
		}
		w, err := b.tasks.Store.Coord.WaitByID(ctx, id)
		if err != nil {
			return model.Refuse(http.StatusConflict, "wait_unconfirmed", "The named wait cannot be confirmed released.")
		}
		for _, waiter := range w.Waiters {
			if waiter.Waiter == p.Target {
				if !waiter.ReleaseDeliveredAt.IsZero() {
					return nil
				}
				return model.Refuse(http.StatusConflict, "wait_not_released", "The wait's release has not reached this Session.")
			}
		}
		return model.Refuse(http.StatusConflict, "wait_unconfirmed", "This Session is not a waiter on the named wait.")
	}
	if strings.HasPrefix(condition, "lease:") {
		resource := strings.TrimPrefix(condition, "lease:")
		key := brokerstate.CompileKey
		if strings.HasPrefix(resource, brokerstate.ResourceLanding+":") {
			key = strings.TrimPrefix(resource, brokerstate.ResourceLanding+":")
			resource = brokerstate.ResourceLanding
		}
		if resource != brokerstate.ResourceCompile && resource != brokerstate.ResourceLanding && resource != brokerstate.ResourceRestart ||
			resource == brokerstate.ResourceLanding && !strings.HasPrefix(key, "/") {
			return model.Refuse(http.StatusBadRequest, "bad_wake_condition", "A lease condition names heavy_compile, landing:<absolute-checkout> or daemon_restart.")
		}
		views, err := b.coordination.Leases(ctx)
		if err != nil {
			return err
		}
		for _, v := range views {
			if v.Holder != nil && v.Holder.Session != p.Target &&
				(resource == brokerstate.ResourceRestart && (v.Resource == brokerstate.ResourceCompile || v.Resource == brokerstate.ResourceLanding) ||
					resource != brokerstate.ResourceRestart && v.Resource == brokerstate.ResourceRestart) {
				return model.Refuse(http.StatusConflict, "conflicting_resource_held", "A conflicting exclusive operation is still running.")
			}
			if v.Resource != resource || v.Key != key {
				continue
			}
			if v.Holder != nil && v.Holder.Session != p.Target {
				return model.Refuse(http.StatusConflict, "lease_held", "Another Session still holds the required lease.")
			}
			for _, q := range v.Queue {
				if q.Proving {
					if q.Session != p.Target {
						return model.Refuse(http.StatusConflict, "lease_queued_ahead", "Another Session is ahead in the lease queue.")
					}
					break
				}
			}
		}
	}
	return nil
}

func (b *Service) RetryPauseDelivery(ctx context.Context, id string) (ledger.PauseRow, error) {
	old, err := b.tasks.Store.SessionPauses.Pause(ctx, id)
	if err != nil {
		return ledger.PauseRow{}, model.Refuse(http.StatusNotFound, "pause_not_found", "No current pause has that id.")
	}
	row, ids, err := b.tasks.Store.SessionPauses.DecidePause(ctx, old.Target, func(current *ledger.PauseRow) (*ledger.PauseRow, []ledger.Effect, error) {
		if current == nil || current.ID != id {
			return nil, nil, model.Refuse(http.StatusConflict, "pause_changed", "The pause changed before retry.")
		}
		p := *current
		kind := "pause"
		if !p.WakeRequestedAt.IsZero() {
			kind = "wake"
			if !p.WakeDeliveredAt.IsZero() {
				return nil, nil, nil
			}
			p.WakeError = ""
		} else {
			if !p.DeliveredAt.IsZero() {
				return nil, nil, nil
			}
			p.DeliveryError = ""
		}
		return &p, []ledger.Effect{PauseDelivery(p, kind)}, nil
	})
	if err != nil {
		return ledger.PauseRow{}, brokerstate.LeaseStoreError(err)
	}
	b.runtime.RunRecorded(ctx, ids)
	return b.tasks.Store.SessionPauses.Pause(ctx, row.ID)
}

func (b *Service) RunPauseDelivery(ctx context.Context, e ledger.Effect) outboxsvc.Result {
	var d pauseEffect
	if json.Unmarshal(e.Payload, &d) != nil {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "bad_pause_effect"}
	}
	p, err := b.tasks.Store.SessionPauses.Pause(ctx, d.ID)
	if err != nil || p.Target != d.Target {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "pause_not_found"}
	}
	if d.Kind == "pause" && !p.DeliveredAt.IsZero() || d.Kind == "wake" && !p.WakeDeliveredAt.IsZero() {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "already_delivered", Stage: outboxsvc.StageDelivered}
	}
	outcome := ""
	target, err := b.host.TerminalFor(ctx, p.Target, "")
	if err != nil {
		outcome = "session_unreachable"
	} else if b.host.IsChoosing(ctx, target.ID) {
		outcome = "session_menu_open"
	} else if err = b.host.TypeLine(ctx, target.ID, PauseWire(p, d.Kind)); err != nil {
		var busy lane.Busy
		if errors.As(err, &busy) {
			outcome = "session_busy"
		} else {
			outcome = "delivery_failed: " + err.Error()
		}
	}
	if outcome != "" {
		_, _, _ = b.tasks.Store.SessionPauses.DecidePause(ctx, p.Target, func(old *ledger.PauseRow) (*ledger.PauseRow, []ledger.Effect, error) {
			if old == nil || old.ID != p.ID {
				return nil, nil, nil
			}
			next := *old
			if d.Kind == "wake" {
				next.WakeError = outcome
			} else {
				next.DeliveryError = outcome
			}
			return &next, nil, nil
		})
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: outcome}
	}
	_, _, err = b.tasks.Store.SessionPauses.DecidePause(ctx, p.Target, func(old *ledger.PauseRow) (*ledger.PauseRow, []ledger.Effect, error) {
		if old == nil || old.ID != p.ID {
			return nil, nil, nil
		}
		next := *old
		if d.Kind == "wake" {
			next.WakeDeliveredAt = b.tasks.Now()
			next.WakeError = ""
		} else {
			next.DeliveredAt = b.tasks.Now()
			next.DeliveryError = ""
		}
		return &next, nil, nil
	})
	if err != nil {
		return outboxsvc.Result{State: ledger.EffectUnknown, Outcome: "typed_but_receipt_unavailable"}
	}
	return outboxsvc.Result{State: ledger.EffectDone, Outcome: "typed", Stage: outboxsvc.StageDelivered}
}

func PauseState(p ledger.PauseRow) string {
	switch {
	case !p.ResumedAt.IsZero():
		return "resumed"
	case !p.WakeRequestedAt.IsZero():
		return "resuming"
	case !p.SafeAt.IsZero():
		return "safe_point"
	case !p.ObservedAt.IsZero():
		return "observed"
	case !p.DeliveredAt.IsZero():
		return "delivered"
	default:
		return "accepted"
	}
}

type PauseView struct {
	ID              string `json:"id"`
	Target          string `json:"target_session_id"`
	Requester       string `json:"requester_session_id"`
	Reason          string `json:"reason"`
	WakeCondition   string `json:"wake_condition"`
	State           string `json:"state"`
	AcceptedAt      int64  `json:"accepted_at"`
	DeliveredAt     int64  `json:"delivered_at,omitempty"`
	ObservedAt      int64  `json:"observed_at,omitempty"`
	SafeAt          int64  `json:"safe_at,omitempty"`
	WakeRequestedAt int64  `json:"wake_requested_at,omitempty"`
	WakeDeliveredAt int64  `json:"wake_delivered_at,omitempty"`
	ResumedAt       int64  `json:"resumed_at,omitempty"`
	DeliveryError   string `json:"delivery_error,omitempty"`
	WakeError       string `json:"wake_error,omitempty"`
}

func WirePause(p ledger.PauseRow) PauseView {
	toUnix := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.Unix()
	}
	return PauseView{ID: p.ID, Target: p.Target, Requester: p.Requester,
		Reason: p.Reason, WakeCondition: p.WakeCondition, State: PauseState(p),
		AcceptedAt: toUnix(p.AcceptedAt), DeliveredAt: toUnix(p.DeliveredAt),
		ObservedAt: toUnix(p.ObservedAt), SafeAt: toUnix(p.SafeAt),
		WakeRequestedAt: toUnix(p.WakeRequestedAt), WakeDeliveredAt: toUnix(p.WakeDeliveredAt),
		ResumedAt: toUnix(p.ResumedAt), DeliveryError: p.DeliveryError, WakeError: p.WakeError}
}
