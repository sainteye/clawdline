package sessionfeatures

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/sessionstore"

	"github.com/sainteye/clawdline/internal/app/orchestrator/beatsvc"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/daemon/daemonports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	httptransport "github.com/sainteye/clawdline/internal/transport/http"
)

// Pause commands use the machine token; the read is available to the paired
// console so a person can distinguish delivery from a receiver's safe point.
func (s *Service) sessionPausesRoute(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimSuffix(httptransport.RoutePath(r), "/")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if p == "/v1/orchestrator/pauses" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		rows, err := sessionstore.New(s.runtime.Store.DB()).Pauses(ctx)
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		out := make([]beatsvc.PauseView, 0, len(rows))
		for _, row := range rows {
			view := beatsvc.WirePause(row)
			if effects, err := s.runtime.Store.Tasks.Outbox.Effects(ctx, brokerstate.EffectPauseDelivery, row.ID); err == nil {
				for i := len(effects) - 1; i >= 0; i-- {
					effect := effects[i]
					if effect.State == ledger.EffectUnknown {
						if !row.WakeRequestedAt.IsZero() && row.WakeDeliveredAt.IsZero() {
							view.WakeError = "delivery_outcome_unknown"
						} else if row.DeliveredAt.IsZero() {
							view.DeliveryError = "delivery_outcome_unknown"
						}
						break
					}
					if effect.State == ledger.EffectDone {
						break
					}
				}
			} else if row.DeliveredAt.IsZero() {
				view.DeliveryError = "delivery_receipt_unreadable"
			}
			out = append(out, view)
		}
		httptransport.WriteJSON(w, map[string]any{"at": time.Now().Unix(), "source": "broker", "pauses": out})
		return
	}
	if r.Method != http.MethodPost {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	if !httptransport.MachineAuthed(r) {
		httptransport.WriteAuthRefusal(w, http.StatusForbidden, "forbidden", "Session pause commands need the orchestrator token.")
		return
	}
	if p == "/v1/orchestrator/pauses" {
		var body struct {
			RequestID     string `json:"request_id"`
			Requester     string `json:"requester_session_id"`
			Target        string `json:"target_session_id"`
			Reason        string `json:"reason"`
			WakeCondition string `json:"wake_condition"`
		}
		if !daemonports.DecodeClosed(w, r, &body, "request_id", "requester_session_id", "target_session_id", "reason", "wake_condition") {
			return
		}
		if _, err := s.runtime.Broker.Sessions.LiveRootSession(ctx, body.Requester); err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		row, err := s.runtime.Broker.Beat.RequestPause(ctx, beatsvc.PauseRequest{ID: body.RequestID, Requester: body.Requester,
			Target: body.Target, Reason: body.Reason, WakeCondition: body.WakeCondition})
		if err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		httptransport.WriteJSON(w, beatsvc.WirePause(row))
		return
	}
	rest := strings.TrimPrefix(p, "/v1/orchestrator/pauses/")
	id, action, ok := strings.Cut(rest, "/")
	if !ok || id == "" {
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	id = httptransport.DecodeSegment(id)
	var body struct {
		Session string `json:"session_id"`
	}
	if !daemonports.DecodeClosed(w, r, &body, "session_id") {
		return
	}
	var err error
	var row ledger.PauseRow
	switch action {
	case "observed", "safe", "resumed":
		if _, err = s.runtime.Broker.Sessions.LiveRootSession(ctx, body.Session); err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		row, err = s.runtime.Broker.Beat.PauseReceipt(ctx, id, body.Session, action)
	case "wake", "retry":
		if _, err := s.runtime.Broker.Sessions.LiveRootSession(ctx, body.Session); err != nil {
			daemonports.WriteBrokerError(w, err)
			return
		}
		pause, readErr := sessionstore.New(s.runtime.Store.DB()).Pause(ctx, id)
		if readErr != nil {
			if errors.Is(readErr, sql.ErrNoRows) {
				httptransport.WriteBrokerRefusal(w, model.Refusal{Status: http.StatusNotFound, Code: "pause_not_found", Message: "No current pause has that id."})
			} else {
				daemonports.WriteBrokerError(w, readErr)
			}
			return
		}
		if pause.Requester != body.Session && !(s.runtime.BoundCoordinator != nil && s.runtime.BoundCoordinator(ctx, body.Session)) {
			httptransport.WriteBrokerRefusal(w, model.Refusal{Status: http.StatusForbidden, Code: "not_pause_requester", Message: "Only the requesting Session or the registered online Clawdfather may wake or retry this request."})
			return
		}
		if action == "wake" {
			row, err = s.runtime.Broker.Beat.WakePause(ctx, id, body.Session)
		} else {
			row, err = s.runtime.Broker.Beat.RetryPauseDelivery(ctx, id)
		}
	default:
		httptransport.WriteNoSuchRoute(w, r)
		return
	}
	if err != nil {
		daemonports.WriteBrokerError(w, err)
		return
	}
	// The app methods return store.PauseRow; keep its wire representation in one place.
	httptransport.WriteJSON(w, beatsvc.WirePause(row))
}
