package botsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
	"github.com/sainteye/clawdline/internal/domain/work"
)

// WorkDelivery carries just the durable facts relevant to a Bot outbox event.
type WorkDelivery struct {
	Owner               *model.AssistantOwner
	Review              *model.AssistantReview
	ReportRound         int
	State               model.State
	AwaitingReview      bool
	CancelledBy         string
	FinishedAt          time.Time
	AwaitingDialogSince time.Time
	LandingState        model.LandingState
	LandingAt           time.Time
	Snapshot            func() AssistantWorkSnapshot
}

type WorkDeliveryReader func(context.Context, string) (WorkDelivery, error)

const (
	EffectAssistantWorkCompleted = "bot.work.completed"
	EffectAssistantWorkLanding   = "bot.work.landing"
	// EffectAssistantWorkWaiting is written when a Bot-owned task first
	// starts waiting for a person. The host's review turn shares the
	// completion receipt, so one task never gets a second review turn.
	EffectAssistantWorkWaiting = "bot.work.waiting"
)

func RunDiscoveryHandoff[R any](ctx context.Context, b *Service[R], e ledger.Effect, now func() time.Time) outboxsvc.Result {
	var handoff work.DiscoveryHandoff
	if json.Unmarshal(e.Payload, &handoff) != nil || handoff.Bot == "" || handoff.Machine == "" || handoff.WorkID != e.Subject {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "discovery_handoff_invalid"}
	}
	lastAttempt := now().Sub(e.CreatedAt) >= pa.CompletionWakeRetryWindow
	discovery := b.DiscoveryHandoffFn()
	if discovery == nil {
		if lastAttempt {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "bot_host_unavailable"}
		}
		return outboxsvc.Result{DeferErr: errors.New("Bot discovery handoff host is unavailable")}
	}
	outcome, err := discovery(HostContext(ctx), handoff)
	if err == nil {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: outcome}
	}
	if code := pa.Code(err); AssistantWorkRefused(code) || lastAttempt {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: string(code)}
	}
	return outboxsvc.Result{DeferErr: err}
}

func RunAssistantWorkCompleted[R any](ctx context.Context, b *Service[R], e ledger.Effect, read WorkDeliveryReader, now func() time.Time) outboxsvc.Result {
	r, err := read(ctx, e.Subject)
	if err != nil {
		if model.IsNotFound(err) {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "worker_missing"}
		}
		return outboxsvc.Result{DeferErr: err}
	}
	if len(e.Payload) > 0 {
		var round int
		if err := json.Unmarshal(e.Payload, &round); err != nil || round < 1 {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "work_report_round_invalid"}
		}
		if !r.AwaitingReview || r.Review.Round != round || r.Review.Pending != "" {
			return outboxsvc.Result{State: ledger.EffectDone, Outcome: "work_report_superseded"}
		}
		return deliverAssistantWork(ctx, now, r, b.WorkCompletedSink(), r.Review.ReportedAt, "bot_work_report_delivered")
	}
	if r.Owner == nil || !r.State.Terminal() {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "worker_not_settled"}
	}
	if r.Review != nil && r.ReportRound > 0 {
		return deliverAssistantWork(ctx, now, r, b.WorkChangedSink(), r.FinishedAt, "bot_work_end_delivered")
	}
	if r.State == model.StateCancelled && strings.HasPrefix(r.CancelledBy, "bot:") {
		return deliverAssistantWork(ctx, now, r, b.WorkChangedSink(), r.FinishedAt, "bot_work_cancel_delivered")
	}
	// The host decides from the Bot's work review setting and the dispatch's
	// explicit request whether to queue a turn. Without that host, only an
	// unrequested review can fall back to publishing the result.
	sink := b.WorkCompletedSink()
	if sink == nil && !r.Owner.ContinueOnCompletion {
		sink = b.WorkChangedSink()
	}
	return deliverAssistantWork(ctx, now, r, sink, r.FinishedAt, "bot_work_completion_delivered")
}

func RunAssistantWorkLanding[R any](ctx context.Context, b *Service[R], e ledger.Effect, read WorkDeliveryReader, now func() time.Time) outboxsvc.Result {
	r, err := read(ctx, e.Subject)
	if err != nil {
		if model.IsNotFound(err) {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "worker_missing"}
		}
		return outboxsvc.Result{DeferErr: err}
	}
	if r.Owner == nil || !pa.SettledLanding(string(r.LandingState)) {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "worker_landing_not_settled"}
	}
	return deliverAssistantWork(ctx, now, r, b.WorkChangedSink(), r.LandingAt, "bot_work_landing_delivered")
}

func RunAssistantWorkWaiting[R any](ctx context.Context, b *Service[R], e ledger.Effect, read WorkDeliveryReader, now func() time.Time) outboxsvc.Result {
	r, err := read(ctx, e.Subject)
	if err != nil {
		if model.IsNotFound(err) {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "worker_missing"}
		}
		return outboxsvc.Result{DeferErr: err}
	}
	switch {
	case r.Owner == nil:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "worker_not_bot_owned"}
	case r.State.Terminal():
		// The terminal effect delivers the same task once.
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "worker_settled_first"}
	case r.AwaitingReview:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "worker_reported_first"}
	case r.AwaitingDialogSince.IsZero():
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "person_already_answered"}
	}
	return deliverAssistantWork(ctx, now, r, b.WorkCompletedSink(), r.AwaitingDialogSince, "bot_work_waiting_delivered")
}

func deliverAssistantWork(ctx context.Context, now func() time.Time, r WorkDelivery, sink func(context.Context, AssistantWorkSnapshot) error, since time.Time, outcome string) outboxsvc.Result {
	if sink == nil {
		if now().Sub(since) >= pa.CompletionWakeRetryWindow {
			return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "bot_host_unavailable"}
		}
		return outboxsvc.Result{DeferErr: errors.New("Bot completion host is unavailable")}
	}
	// The window is read once, so the host and the outbox agree on whether
	// this attempt is the last one.
	snapshot := r.Snapshot()
	snapshot.LastAttempt = now().Sub(since) >= pa.CompletionWakeRetryWindow
	err := sink(HostContext(ctx), snapshot)
	if err == nil {
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: outcome}
	}
	code := pa.Code(err)
	if AssistantWorkRefused(code) || snapshot.LastAttempt {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: string(code)}
	}
	return outboxsvc.Result{DeferErr: err}
}

// AssistantWorkRefused is whether a host refusal of a Bot work delivery is
// final: the outbox stops retrying it, so the host tells the person in the
// chat instead of failing silently. A full Bot (pa.CapacityFull, such as
// active_bots or owned_cleanup) is transient and retries until the window
// ends.
func AssistantWorkRefused(code pa.ErrorCode) bool {
	switch code {
	case pa.ScopeDenied, pa.Revoked, pa.NotFound, pa.ContextStale, pa.Invalid, pa.IdempotencyConflict:
		return true
	}
	return false
}

// AssistantWorkGivenUp is whether the host should tell the person that this
// delivery ends without a review turn: a final refusal, or a full Bot on the
// last attempt of the retry window.
func AssistantWorkGivenUp(s AssistantWorkSnapshot, code pa.ErrorCode) bool {
	return AssistantWorkRefused(code) || (code == pa.CapacityFull && s.LastAttempt)
}

// HostContext keeps the cancellation of the request that recorded the
// effect and drops its values. A child's result arrives on a task-secret
// route whose gate verdict admits no person; carried into the host, that
// verdict was revalidated as a person's and refused as pa_revoked, so every
// review turn queued while a child reported failed. The review turn is the
// host's notice, never the authority of whoever settled the task.
func HostContext(ctx context.Context) context.Context { return hostContext{ctx} }

type hostContext struct{ context.Context }

func (hostContext) Value(any) any { return nil }
