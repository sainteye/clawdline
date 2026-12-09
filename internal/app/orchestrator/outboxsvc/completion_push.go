package outboxsvc

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/session"
	"github.com/sainteye/clawdline/internal/productcopy"
)

const (
	EffectSessionDeliveryPush = "session.delivery.push"
	EffectFanoutCompletedPush = "task.batch.completed.push"
)

type CompletionPush struct {
	Conversation string    `json:"conversation,omitempty"`
	After        time.Time `json:"after,omitempty"`
	Terminal     string    `json:"terminal"`
	Language     string    `json:"language"`
	Tag          string    `json:"tag"`
	Summary      string    `json:"summary,omitempty"`
	Count        int       `json:"count,omitempty"`
	Failed       int       `json:"failed,omitempty"`
	Titles       string    `json:"titles,omitempty"`
}

// TerminalReading is the evidence available to an effect on one recovery pass.
type TerminalReading struct {
	Sessions       map[string]session.Session
	SourceComplete func(string) bool
	At             time.Time
}

// SettleDeliveryPush leaves an unattempted push pending for as long as the
// final answer takes. Time alone, missing sessions and retained idle rows are
// never evidence that the reporting turn finished. An unknown attempted push
// still follows ordinary recovery and is never sent again.
func (s *Service[R]) SettleDeliveryPush(ctx context.Context, store EffectStore, hooks EffectHooks, e ledger.Effect, rd TerminalReading) int {
	ready, skip, malformed := deliveryPushReady(e, rd)
	if malformed {
		return s.Settle(ctx, store, hooks, e, "")
	}
	if !ready {
		return 0
	}
	if skip == "" {
		if _, err := s.Run(ctx, store, hooks, e.ID); err != nil {
			return 0
		}
		return 1
	}
	if !s.Hold(e.ID) {
		return 0
	}
	defer s.Release(e.ID)
	if store.Outbox == nil {
		return 0
	}
	started, err := store.Outbox.StartEffect(ctx, e.ID)
	if err != nil {
		return 0
	}
	if err := s.Finish(ctx, store, hooks, started, Result{State: ledger.EffectDone, Outcome: skip}); err != nil {
		log.Printf("orchestrator: delivery push %d could not be skipped: %v", e.ID, err)
		return 0
	}
	return 1
}

func deliveryPushReady(e ledger.Effect, rd TerminalReading) (ready bool, skip string, malformed bool) {
	var p CompletionPush
	if err := json.Unmarshal(e.Payload, &p); err != nil || p.Terminal == "" || p.Tag == "" {
		return true, "", true // The normal handler records malformed payloads.
	}
	if p.Conversation == "" || p.After.IsZero() {
		// Pre-upgrade intents cannot prove which conversation owed the push.
		skip = "session_binding_missing"
	} else if s, ok := rd.Sessions[p.Terminal]; ok {
		if s.Observation.Freshness != session.FreshnessCurrent || !s.Observation.ObservedAt.After(p.After) {
			return false, "", false
		}
		if s.ConversationID == "" {
			return false, "", false
		}
		if s.ConversationID != p.Conversation {
			skip = "session_rebound"
		} else {
			if s.State != session.StateIdle || s.Menu != nil {
				return false, "", false
			}
			switch s.Evidence {
			case session.EvidenceRegistry, session.EvidenceScreen, session.EvidenceStructured, session.EvidenceTranscript:
			default:
				return false, "", false
			}
		}
	} else {
		if !rd.At.After(p.After) || !rd.SourceComplete(session.SourceForID(p.Terminal)) {
			return false, "", false
		}
		skip = "session_gone"
	}
	return true, skip, false
}

func (s *Service[R]) RunCompletionPush(ctx context.Context, e ledger.Effect) Result {
	var p CompletionPush
	if err := json.Unmarshal(e.Payload, &p); err != nil || p.Terminal == "" || p.Tag == "" {
		return Result{State: ledger.EffectFailed, Outcome: "the effect carries no completion"}
	}
	key := "push_on_delivery"
	if e.Kind == EffectFanoutCompletedPush {
		key = "push_on_fanout"
	}
	if !s.PushEnabled(key, true) {
		return Result{State: ledger.EffectDone, Outcome: "disabled_by_user"}
	}
	if !s.CanPush() {
		return Result{State: ledger.EffectFailed, Outcome: "this daemon cannot push"}
	}
	values := map[string]string{"count": strconv.Itoa(p.Count), "failed": strconv.Itoa(p.Failed)}
	title, body := productcopy.Format(p.Language, "delivery.title", nil), productcopy.Format(p.Language, "delivery.body", nil)
	if e.Kind == EffectFanoutCompletedPush {
		title, body = productcopy.Format(p.Language, "fanout.title", nil), productcopy.Format(p.Language, "fanout.body", values)
	}
	if s.PushEnabled("smart_notifications", false) {
		if e.Kind == EffectSessionDeliveryPush && p.Summary != "" {
			body = p.Summary
		} else if e.Kind == EffectFanoutCompletedPush && p.Titles != "" {
			body += " " + p.Titles
		}
	}
	sent, failed, err := s.SendPush(ctx, title, body, p.Terminal, p.Tag, PushDestination{})
	result, _ := json.Marshal(map[string]any{"effect": e.ID, "terminal": p.Terminal, "sent": sent, "failed": failed})
	events := []ledger.Event{{Kind: strings.TrimSuffix(e.Kind, ".push") + ".pushed", Subject: e.Subject, Payload: result}}
	switch {
	case err != nil:
		return Result{State: ledger.EffectFailed, Outcome: err.Error(), Events: events}
	case sent == 0 && failed == 0:
		return Result{State: ledger.EffectDone, Outcome: "not_subscribed", Events: events}
	case sent == 0:
		return Result{State: ledger.EffectFailed, Outcome: "no push service accepted it", Events: events}
	default:
		return Result{State: ledger.EffectDone, Outcome: "pushed", Events: events}
	}
}

// BatchTask is the delivery evidence used to emit a single fan-out push.
type BatchTask struct {
	ID, BatchID, RootTerminalID, Title string
	State                              model.State
}

// BatchFinishedEffects reports completion after every task in the fan-out settles.
func BatchFinishedEffects(tx interface {
	BrokerBatchRows(string) ([]ledger.BrokerRow, error)
}, finished BatchTask, language func() string, decode func(json.RawMessage) (BatchTask, error)) ([]ledger.Effect, error) {
	if finished.BatchID == "" || finished.RootTerminalID == "" {
		return nil, nil
	}
	rows, err := tx.BrokerBatchRows(finished.BatchID)
	if err != nil {
		return nil, err
	}
	count, failed := 0, 0
	var titles []string
	for _, row := range rows {
		r, err := decode(row.Record)
		if err != nil {
			return nil, err
		}
		if r.BatchID != finished.BatchID || r.RootTerminalID != finished.RootTerminalID {
			continue
		}
		if r.ID == finished.ID {
			r = finished
		}
		if !r.State.Terminal() {
			return nil, nil
		}
		count++
		if r.State != model.StateSuccess {
			failed++
		}
		if len(titles) < 2 && r.Title != "" {
			titles = append(titles, r.Title)
		}
	}
	if count < 2 {
		return nil, nil
	}
	payload, _ := json.Marshal(CompletionPush{
		Terminal: finished.RootTerminalID, Language: language(),
		Tag: "task-batch-" + finished.BatchID, Count: count, Failed: failed,
		Titles: strings.Join(titles, ", "),
	})
	return []ledger.Effect{{Kind: EffectFanoutCompletedPush, Subject: finished.BatchID, Payload: payload}}, nil
}
