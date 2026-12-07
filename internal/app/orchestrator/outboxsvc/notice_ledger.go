package outboxsvc

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/domain/ledger"
)

// noticeOf is a ledger row as the broker reads it.
func NoticeOf(n ledger.BrokerNotice) *model.Notice {
	out := &model.Notice{
		ID:             n.ID,
		State:          model.NoticeState(n.State),
		Attempts:       n.Attempts,
		CreatedAt:      n.CreatedAt,
		LastAttemptAt:  n.LastAttemptAt,
		NextRetryAt:    n.NextRetryAt,
		DeliveredAt:    n.DeliveredAt,
		ObservedAt:     n.ObservedAt,
		AcknowledgedAt: n.AcknowledgedAt,
		DeadLetterAt:   n.DeadLetterAt,
		Recipient:      n.Recipient,
	}
	if n.ErrorCode != "" {
		out.LastError = &model.NoticeError{Code: n.ErrorCode, Message: n.ErrorMessage, At: n.ErrorAt}
	}
	return out
}

// noticeRow is a notice as the ledger stores it.
func NoticeRow(taskID string, n model.Notice) ledger.BrokerNotice {
	row := ledger.BrokerNotice{
		ID: n.ID, TaskID: taskID, State: string(n.State), Attempts: n.Attempts,
		CreatedAt: n.CreatedAt, LastAttemptAt: n.LastAttemptAt, NextRetryAt: n.NextRetryAt,
		DeliveredAt: n.DeliveredAt, ObservedAt: n.ObservedAt, AcknowledgedAt: n.AcknowledgedAt,
		DeadLetterAt: n.DeadLetterAt, Recipient: n.Recipient,
	}
	if n.LastError != nil {
		row.ErrorCode, row.ErrorMessage, row.ErrorAt = n.LastError.Code, n.LastError.Message, n.LastError.At
	}
	return row
}

// sameNotice compares two readings of one envelope as the ledger would store
// them, which is to the second: a record read back from the ledger has lost
// the nanoseconds the value it was made from had.
func SameNotice(a, b model.Notice) bool {
	return sameStored(NoticeRow("", a), NoticeRow("", b))
}

func sameStored(a, b ledger.BrokerNotice) bool {
	sec := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.Unix()
	}
	return a.ID == b.ID && a.State == b.State && a.Attempts == b.Attempts &&
		sec(a.CreatedAt) == sec(b.CreatedAt) && sec(a.LastAttemptAt) == sec(b.LastAttemptAt) &&
		sec(a.NextRetryAt) == sec(b.NextRetryAt) && sec(a.DeliveredAt) == sec(b.DeliveredAt) &&
		sec(a.ObservedAt) == sec(b.ObservedAt) && sec(a.AcknowledgedAt) == sec(b.AcknowledgedAt) &&
		sec(a.DeadLetterAt) == sec(b.DeadLetterAt) && a.Recipient == b.Recipient &&
		a.ErrorCode == b.ErrorCode && a.ErrorMessage == b.ErrorMessage && sec(a.ErrorAt) == sec(b.ErrorAt)
}

// moveNotice is the one way a notice changes after it is opened: a
// compare-and-set against the state and attempt count its writer read, with
// the event that explains it. It answers whether the move happened; false
// means somebody moved the notice first and this decision no longer applies.
func (p NoticePump[R]) Move(ctx context.Context, taskID string, seen model.Notice, kind string, change func(n *model.Notice)) bool {
	return p.MoveWith(ctx, taskID, seen, kind, nil, change)
}

// moveNoticeWith is moveNotice with fields of its own on the event, for a move
// whose reason is not in the notice itself.
func (p NoticePump[R]) MoveWith(ctx context.Context, taskID string, seen model.Notice, kind string, extra map[string]any, change func(n *model.Notice)) bool {
	next := seen
	if seen.LastError != nil {
		e := *seen.LastError
		next.LastError = &e
	}
	change(&next)
	fields := map[string]any{
		"task": taskID, "notice": seen.ID, "attempt": next.Attempts, "state": next.State,
		"error": errorCode(next.LastError),
	}
	for k, v := range extra {
		fields[k] = v
	}
	payload, _ := json.Marshal(fields)
	// A notice entering dead letter owes the person a push (D24): the one
	// line of this machine that nobody acknowledged is exactly what a person
	// must hear about, and the root it was for has not. It is recorded as
	// intent in the move's own transaction and sent after it commits.
	var effects []ledger.Effect
	if next.State == model.NoticeDeadLetter && seen.State != model.NoticeDeadLetter {
		body, _ := json.Marshal(DeadLetterEffect{
			Notice: seen.ID, Attempts: next.Attempts, Reason: errorCode(next.LastError),
			Language: p.Language(),
		})
		effects = append(effects, ledger.Effect{Kind: EffectDeadLetterPush, Subject: taskID, Payload: body})
	}
	applied, ids, err := p.Store.UpdateBrokerNoticeWith(ctx,
		ledger.NoticeExpect{State: string(seen.State), Attempts: seen.Attempts},
		NoticeRow(taskID, next),
		[]ledger.Event{{Kind: kind, Subject: taskID, Payload: payload}}, effects)
	if err != nil {
		log.Printf("orchestrator: notice %s for task %s could not be recorded: %v", seen.ID, taskID, err)
		return false
	}
	if applied && len(ids) > 0 {
		// Not on this pass. A push is a request to a push service with its
		// own retries, up to half a minute; the beat that decided the dead
		// letter would be that much late, and three ticks late is `stalled`
		// on /v1/health — an alarm about the beat raised by a phone's
		// provider. The intent is already durable: a process that dies first
		// leaves the effect for RecoverEffects.
		go func() {
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deadLetterPushDeadline)
			defer cancel()
			p.RunRecorded(pctx, ids)
			p.Memory.DeadLetterPushed()
		}()
	}
	return applied
}

// deadLetterPushDeadline bounds the one push a dead letter owes, retries and
// all.
const deadLetterPushDeadline = 2 * time.Minute

func errorCode(e *model.NoticeError) string {
	if e == nil {
		return "none"
	}
	return e.Code
}

// How the broker learns a root already knows, spelled once so a reader can see
// the whole set in one place.
const (
	SeenByLanding  = "landing"
	SeenByProposal = "leftover_proposal"
)

// NoticeSeen closes a completion notice on evidence instead of on a receipt.
//
// The chain is accepted, executed, delivered, observed, acknowledged, and the
// ACK route exists because a line typed into a terminal proves nothing about
// anybody having read it. But some things a root does are *better* evidence
// than the ACK curl is, and when the broker has one of those, typing the line
// again is noise about work already integrated — which is what the person
// actually complained about.
//
// What counts:
//
//   - **A landing recorded with the orchestrator token.** Saying where a
//     child's work went, or that there was none to land, is something only a
//     root that had read the child's delivery could say. The token is part of
//     the rule: a landing written with the *task* secret is the child's own
//     voice, and a child cannot observe on its root's behalf.
//   - **A leftover proposal naming this task from the root's own session.** The
//     line this broker types is what tells a root that route exists and what
//     its leftovers are called; writing one is reading it.
//
// What does not, and why the reasons are different:
//
//   - **Reading result.json.** Not weak evidence — invisible evidence. The
//     child writes the file and the root opens it, and nothing in between comes
//     through this daemon. A rung the broker cannot observe cannot be one it
//     acts on.
//   - **A GET of the task.** It names nobody. The console's own polling, the
//     Dashboard and any other holder of the machine token read that route, so
//     counting it would let this daemon silence its own notices by looking at
//     them. A root's `clawdline task show` and `task wait` are read
//     deliberately, and close the notice by sending the ACK themselves after
//     they have printed the result (cmd/clawdline closeNotice) — a receipt,
//     not something this daemon infers from the GET.
//   - **A transport success.** The rule this whole file is built on.
//
// Best effort, and never an error to its caller: the landing is the fact, and a
// notice this could not move is left to the pump exactly as before.
func (p NoticePump[R]) Seen(ctx context.Context, taskID, how string) {
	if p.Store == nil {
		return
	}
	// Twice, for the same reason Acknowledge retries: the pump may move the
	// notice between the read and the compare-and-set, and what it learned
	// does not outrank this.
	for tries := 0; tries < 2; tries++ {
		r, err := p.Delivery.Load(ctx, taskID)
		if err != nil || r.Notice == nil || r.Notice.State == model.NoticeAcknowledged {
			return
		}
		seen := *r.Notice
		now := p.Now()
		if p.MoveWith(ctx, taskID, seen, "task.completion.observed",
			map[string]any{"how": how}, func(n *model.Notice) {
				if n.ObservedAt.IsZero() {
					n.ObservedAt = now
				}
				n.AcknowledgedAt = now
				n.State = model.NoticeAcknowledged
				n.NextRetryAt = zeroTime
				n.LastError = nil
			}) {
			p.Memory.ForgetNotice(seen.ID)
			return
		}
	}
}

func DeadLetter(n *model.Notice, at time.Time) {
	n.State = model.NoticeDeadLetter
	n.DeadLetterAt = at
	n.NextRetryAt = zeroTime
	n.LastError = &model.NoticeError{
		Code:    "acknowledgement_timeout",
		Message: "No root acknowledgement arrived within the bounded retry budget.",
		At:      at,
	}
}
