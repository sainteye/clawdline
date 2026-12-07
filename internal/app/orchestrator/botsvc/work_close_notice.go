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

// RecordWorkCloseBlocked keeps the refusal and its Bot notice together. The
// sweep is the sole writer. A repeated diagnosis has a stable message ID even
// if another blocker was observed in between or the daemon restarted.
func RecordWorkCloseBlocked(ctx context.Context, journal CloseNoticeJournal, now func() time.Time, terminal, conversation, reportID, code string, link pa.WorkLink) error {
	id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(link.ID+"\x00"+conversation+"\x00"+reportID+"\x00"+code)).String()
	events, err := journal.LatestEvents(ctx, EventWorkCloseRefused, []string{terminal})
	if err != nil {
		return err
	}
	var previous WorkCloseBlocked
	if json.Unmarshal(events[terminal].Payload, &previous) == nil && previous.ID == id {
		return nil
	}
	d := WorkCloseBlocked{ID: id, Link: link, Conversation: conversation, Code: code, At: now()}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	var effects []ledger.Effect
	if link.Fence.Key.BotID != "" && link.CloseBlocker != code {
		effects = append(effects, ledger.Effect{Kind: EffectWorkCloseBlocked, Subject: link.ID, Payload: raw})
	}
	_, err = journal.AppendWithEffects(ctx, ledger.Event{Kind: EventWorkCloseRefused, Subject: terminal, Payload: raw}, effects...)
	return err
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
