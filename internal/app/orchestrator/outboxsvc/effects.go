package outboxsvc

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/ports"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
)

// ErrEffectInsideWrite is an effect asked for from inside a write
// transaction's callback — a terminal typed into, a tab opened or closed, a
// push sent, a checkout made while the store's write right is held. It is
// refused, not merely discouraged: the rule that nothing outside the process
// is touched under that lock is enforced by this check and not by anybody
// remembering it.
var ErrEffectInsideWrite = errors.New("an effect was asked for from inside a write transaction")

// outside is the effect guard. Every method below that reaches a terminal,
// the push services or git's write side asks it first.
func Outside() error {
	if ports.InsideWrite() {
		return ErrEffectInsideWrite
	}
	return nil
}

// Stage is how far one recorded intent has got. The rungs are ordered, and
// each is a different fact about a different party; see the note at the top of
// this file for why they are not one word.
type Stage string

const (
	// StageAccepted: the intent is durable and is owed. Nothing has reached
	// the world yet.
	StageAccepted Stage = "accepted"
	// StageExecuted: the effect was attempted here and did not fail.
	StageExecuted Stage = "executed"
	// StageDelivered: the far side took it — for a message, the composer
	// accepted the line.
	StageDelivered Stage = "delivered"
	// StageObserved: the receiver read it. Nothing on this daemon establishes
	// this, and no answer here claims it.
	StageObserved Stage = "observed"
	// StageAcknowledged: the receiver acted on it. The same: named, never
	// claimed.
	StageAcknowledged Stage = "acknowledged"
	// StageUnknown: the attempt began and its outcome cannot be established.
	// It is not a rung — it is the admission that the ladder was lost.
	StageUnknown Stage = "unknown"
)

const (
	// EffectLifetime is how long one attempt of an effect may take once it is
	// no longer anybody's request. It is generous because the slowest of them
	// — a checkout, a push through a provider's retries — is slow, and a
	// caller that asked for longer keeps its own deadline (effectContext).
	EffectLifetime = 2 * time.Minute
	// effectRecordGrace is the window an outcome has to be written after the
	// attempt is over, on a context of its own. An attempt that ran out of
	// time must still be able to say so; recording it under the deadline it
	// just missed is how an effect ends up neither done nor recorded.
	effectRecordGrace = 15 * time.Second
	// UnattendedPending and UnattendedStarted are how long one of this
	// handle's own open effects may sit with nothing in this process holding
	// it before the beat settles it (RecoverEffects).
	//
	// They are different because the two states are different evidence. A
	// `pending` row is recorded and then held microseconds later, by the very
	// next statement, so half a minute unheld is not a race — it is a request
	// that left. A `started` row may be an attempt in progress, and an attempt
	// may take EffectLifetime, so it is given that and a minute more.
	UnattendedPending = 30 * time.Second
	UnattendedStarted = EffectLifetime + time.Minute
)

// effectContext is the context an effect runs on: its caller's values, none of
// its cancellation, and a deadline of its own — at least EffectLifetime, and
// longer when the caller asked for longer (the dead-letter push does).
func EffectContext(ctx context.Context) (context.Context, context.CancelFunc) {
	d := EffectLifetime
	if until, ok := ctx.Deadline(); ok {
		if left := time.Until(until); left > d {
			d = left
		}
	}
	return context.WithTimeout(context.WithoutCancel(ctx), d)
}

// recordContext is the context an outcome is written on. Never the attempt's:
// see effectRecordGrace.
func RecordContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), effectRecordGrace)
}

// EffectOutbox is the durable outbox surface needed to run and settle effects.
type EffectOutbox interface {
	StartEffect(context.Context, int64) (ledger.Effect, error)
	FinishEffect(context.Context, int64, string, string, []ledger.Event, *receipt.Answer) error
	AdoptEffects(context.Context) ([]ledger.Effect, error)
	OwnOpenEffects(context.Context) ([]ledger.Effect, error)
}

// ReceiptReleaser releases a claimed request receipt when an effect gives up its reservation.
type ReceiptReleaser interface {
	ReleaseReceipt(context.Context, receipt.Key) error
}

// EffectStore is the durable effect and receipt boundary.
type EffectStore struct {
	Outbox   EffectOutbox
	Receipts ReceiptReleaser
}

// Handler describes one kind of effect. Idempotent effects can inspect prior work before retry.
type Handler struct {
	Idempotent bool
	Run        func(context.Context, ledger.Effect) Result
}

// EffectHooks connect the durable effect runner to the features that perform
// the recorded actions and, for continuations, settle their own transaction.
type EffectHooks struct {
	Handler    func(string) (Handler, bool)
	Finish     func(context.Context, ledger.Effect, Result, *receipt.Answer) (bool, error)
	RunTimeout func(string) time.Duration
	Now        func() time.Time
	RetryDelay time.Duration
}

var ErrOutboxStoreUnavailable = errors.New("orchestrator outbox store unavailable")

// Result is how one attempt of an effect ended.
type Result struct {
	State   string // ledger.EffectDone, EffectFailed or EffectUnknown
	Outcome string
	Events  []ledger.Event
	// answer completes the request receipt the effect answers; release gives
	// the reservation back instead, for an answer about this moment only.
	Answer  *receipt.Answer
	Release bool
	Unsent  bool
	// stage is the rung this attempt reached. Empty means the effect never
	// got as far as being attempted.
	Stage Stage
	// deferErr keeps a started idempotent effect available to the existing recovery beat.
	DeferErr error
	// err is why there is no answer, carried as an error so that a caller
	// decides on `errors.Is` and not on the shape of `outcome` — which is
	// prose for a person and has been rewritten more than once.
	Err error
}

type pendingEffectStarter interface {
	StartPendingEffect(context.Context, int64) (ledger.Effect, bool, error)
}

const defaultUnknownAttemptOutcome = "This effect was already started before this attempt, and this kind cannot find out whether it happened; it is not repeated."

func unknownEffectResult(e ledger.Effect, why string) Result {
	if why == "" {
		why = defaultUnknownAttemptOutcome
	}
	res := Result{State: ledger.EffectUnknown, Outcome: why, Stage: StageUnknown}
	if e.Receipt != nil {
		res.Answer = RefusalAnswer(model.Refuse(http.StatusConflict, "request_outcome_unknown",
			"The request was being carried out when whoever was carrying it out stopped, so whether it took "+
				"effect is unknown. It was not repeated; look before asking again under a new key."))
	}
	payload, _ := json.Marshal(map[string]any{"effect": e.ID, "kind": e.Kind, "subject": e.Subject,
		"stage": string(StageUnknown)})
	res.Events = []ledger.Event{{Kind: "effect.unknown", Subject: e.Subject, Payload: payload}}
	return res
}

// runEffect starts one of this broker's effects, attempts it and records how
// it ended. The answer is how it ended, or the store's refusal to let it
// start — which means somebody else has it, or it is over.
//
// The attempt runs on a context of its own (effectContext): the intent is
// already durable, so what the caller's cancellation still decides is when to
// stop waiting for the answer, never whether the effect happens. While it runs
// the row is held, so the beat can tell it from one nobody is attending.
func (s *Service[R]) Run(ctx context.Context, store EffectStore, hooks EffectHooks, id int64) (res Result, err error) {
	return s.run(ctx, store, hooks, id, false, "")
}

func (s *Service[R]) run(ctx context.Context, store EffectStore, hooks EffectHooks, id int64, pendingOnly bool, unknownWhy string) (res Result, err error) {
	if err := Outside(); err != nil {
		return Result{Err: err}, err
	}
	if !s.Hold(id) {
		return Result{Err: ledger.ErrEffectTaken}, ledger.ErrEffectTaken
	}
	defer s.Release(id)
	run, cancel := EffectContext(ctx)
	defer cancel()
	if store.Outbox == nil {
		return Result{Err: ErrOutboxStoreUnavailable}, ErrOutboxStoreUnavailable
	}
	var e ledger.Effect
	startedNow := true
	if pendingOnly {
		if ps, ok := store.Outbox.(pendingEffectStarter); ok {
			e, startedNow, err = ps.StartPendingEffect(run, id)
		} else {
			e, err = store.Outbox.StartEffect(run, id)
		}
	} else {
		e, err = store.Outbox.StartEffect(run, id)
	}
	if err != nil {
		return Result{Err: err}, err
	}
	if d := hooks.RunTimeout(e.Kind); d > 0 {
		var cancelRun context.CancelFunc
		run, cancelRun = context.WithTimeout(context.WithoutCancel(run), d)
		defer cancelRun()
	}
	h, ok := hooks.Handler(e.Kind)
	alreadyStarted := !startedNow || e.State == ledger.EffectStarted || e.Attempts > 0
	if (!ok || !h.Idempotent) && alreadyStarted {
		res := unknownEffectResult(e, unknownWhy)
		return res, s.Finish(run, store, hooks, e, res)
	}
	if !ok {
		res := Result{State: ledger.EffectFailed, Outcome: "no handler for effect kind " + e.Kind}
		return res, s.Finish(run, store, hooks, e, res)
	}
	s.Fault("started", e)
	res = h.Run(run, e)
	if res.DeferErr != nil {
		if h.Idempotent {
			s.deferEffect(id, hooks.Now().Add(hooks.RetryDelay))
		}
		return res, res.DeferErr
	}
	s.clearDeferred(id)
	if res.Stage == "" && res.State == ledger.EffectDone {
		res.Stage = StageExecuted
	}
	return res, s.Finish(run, store, hooks, e, res)
}

func (s *Service[R]) Finish(ctx context.Context, store EffectStore, hooks EffectHooks, e ledger.Effect, res Result) error {
	if res.State == "" {
		res.State = ledger.EffectFailed
	}
	answer := res.Answer
	if res.Release {
		answer = nil
	}
	rec, cancel := RecordContext(ctx)
	defer cancel()
	handled, err := hooks.Finish(rec, e, res, answer)
	if !handled {
		if store.Outbox == nil {
			err = ErrOutboxStoreUnavailable
		} else {
			err = store.Outbox.FinishEffect(rec, e.ID, res.State, res.Outcome, res.Events, answer)
		}
	}

	if err == nil && res.Release && e.Receipt != nil {
		if store.Receipts == nil {
			err = ErrOutboxStoreUnavailable
		} else {
			err = store.Receipts.ReleaseReceipt(rec, *e.Receipt)
		}
	}
	if err != nil {
		log.Printf("orchestrator: effect %d (%s %s) ran and could not be recorded: %v", e.ID, e.Kind, e.Subject, err)
	}
	return err
}

// runRecorded runs the effects a commit just recorded, in order, after the
// commit — never inside it.
func (s *Service[R]) RunRecorded(ctx context.Context, store EffectStore, hooks EffectHooks, ids []int64) []Result {
	out := make([]Result, 0, len(ids))
	for _, id := range ids {
		s.Fault("committed", ledger.Effect{ID: id})
		res, err := s.Run(ctx, store, hooks, id)
		if err != nil {
			res = Result{State: ledger.EffectFailed, Outcome: err.Error(), Err: err}
		}
		out = append(out, res)
	}
	return out
}

func (s *Service[R]) CollectRecoverable(ctx context.Context, store EffectStore, clock func() time.Time) (adopted, unattended []ledger.Effect) {
	if store.Outbox == nil {
		return nil, nil
	}
	var err error
	adopted, err = store.Outbox.AdoptEffects(ctx)
	if err != nil {
		log.Printf("orchestrator: unfinished effects could not be read: %v", err)
	}
	unattended = s.unattended(ctx, store, clock)
	if len(adopted) > 0 && len(unattended) > 0 {
		seen := make(map[int64]bool, len(adopted))
		for _, e := range adopted {
			seen[e.ID] = true
		}
		filtered := unattended[:0]
		for _, e := range unattended {
			if !seen[e.ID] {
				filtered = append(filtered, e)
			}
		}
		unattended = filtered
	}
	return adopted, unattended
}

// unattended is this handle's own open effects that nothing in this process is
// holding and that are past the age at which "unheld" stops being a race.
func (s *Service[R]) unattended(ctx context.Context, store EffectStore, clock func() time.Time) []ledger.Effect {
	if store.Outbox == nil {
		return nil
	}
	own, err := store.Outbox.OwnOpenEffects(ctx)
	if err != nil {
		log.Printf("orchestrator: this broker's own unfinished effects could not be read: %v", err)
		return nil
	}
	now := clock()
	out := make([]ledger.Effect, 0, len(own))
	for _, e := range own {
		if s.Holding(e.ID) {
			continue
		}
		if e.Kind == EffectSessionDeliveryPush && e.State == ledger.EffectPending {
			out = append(out, e)
			continue
		}
		since, limit := e.CreatedAt, UnattendedPending
		if e.State == ledger.EffectStarted {
			if until, ok := s.deferredUntil(e.ID); ok && !now.Before(until) {
				out = append(out, e)
				continue
			}
			since, limit = e.StartedAt, UnattendedStarted
		}
		if since.IsZero() || now.Sub(since) < limit {
			continue
		}
		out = append(out, e)
	}
	return out
}

// settleEffect runs or closes one unattended effect and answers 1 when it
// settled it. why is what the `unknown` outcome says about how it was left.
func (s *Service[R]) Settle(ctx context.Context, store EffectStore, hooks EffectHooks, e ledger.Effect, why string) int {
	h, known := hooks.Handler(e.Kind)
	if e.State == ledger.EffectStarted && (!known || !h.Idempotent) {
		if !s.Hold(e.ID) {
			return 0
		}
		defer s.Release(e.ID)
		if err := s.Finish(ctx, store, hooks, e, unknownEffectResult(e, why)); err == nil {
			return 1
		}
		return 0
	}
	pendingOnly := !known || !h.Idempotent
	if _, err := s.run(ctx, store, hooks, e.ID, pendingOnly, why); err == nil {
		return 1
	}
	return 0
}

// refusalAnswer is a refusal as a receipt keeps it.
func RefusalAnswer(ref model.Refusal) *receipt.Answer {
	body, _ := json.Marshal(StoredRefusal{Code: ref.Code, Message: ref.Message, Extra: ref.Extra})
	return &receipt.Answer{Status: ref.Status, Body: body}
}

// storedRefusal is a refusal's shape inside a receipt: enough to say it again
// word for word.
type StoredRefusal struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Extra   map[string]any `json:"extra,omitempty"`
}
