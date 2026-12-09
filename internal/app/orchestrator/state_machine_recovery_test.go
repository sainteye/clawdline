package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sainteye/clawdline/internal/app/orchestrator/brokerstate"
	"github.com/sainteye/clawdline/internal/app/orchestrator/model"
	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	"github.com/sainteye/clawdline/internal/domain/receipt"
)

var errMachineInterrupted = errors.New("injected interruption at the outbox boundary")

type machineEffectStore struct {
	brokerstate.BrokerOutboxRepository
}

// Only an explicit relay call carries a fault through to its effect.
type machineRelayFault struct{}

func (s *machineEffectStore) StartEffect(ctx context.Context, id int64) (ledger.Effect, error) {
	if ctx.Value(machineRelayFault{}) == opBeforeStart {
		return ledger.Effect{}, errMachineInterrupted
	}
	e, err := s.BrokerOutboxRepository.StartEffect(ctx, id)
	if err == nil && e.Kind == outboxsvc.EffectMessage && ctx.Value(machineRelayFault{}) == opDuringStart {
		return ledger.Effect{}, errMachineInterrupted
	}
	return e, err
}

func (s *machineEffectStore) FinishEffect(ctx context.Context, id int64, state, outcome string, events []ledger.Event, answer *receipt.Answer) error {
	if ctx.Value(machineRelayFault{}) == opBeforeCommit {
		return errMachineInterrupted
	}
	return s.BrokerOutboxRepository.FinishEffect(ctx, id, state, outcome, events, answer)
}

type machineMessage struct {
	state        string
	accepted     time.Time
	delivered    time.Time
	unattendedAt time.Time
	attempts     int
	writes       int // Actual terminal writes, including one whose receipt was interrupted.
	wantWrite    int
}

func (s machineMessage) interrupted() bool {
	return s.state == ledger.EffectPending || s.state == ledger.EffectStarted
}

func (m *brokerMachine) relay(op machineOp, slot int) {
	m.t.Helper()
	key := machineID('e', slot)
	s := &m.messages[slot]
	ctx := context.WithValue(m.ctx, machineRelayFault{}, op)
	got, err := m.broker.Relay(ctx, outboxsvc.Message{From: w2Source, To: w2Target, Text: key}, key)
	switch s.state {
	case ledger.EffectDone:
		m.must(err)
		if !got.Replayed || got.Stage != outboxsvc.StageDelivered || !got.AcceptedAt.Equal(s.accepted) || !got.At.Equal(s.delivered) {
			m.t.Fatalf("key %s replay %+v, model %+v", key, got, s)
		}
	case ledger.EffectUnknown:
		m.code(err, "request_outcome_unknown")
	case ledger.EffectPending, ledger.EffectStarted:
		m.code(err, "request_in_progress")
	case "":
		s.accepted = m.now
		switch op {
		case opBeforeStart:
			s.state = ledger.EffectPending
		case opDuringStart:
			s.state, s.attempts = ledger.EffectStarted, 1
		case opBeforeCommit:
			s.state, s.attempts, s.wantWrite = ledger.EffectStarted, 1, 1
		default:
			m.must(err)
			s.state, s.attempts, s.wantWrite, s.delivered = ledger.EffectDone, 1, 1, m.now
			if got.Replayed || got.Stage != outboxsvc.StageDelivered || !got.AcceptedAt.Equal(m.now) || !got.At.Equal(m.now) {
				m.t.Fatalf("first delivery receipt = %+v at %v", got, m.now)
			}
			return
		}
		m.code(err, "request_in_progress")
		// The store stamps outbox rows with UTC wall time, while the test
		// advances the broker clock for each operation.
		effects, err := m.broker.Ledger.Store.Outbox.Effects(m.ctx, outboxsvc.EffectMessage, w2Target)
		m.must(err)
		for _, e := range effects {
			if e.Receipt == nil || e.Receipt.Key != key {
				continue
			}
			if s.state == ledger.EffectPending {
				s.unattendedAt = e.CreatedAt.Add(outboxsvc.UnattendedPending)
			} else {
				s.unattendedAt = e.StartedAt.Add(outboxsvc.UnattendedStarted)
			}
			return
		}
		m.t.Fatalf("interrupted message %s has no outbox row", key)
	}
}

func (m *brokerMachine) restart() {
	m.t.Helper()
	m.must(m.db.Close())
	m.reopen()
	m.check()
	want := m.settleInterruptedMessages(true)
	if got := m.broker.RecoverEffects(m.ctx); got != want {
		m.t.Fatalf("restart settled %d effects, want %d", got, want)
	}
}

func (m *brokerMachine) settleInterruptedMessages(adopted bool) int {
	want := 0
	for i := range m.messages {
		s := &m.messages[i]
		if !s.interrupted() || (!adopted && m.now.Before(s.unattendedAt)) {
			continue
		}
		switch s.state {
		case ledger.EffectPending:
			s.state, s.attempts, s.wantWrite, s.delivered = ledger.EffectDone, 1, 1, m.now
		case ledger.EffectStarted:
			s.state = ledger.EffectUnknown
		}
		want++
	}
	return want
}

func (m *brokerMachine) recoverMessages() {
	m.t.Helper()
	want := m.settleInterruptedMessages(false)
	if got := m.broker.RecoverEffects(m.ctx); got != want {
		m.t.Fatalf("same-process recovery settled %d effects, want %d", got, want)
	}
}

func (m *brokerMachine) checkMessages() {
	m.t.Helper()
	rows, err := m.db.DB().Reader().QueryContext(m.ctx, `SELECT o.receipt_key, o.state, o.attempts, o.finished_at,
		r.state, r.status, r.body FROM outbox o LEFT JOIN request_receipts r
		ON r.scope = o.receipt_scope AND r.actor = o.receipt_actor AND r.key = o.receipt_key
		WHERE o.kind = ?`, outboxsvc.EffectMessage)
	m.must(err)
	defer rows.Close()
	seen := make(map[string]bool)
	for rows.Next() {
		var key, state, receiptState string
		var attempts, status int
		var finished int64
		var body []byte
		m.must(rows.Scan(&key, &state, &attempts, &finished, &receiptState, &status, &body))
		slot := m.messageSlot(key)
		want := m.messages[slot]
		if seen[key] || state != want.state || attempts != want.attempts {
			m.t.Fatalf("effect %s state=%s attempts=%d (duplicate=%v), model=%+v", key, state, attempts, seen[key], want)
		}
		seen[key] = true
		m.checkMessageReceipt(want, receiptState, status, finished, body)
	}
	m.must(rows.Err())
	for i, s := range m.messages {
		if (s.state != "") != seen[machineID('e', i)] || s.writes != s.wantWrite {
			m.t.Fatalf("message %d durable effect present=%v and typed %d times, model=%+v", i, seen[machineID('e', i)], s.writes, s)
		}
	}
	m.checkMessageEvents(len(seen))
	var finishedPushes, totalPushes int
	m.must(m.db.DB().Reader().QueryRowContext(m.ctx, `SELECT
		count(CASE WHEN state = ? AND finished_at > 0 THEN 1 END), count(*)
		FROM outbox WHERE kind = ?`, ledger.EffectFailed, outboxsvc.EffectDeadLetterPush).Scan(&finishedPushes, &totalPushes))
	if finishedPushes != m.deadLetters || totalPushes != m.deadLetters {
		m.t.Fatalf("finished/total dead-letter push effects %d/%d, want %d of each", finishedPushes, totalPushes, m.deadLetters)
	}
}

func (m *brokerMachine) checkMessageReceipt(want machineMessage, state string, status int, finished int64, body []byte) {
	m.t.Helper()
	switch want.state {
	case ledger.EffectDone:
		var got outboxsvc.MessageAnswer
		m.must(json.Unmarshal(body, &got))
		if finished == 0 || state != "complete" || status != http.StatusOK || got.Stage != string(outboxsvc.StageDelivered) ||
			got.Accepted != want.accepted.Unix() || got.At != want.delivered.Unix() {
			m.t.Fatalf("delivery receipt %s/%d/%+v disagrees with %+v", state, status, got, want)
		}
	case ledger.EffectUnknown:
		var got outboxsvc.StoredRefusal
		m.must(json.Unmarshal(body, &got))
		if finished == 0 || state != "complete" || status != http.StatusConflict || got.Code != "request_outcome_unknown" {
			m.t.Fatalf("uncertain effect was not explicitly settled: %s/%d/%+v", state, status, got)
		}
	default:
		if state != "pending" || status != 0 || finished != 0 || len(body) != 0 {
			m.t.Fatalf("interrupted effect settled early: %s/%d/%d/%s", state, status, finished, body)
		}
	}
}

func (m *brokerMachine) checkMessageEvents(wantCount int) {
	m.t.Helper()
	var receipts, accepted, delivered, unknown int
	m.must(m.db.DB().Reader().QueryRowContext(m.ctx, `SELECT
		(SELECT count(*) FROM request_receipts WHERE scope = ?),
		count(CASE WHEN kind = 'session.message.accepted' THEN 1 END),
		count(CASE WHEN kind = 'session.message' THEN 1 END),
		count(CASE WHEN kind = 'effect.unknown' THEN 1 END)
		FROM events WHERE subject = ?`, outboxsvc.ScopeMessages, w2Target).Scan(&receipts, &accepted, &delivered, &unknown))
	var wantDone, wantUnknown int
	for _, s := range m.messages {
		switch s.state {
		case ledger.EffectDone:
			wantDone++
		case ledger.EffectUnknown:
			wantUnknown++
		}
	}
	if receipts != wantCount || accepted != wantCount || delivered != wantDone || unknown != wantUnknown {
		m.t.Fatalf("receipt/accepted/delivered/unknown counts %d/%d/%d/%d, want %d/%d/%d/%d",
			receipts, accepted, delivered, unknown, wantCount, wantCount, wantDone, wantUnknown)
	}
}

func (m *brokerMachine) messageSlot(key string) int {
	m.t.Helper()
	for i := range m.messages {
		if key == machineID('e', i) {
			return i
		}
	}
	m.t.Fatalf("unexpected message key %q", key)
	return -1
}

func (m *brokerMachine) typeLine(_ context.Context, terminal, text string) error {
	if body, ok := strings.CutPrefix(text, "<clawdline-message>"); ok {
		var msg outboxsvc.SessionMessage
		m.must(json.Unmarshal([]byte(strings.TrimSuffix(body, "</clawdline-message>")), &msg))
		if terminal != w2Target || msg.Kind != "session_message" {
			return fmt.Errorf("unexpected message envelope for %s: %+v", terminal, msg)
		}
		m.messages[m.messageSlot(msg.Body)].writes++
	}
	if body, ok := strings.CutPrefix(text, "<clawdline-notice>"); ok {
		m.observeNotice(terminal, strings.TrimSuffix(body, "</clawdline-notice>"))
	}
	return nil
}

func (m *brokerMachine) observeNotice(terminal, body string) {
	m.t.Helper()
	var wire struct {
		Task     outboxsvc.NoticeTask `json:"task"`
		TaskID   string               `json:"task_id"`
		NoticeID string               `json:"notice_id"`
	}
	m.must(json.Unmarshal([]byte(body), &wire))
	for i := range m.tasks {
		if id := machineID('c', i); wire.Task.ID != id && wire.TaskID != id {
			continue
		}
		s := &m.tasks[i]
		if s.noticeID != wire.NoticeID || !s.acked.IsZero() || terminal != fmt.Sprintf("%%%d", 10+i) {
			m.t.Fatalf("completion envelope %+v for terminal %s contradicts %+v", wire, terminal, s)
		}
		s.sends++
		return
	}
}

func (m *brokerMachine) pump() {
	m.t.Helper()
	want, deadLetters := 0, 0
	for i := range m.tasks {
		s := &m.tasks[i]
		if s.due.IsZero() || m.now.Before(s.due) {
			continue
		}
		if s.deliveries == brokerstate.AttemptLimit {
			s.due = time.Time{}
			deadLetters++
			continue
		}
		want++
		s.deliveries++
		if s.firstSend.IsZero() {
			s.firstSend = m.now
		}
		s.due = m.now.Add(brokerstate.AckWaitDelay(s.deliveries))
	}
	got := m.broker.Beat.PumpNotices(m.ctx)
	m.pushes.wait(m.t, deadLetters)
	m.deadLetters += deadLetters
	if got != want {
		m.t.Fatalf("notice pump delivered %d, want %d", got, want)
	}
}

func (m *brokerMachine) ack(slot int, wrong bool) {
	m.t.Helper()
	s := &m.tasks[slot]
	if s.noticeID == "" {
		return
	}
	noticeID := s.noticeID
	if wrong {
		noticeID = machineID('f', slot)
	}
	changed, err := m.broker.Beat.Acknowledge(m.ctx, machineID('c', slot), noticeID)
	if wrong {
		m.code(err, "completion_notice_mismatch")
		return
	}
	m.must(err)
	if changed != s.acked.IsZero() {
		m.t.Fatalf("ACK changed=%v for model %+v", changed, s)
	}
	if changed {
		s.acked, s.due = m.now, time.Time{}
	}
}

func (m *brokerMachine) checkNotice(r brokerstate.Record, want *machineTask) {
	m.t.Helper()
	if want.noticeID == "" {
		if r.Notice != nil {
			m.t.Fatalf("active task %s has completion notice %+v", r.ID, r.Notice)
		}
		return
	}
	state := model.NoticePending
	switch {
	case !want.acked.IsZero():
		state = model.NoticeAcknowledged
	case want.due.IsZero():
		state = model.NoticeDeadLetter
	case want.deliveries > 0:
		state = model.NoticeDelivered
	}
	n := r.Notice
	if n == nil || n.ID != want.noticeID || n.State != state || !n.AcknowledgedAt.Equal(want.acked) ||
		!n.ObservedAt.Equal(want.acked) || !n.DeliveredAt.Equal(want.firstSend) ||
		!n.NextRetryAt.Equal(want.due) || n.Attempts != want.deliveries || want.sends != want.deliveries {
		m.t.Fatalf("task %s durable notice %+v, model %+v", r.ID, n, want)
	}
}
