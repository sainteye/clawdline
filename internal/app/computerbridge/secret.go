package computerbridge

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/sainteye/clawdline/internal/domain/computer"
)

// SecretInput names the field a secret goes into. It carries no secret.
type SecretInput struct {
	ElementToken string `json:"element_token"`
}

func (r SecretInput) raw() json.RawMessage {
	out, _ := json.Marshal(map[string]string{"element_token": r.ElementToken})
	return out
}

// preflightSecret admits a set_value on the bound element and has the
// verifier confirm it is a focused secure field of the expected app.
func (b *Bridge) preflightSecret(ctx context.Context, actor computer.Actor, req SecretInput) (admitted, error) {
	if req.ElementToken == "" {
		return admitted{}, badRequest("secret input needs an element_token")
	}
	a, err := b.admit(ctx, actor, computer.ToolSetValue, req.raw())
	if err != nil {
		return admitted{}, err
	}
	check := computer.SecretTargetCheck{Actor: actor, AppCanonicalID: a.bound.app, WindowID: a.bound.window, ElementToken: req.ElementToken}
	if a.bound.snap != nil {
		check.SnapshotID, check.PID = a.bound.snap.SnapshotID, a.bound.snap.PID
	} else {
		b.mu.Lock()
		if s, ok := b.targets.snaps[snapshotOf(req.ElementToken)]; ok {
			check.AppCanonicalID, check.WindowID, check.SnapshotID, check.PID = s.AppCanonicalID, s.WindowID, s.SnapshotID, s.PID
		}
		b.mu.Unlock()
	}
	if check.SnapshotID == "" {
		return admitted{}, computer.Refuse(computer.CodeTargetStale, "this field is not from the current turn")
	}
	if err := b.opts.Secret.VerifySecretTarget(ctx, check); err != nil {
		r := computer.Refuse(computer.CodeTargetUnverified, "the secure field could not be verified")
		return admitted{}, r
	}
	return a, nil
}

func snapshotOf(token string) string {
	snap, _, ok := strings.Cut(token, ":")
	if !ok {
		return ""
	}
	return snap
}

// PreflightSecretInput checks a secret target without sending anything.
func (b *Bridge) PreflightSecretInput(ctx context.Context, actor computer.Actor, req SecretInput) error {
	_, err := b.preflightSecret(ctx, actor, req)
	b.recordSecret(actor, "secret_preflight", 0, err)
	return err
}

// ExecuteSecretInput verifies the target again and types the secret. The
// secret and the driver's reply are never returned, logged or kept.
func (b *Bridge) ExecuteSecretInput(ctx context.Context, actor computer.Actor, req SecretInput, secret []byte) error {
	n := utf8.RuneCount(secret)
	if len(secret) == 0 || len(secret) > MaxStdinTextBytes {
		err := badRequest("a secret must be 1 to %d bytes", MaxStdinTextBytes)
		b.recordSecret(actor, "secret_input", 0, err)
		return err
	}
	a, err := b.preflightSecret(ctx, actor, req)
	if err != nil {
		b.recordSecret(actor, "secret_input", n, err)
		return err
	}
	value, _ := json.Marshal(string(secret))
	args := map[string]json.RawMessage{"value": value}
	for k, v := range a.args {
		args[k] = v
	}
	recheck := func() error {
		if err := b.leaseHeldLocked(a.lease.lockEpoch); err != nil {
			return err
		}
		return b.gateLocked(actor, computer.ToolSetValue)
	}
	sreq := computer.CallRequest{Tool: computer.ToolSetValue, Args: args, Session: sessionName(actor, a.lease.lockEpoch), PID: a.bound.pid}
	_, err = b.dispatch(ctx, a.lease.controlEpoch, sreq, recheck)
	for i := range value {
		value[i] = 0
	}
	if err != nil && computer.CodeOf(err) == "" {
		r := computer.Refuse(computer.CodeDriverUnavailable, "the secret could not be entered")
		r.Detail = DetailDeliveryUnknown
		err = r
	}
	b.recordSecret(actor, "secret_input", n, err)
	return err
}

func (b *Bridge) recordSecret(actor computer.Actor, op string, n int, err error) {
	row := AuditRow{ActorKind: actor.Kind, ActorID: actor.ID, Op: op, TextLength: n}
	row.Outcome, row.RefusalCode = outcomeOf(err)
	_ = b.audit.append(row)
}
