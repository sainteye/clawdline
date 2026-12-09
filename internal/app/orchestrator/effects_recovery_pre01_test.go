package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/store"
	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	domainreceipt "github.com/sainteye/clawdline/internal/domain/receipt"
)

type failFirstFinishStore struct {
	brokerstate.BrokerOutboxRepository
	failNext atomic.Bool
	failed   atomic.Int32
}

func (s *failFirstFinishStore) FinishEffect(ctx context.Context, id int64, state, outcome string, events []ledger.Event, answer *domainreceipt.Answer) error {
	if s.failNext.CompareAndSwap(true, false) {
		s.failed.Add(1)
		return errors.New("injected FinishEffect DB write failure")
	}
	return s.BrokerOutboxRepository.FinishEffect(ctx, id, state, outcome, events, answer)
}

// PRE-01 regression: a dead broker leaves a non-idempotent pending effect old
// enough to qualify for BOTH AdoptEffects and OwnOpenEffects. If the first
// execution succeeds externally while its FinishEffect DB write fails, recovery
// must execute the external handler at most once and settle the row as unknown
// (never double-executing it, even if a stale pending snapshot is replayed).
func TestRecoverEffectsDoesNotDoubleExecuteAdoptedPendingOnFinishFailure(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	msg := relayMessage()
	rcpt := domainreceipt.Key{Scope: outboxsvc.ScopeMessages, Actor: "machine", Key: "pre01-adopt"}

	// 1. Dead broker records a pending non-idempotent message effect and stops.
	deadDB, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(msg.From + "\x00" + msg.To + "\x00" + msg.Text))
	claim, err := deadDB.Tasks.Receipts.ClaimReceipt(ctx, rcpt, hex.EncodeToString(sum[:]), domainreceipt.Policy{}, now)
	if err != nil || claim.Outcome != domainreceipt.New {
		t.Fatalf("ClaimReceipt = (%+v, %v)", claim, err)
	}
	payload, _ := json.Marshal(messageEffect{
		Target:   w2Target,
		Source:   w2Source,
		Accepted: now.Unix(),
		Wire:     "<clawdline-message>once-only</clawdline-message>",
	})
	ids, err := deadDB.Tasks.Outbox.RecordIntent(ctx, nil, []ledger.Effect{{
		Kind:    outboxsvc.EffectMessage,
		Subject: w2Target,
		Payload: payload,
		Receipt: &rcpt,
	}})
	if err != nil || len(ids) != 1 {
		t.Fatalf("RecordIntent = (%v, %v)", ids, err)
	}
	effectID := ids[0]
	// Backdate created_at so the row is older than UnattendedPending and would
	// appear in OwnOpenEffects immediately after AdoptEffects transfers ownership.
	oldCreated := now.Add(-(outboxsvc.UnattendedPending + 10*time.Second)).Unix()
	if _, err := deadDB.DB().Writer().ExecContext(ctx, `UPDATE outbox SET created_at = ? WHERE id = ?`, oldCreated, effectID); err != nil {
		t.Fatal(err)
	}
	if err := deadDB.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. New broker opens the store with FinishEffect fault injection on first commit.
	b, _ := w2Broker(t, dir)
	b.Ledger.Clock = func() time.Time { return now }
	realOutbox := b.Ledger.Store.Outbox
	faultStore := &failFirstFinishStore{BrokerOutboxRepository: realOutbox}
	faultStore.failNext.Store(true)
	b.Ledger.Store.Outbox = faultStore

	// Layer (a): CollectRecoverable must return the row in adopted only, NOT unattended.
	adopted, unattended := b.Ledger.Outbox.CollectRecoverable(ctx, b.Ledger.Store.EffectStore(), b.Ledger.Now)
	if len(adopted) != 1 || adopted[0].ID != effectID {
		t.Fatalf("adopted = %+v, want 1 row id=%d", adopted, effectID)
	}
	if len(unattended) != 0 {
		t.Fatalf("unattended = %+v, want empty (no duplicate of adopted effect)", unattended)
	}

	// Even if a caller passes the same stale pending snapshot in BOTH adopted and
	// unattended, DrainRecoveredEffects must execute it at most once.
	stalePending := adopted[0]
	if n := b.DrainRecoveredEffects(ctx, nil, []ledger.Effect{stalePending}, []ledger.Effect{stalePending}, false); n != 0 {
		t.Fatalf("DrainRecoveredEffects settled %d with failing FinishEffect, want 0", n)
	}
	if faultStore.failed.Load() != 1 {
		t.Fatalf("injected FinishEffect failure count = %d, want 1", faultStore.failed.Load())
	}
	if n := typedLines(t, dir); n != 1 {
		t.Fatalf("external message handler ran %d times during recovery sweep, want 1", n)
	}

	// 3. Layer (b): authoritative DB state is now `started` with attempts=1.
	// Feed the STALE `pending` snapshot directly into Settle on the real SQLite
	// store (exercising StartPendingEffect): it must NOT execute again, must NOT
	// bump attempts, and must settle the row as `unknown`.
	b.Ledger.Store.Outbox = realOutbox
	if settled := b.Ledger.Outbox.Settle(ctx, b.Ledger.Store.EffectStore(), b.effectHooks(), stalePending, "already started"); settled != 1 {
		t.Fatalf("Settle on stale pending snapshot returned %d, want 1", settled)
	}
	if n := typedLines(t, dir); n != 1 {
		t.Fatalf("external message handler ran %d times after stale-snapshot replay, want 1", n)
	}

	effects, err := b.Ledger.Store.Outbox.Effects(ctx, outboxsvc.EffectMessage, w2Target)
	if err != nil || len(effects) != 1 {
		t.Fatalf("Effects = (%+v, %v)", effects, err)
	}
	if effects[0].State != ledger.EffectUnknown {
		t.Fatalf("effect state = %q, want %q", effects[0].State, ledger.EffectUnknown)
	}
	if effects[0].Attempts != 1 {
		t.Fatalf("effect attempts = %d, want 1 (StartPendingEffect must not record a second attempt)", effects[0].Attempts)
	}
	if _, err := b.Relay(ctx, msg, "pre01-adopt"); refusalCode(err) != "request_outcome_unknown" {
		t.Fatalf("Relay after unknown settlement = %v, want request_outcome_unknown", err)
	}
}

// PRE-01 fallback check: even when a store wrapper does not implement
// StartPendingEffect and falls back to StartEffect, Run/Settle must inspect
// the authoritative previous state returned by StartEffect and never execute a
// non-idempotent handler twice.
func TestRunRefusesToReexecuteStartedNonIdempotentEffectViaStartEffectFallback(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	b, _ := w2Broker(t, dir)
	b.Ledger.Clock = func() time.Time { return now }
	msg := relayMessage()
	rcpt := domainreceipt.Key{Scope: outboxsvc.ScopeMessages, Actor: "machine", Key: "pre01-fallback"}

	sum := sha256.Sum256([]byte(msg.From + "\x00" + msg.To + "\x00" + msg.Text))
	claim, err := testSQLite(b.Ledger.Store).Tasks.Receipts.ClaimReceipt(ctx, rcpt, hex.EncodeToString(sum[:]), domainreceipt.Policy{}, now)
	if err != nil || claim.Outcome != domainreceipt.New {
		t.Fatalf("ClaimReceipt = (%+v, %v)", claim, err)
	}
	payload, _ := json.Marshal(messageEffect{
		Target:   w2Target,
		Source:   w2Source,
		Accepted: now.Unix(),
		Wire:     "<clawdline-message>fallback-once</clawdline-message>",
	})
	ids, err := testSQLite(b.Ledger.Store).Tasks.Outbox.RecordIntent(ctx, nil, []ledger.Effect{{
		Kind:    outboxsvc.EffectMessage,
		Subject: w2Target,
		Payload: payload,
		Receipt: &rcpt,
	}})
	if err != nil || len(ids) != 1 {
		t.Fatalf("RecordIntent = (%v, %v)", ids, err)
	}
	// Mark the row started in DB as if an earlier attempt began and failed to commit FinishEffect.
	if _, err := testSQLite(b.Ledger.Store).Tasks.Outbox.StartEffect(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}

	// Wrap store so it only exposes EffectOutbox (no StartPendingEffect), then call Settle with stale pending snapshot.
	wrapped := &failFirstFinishStore{BrokerOutboxRepository: b.Ledger.Store.Outbox}
	stalePending := ledger.Effect{ID: ids[0], Kind: outboxsvc.EffectMessage, Subject: w2Target, Payload: payload, State: ledger.EffectPending, Receipt: &rcpt}
	if settled := b.Ledger.Outbox.Settle(ctx, outboxsvc.EffectStore{Outbox: wrapped, Receipts: b.Ledger.Store.Receipts}, b.effectHooks(), stalePending, "stale snapshot"); settled != 1 {
		t.Fatalf("Settle via StartEffect fallback returned %d, want 1", settled)
	}
	if n := typedLines(t, dir); n != 0 {
		t.Fatalf("external message handler ran %d times for already-started row, want 0", n)
	}
	effects, err := b.Ledger.Store.Outbox.Effects(ctx, outboxsvc.EffectMessage, w2Target)
	if err != nil || len(effects) != 1 || effects[0].State != ledger.EffectUnknown {
		t.Fatalf("Effects = (%+v, %v), want state=%q", effects, err, ledger.EffectUnknown)
	}
	if _, err := b.Relay(ctx, msg, "pre01-fallback"); refusalCode(err) != "request_outcome_unknown" {
		t.Fatalf("Relay = %v, want request_outcome_unknown", err)
	}
}

// PRE-01 end-to-end regression via Broker.RecoverEffects: a dead broker leaves
// an old pending non-idempotent effect; first RecoverEffects runs the handler
// once while FinishEffect fails; advancing past UnattendedStarted and running
// RecoverEffects again settles it as unknown with exactly 1 external call.
func TestRecoverEffectsEndToEndAdoptedPendingFinishFailureExecutesOnce(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	msg := relayMessage()
	rcpt := domainreceipt.Key{Scope: outboxsvc.ScopeMessages, Actor: "machine", Key: "pre01-e2e"}

	deadDB, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(msg.From + "\x00" + msg.To + "\x00" + msg.Text))
	claim, err := deadDB.Tasks.Receipts.ClaimReceipt(ctx, rcpt, hex.EncodeToString(sum[:]), domainreceipt.Policy{}, now)
	if err != nil || claim.Outcome != domainreceipt.New {
		t.Fatalf("ClaimReceipt = (%+v, %v)", claim, err)
	}
	payload, _ := json.Marshal(messageEffect{
		Target:   w2Target,
		Source:   w2Source,
		Accepted: now.Unix(),
		Wire:     "<clawdline-message>e2e-once</clawdline-message>",
	})
	ids, err := deadDB.Tasks.Outbox.RecordIntent(ctx, nil, []ledger.Effect{{
		Kind:    outboxsvc.EffectMessage,
		Subject: w2Target,
		Payload: payload,
		Receipt: &rcpt,
	}})
	if err != nil || len(ids) != 1 {
		t.Fatalf("RecordIntent = (%v, %v)", ids, err)
	}
	oldCreated := now.Add(-(outboxsvc.UnattendedPending + 10*time.Second)).Unix()
	if _, err := deadDB.DB().Writer().ExecContext(ctx, `UPDATE outbox SET created_at = ? WHERE id = ?`, oldCreated, ids[0]); err != nil {
		t.Fatal(err)
	}
	if err := deadDB.Close(); err != nil {
		t.Fatal(err)
	}

	b, _ := w2Broker(t, dir)
	b.Ledger.Clock = func() time.Time { return now }
	faultStore := &failFirstFinishStore{BrokerOutboxRepository: b.Ledger.Store.Outbox}
	faultStore.failNext.Store(true)
	b.Ledger.Store.Outbox = faultStore

	if n := b.RecoverEffects(ctx); n != 0 {
		t.Fatalf("first RecoverEffects settled %d with failing FinishEffect, want 0", n)
	}
	if n := typedLines(t, dir); n != 1 {
		t.Fatalf("first RecoverEffects executed external handler %d times, want 1", n)
	}

	// Next recovery pass after UnattendedStarted must settle as unknown without repeating.
	now = now.Add(outboxsvc.UnattendedStarted + 10*time.Second)
	if n := b.RecoverEffects(ctx); n != 1 {
		t.Fatalf("second RecoverEffects settled %d, want 1", n)
	}
	if n := typedLines(t, dir); n != 1 {
		t.Fatalf("second RecoverEffects repeated external handler: %d lines, want 1", n)
	}
	effects, err := b.Ledger.Store.Outbox.Effects(ctx, outboxsvc.EffectMessage, w2Target)
	if err != nil || len(effects) != 1 || effects[0].State != ledger.EffectUnknown {
		t.Fatalf("Effects = (%+v, %v), want state=%q", effects, err, ledger.EffectUnknown)
	}
	if _, err := b.Relay(ctx, msg, "pre01-e2e"); refusalCode(err) != "request_outcome_unknown" {
		t.Fatalf("Relay = %v, want request_outcome_unknown", err)
	}
}
