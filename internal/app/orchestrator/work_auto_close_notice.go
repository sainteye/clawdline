package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/sainteye/clawdline/internal/domain/ledger"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"

	"github.com/google/uuid"
)

const effectWorkCloseBlocked = "bot.work.auto_close_blocked"
const eventWorkCloseRefused = "session.auto_close_refused"

type WorkCloseBlocked struct {
	ID           string      `json:"id"`
	Link         pa.WorkLink `json:"link"`
	Conversation string      `json:"conversation"`
	Code         string      `json:"reason"`
	At           time.Time   `json:"at"`
}

func init() {
	effectHandlers[effectWorkCloseBlocked] = effectHandler{idempotent: true, run: runWorkCloseBlocked}
}

// RecordWorkCloseBlocked keeps the refusal and its Bot notice together. The
// sweep is the sole writer. A repeated diagnosis has a stable message ID even
// if another blocker was observed in between or the daemon restarted.
func (b *Broker) RecordWorkCloseBlocked(ctx context.Context, terminal, conversation, reportID, code string, link pa.WorkLink) error {
	id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(link.ID+"\x00"+conversation+"\x00"+reportID+"\x00"+code)).String()
	events, err := b.Store.LatestEvents(ctx, eventWorkCloseRefused, []string{terminal})
	if err != nil {
		return err
	}
	var previous WorkCloseBlocked
	if json.Unmarshal(events[terminal].Payload, &previous) == nil && previous.ID == id {
		return nil
	}
	d := WorkCloseBlocked{ID: id, Link: link, Conversation: conversation, Code: code, At: b.now()}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	var effects []ledger.Effect
	if link.Fence.Key.BotID != "" && link.CloseBlocker != code {
		effects = append(effects, ledger.Effect{Kind: effectWorkCloseBlocked, Subject: link.ID, Payload: raw})
	}
	_, err = b.Store.AppendWithEffects(ctx, ledger.Event{Kind: eventWorkCloseRefused, Subject: terminal, Payload: raw}, effects...)
	return err
}

func runWorkCloseBlocked(ctx context.Context, b *Broker, e ledger.Effect) effectResult {
	var d WorkCloseBlocked
	if json.Unmarshal(e.Payload, &d) != nil || d.ID == "" || d.Link.ID != e.Subject {
		return effectResult{state: ledger.EffectFailed, outcome: "work_close_blocker_unreadable"}
	}
	var err error
	if workCloseBlocked := b.workCloseBlockedSink(); workCloseBlocked == nil {
		err = errors.New("Bot work close notice host is unavailable")
	} else {
		err = workCloseBlocked(HostContext(ctx), d)
	}
	switch {
	case err == nil:
		return effectResult{state: ledger.EffectDone, outcome: "bot_work_close_blocker_told"}
	case AssistantWorkRefused(pa.Code(err)) || b.now().Sub(d.At) >= pa.CompletionWakeRetryWindow:
		return effectResult{state: ledger.EffectFailed, outcome: "bot_work_close_blocker_undelivered"}
	default:
		return effectResult{deferErr: err}
	}
}
