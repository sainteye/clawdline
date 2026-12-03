package antigravitysession

import (
	"time"

	"github.com/sainteye/clawdline/internal/contract"
	"github.com/sainteye/clawdline/internal/domain/session"
)

// promptTurn points at the accepted user message and latest assistant text
// inside a single live ACP turn. Stopped and restored history has no such
// observation. No additional transcript text is retained.
type promptTurn struct {
	request, reply int64
	completed      time.Time
}

func (c *conversation) resetPromptProjection() {
	c.textOrdinal, c.textIndex, c.textRole = 0, -1, ""
	c.promptTurn = promptTurn{}
}

func (c *conversation) completePromptTurn(normal bool) {
	if normal && c.storeErr == nil && c.promptTurn.reply > c.promptTurn.request {
		c.promptTurn.completed = time.Now()
	}
}

// The conversation lock covers the live references and their transcript.
func (c *conversation) startPromptTurn() {
	ordinal := c.ordinal
	if c.store == nil {
		ordinal = int64(c.omitted + len(c.entries))
	}
	c.promptTurn = promptTurn{request: ordinal}
}

func (c *conversation) notePromptReply(ordinal int64) {
	if c.promptTurn.request > 0 && c.promptTurn.completed.IsZero() && !c.replaying {
		c.promptTurn.reply = ordinal
	}
}

func (c *conversation) promptCompletion() time.Time {
	if c.hidden || c.stopping || c.busy || c.nativeTurn || c.draining || len(c.queued) != 0 ||
		len(c.activeTools) != 0 || c.watch != nil && len(c.watch.tasks) != 0 ||
		c.permission != nil && c.permission.Active() || c.uncertain || c.storeErr != nil || c.row.State != session.StateIdle || c.client == nil || c.client.Err() != nil {
		return time.Time{}
	}
	return c.promptTurn.completed
}

// PromptContext reads the two entries recorded for the current completed
// prompt. An intervening send, stop or native turn makes an older read fail.
func (h *Host) PromptContext(row session.Session) (request, reply string) {
	c, err := h.lookup(row)
	if err != nil {
		return "", ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	at := c.promptCompletion()
	if at.IsZero() || !at.Equal(row.Activity.PromptCompletedAt) || c.row.PID != row.PID {
		return "", ""
	}
	user := c.promptEntry(c.promptTurn.request)
	assistant := c.promptEntry(c.promptTurn.reply)
	if user.Role != "user" || user.Text == ContinueText || assistant.Role != "assistant" {
		return "", ""
	}
	return user.Text, assistant.Text
}

func (c *conversation) promptEntry(ordinal int64) contract.TranscriptEntry {
	if c.store != nil {
		_, entry, err := c.readEntry(ordinal, "")
		if err == nil {
			return entry
		}
	} else if i := ordinal - int64(c.omitted) - 1; i >= 0 && i < int64(len(c.entries)) {
		return c.entries[i]
	}
	return contract.TranscriptEntry{}
}
