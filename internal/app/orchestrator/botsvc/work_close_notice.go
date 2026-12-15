package botsvc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/sainteye/clawdline/internal/app/orchestrator/outboxsvc"
	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

type CloseNoticeJournal interface {
	LatestEvents(context.Context, string, []string) (map[string]ledger.Event, error)
	AppendWithEffects(context.Context, ledger.Event, ...ledger.Effect) ([]int64, error)
}

const EffectWorkCloseBlocked = "bot.work.auto_close_blocked"
const EventWorkCloseRefused = "session.auto_close_refused"
const eventWorkCloseResolved = "session.auto_close_resolved"

// ActionableWorkCloseBlocker identifies the few close blockers a person can
// resolve. Other close refusals are still recorded for diagnosis.
func ActionableWorkCloseBlocker(code string) bool {
	switch code {
	case "work_checkout_dirty", "work_acceptance_pending", "work_commit_not_on_target":
		return true
	default:
		return false
	}
}

// VisibleCode is the current state published to the work card.
func (d WorkCloseBlocked) VisibleCode() string {
	if ActionableWorkCloseBlocker(d.Code) {
		return d.Code
	}
	return ""
}

// LatestWorkCloseNotice is the current close observation for a terminal. Read
// it when applying the effect so delayed deliveries cannot revive stale cards.
func LatestWorkCloseNotice(ctx context.Context, journal CloseNoticeJournal, terminal string) (WorkCloseBlocked, error) {
	refused, err := journal.LatestEvents(ctx, EventWorkCloseRefused, []string{terminal})
	if err != nil {
		return WorkCloseBlocked{}, err
	}
	event := refused[terminal]
	resolved, err := journal.LatestEvents(ctx, eventWorkCloseResolved, []string{terminal})
	if err != nil {
		return WorkCloseBlocked{}, err
	}
	if resolved[terminal].Seq > event.Seq {
		event = resolved[terminal]
	}
	var previous WorkCloseBlocked
	if event.Seq != 0 {
		err = json.Unmarshal(event.Payload, &previous)
	}
	return previous, err
}

// RecordWorkCloseBlocked keeps the observation and its optional projection
// change together. An empty code records successful closure.
func RecordWorkCloseBlocked(ctx context.Context, journal CloseNoticeJournal, now func() time.Time, terminal, conversation, reportID, code string, link pa.WorkLink) error {
	previous, err := LatestWorkCloseNotice(ctx, journal, terminal)
	if err != nil {
		return err
	}
	sameWork := previous.Link.ID == link.ID && previous.Conversation == conversation
	if sameWork && previous.ReportID == reportID && previous.Code == code {
		return nil
	}
	if code == "" && !sameWork {
		return nil
	}
	d := WorkCloseBlocked{ID: uuid.NewString(), Link: link, Terminal: terminal, Conversation: conversation, ReportID: reportID, Code: code, At: now()}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	kind := EventWorkCloseRefused
	if code == "" {
		kind = eventWorkCloseResolved
	}
	var effects []ledger.Effect
	if link.Fence.Key.BotID != "" && (ActionableWorkCloseBlocker(code) || sameWork && ActionableWorkCloseBlocker(previous.Code)) {
		effects = append(effects, ledger.Effect{Kind: EffectWorkCloseBlocked, Subject: link.ID, Payload: raw})
	}
	_, err = journal.AppendWithEffects(ctx, ledger.Event{Kind: kind, Subject: terminal, Payload: raw}, effects...)
	return err
}

// ResolveWorkCloseNotice clears a card when a dispatcher closes a Session.
func ResolveWorkCloseNotice(ctx context.Context, journal CloseNoticeJournal, now func() time.Time, terminal, workID, conversation string) error {
	previous, err := LatestWorkCloseNotice(ctx, journal, terminal)
	if err != nil || previous.Link.ID != workID || previous.Conversation != conversation || previous.Code == "" {
		return err
	}
	return RecordWorkCloseBlocked(ctx, journal, now, terminal, conversation, previous.ReportID, "", previous.Link)
}

func RunWorkCloseBlocked[R any](ctx context.Context, b *Service[R], now func() time.Time, e ledger.Effect) outboxsvc.Result {
	var d WorkCloseBlocked
	if json.Unmarshal(e.Payload, &d) != nil || d.ID == "" || d.Link.ID != e.Subject {
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "work_close_blocker_unreadable"}
	}
	var err error
	if workCloseBlocked := b.WorkCloseBlockedSink(); workCloseBlocked == nil {
		err = errors.New("Bot work close notice host is unavailable")
	} else {
		err = workCloseBlocked(HostContext(ctx), d)
	}
	switch {
	case err == nil:
		return outboxsvc.Result{State: ledger.EffectDone, Outcome: "bot_work_close_blocker_told"}
	case AssistantWorkRefused(pa.Code(err)) || now().Sub(d.At) >= pa.CompletionWakeRetryWindow:
		return outboxsvc.Result{State: ledger.EffectFailed, Outcome: "bot_work_close_blocker_undelivered"}
	default:
		return outboxsvc.Result{DeferErr: err}
	}
}
