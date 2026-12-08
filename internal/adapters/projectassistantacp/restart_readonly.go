package projectassistantacp

import (
	"encoding/json"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (c *Client) setRestartReadOnly(v bool) {
	c.mu.Lock()
	c.caps.restartReadOnly = v
	c.mu.Unlock()
}

func (c *Client) isRestartReadOnly() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps.restartReadOnly
}

// cancelReadOnlyPermission handles a read-only refusal from the sink during a
// restart continuation (for example a permission offer with no reject option)
// without aborting the ACP session.
func (c *Client) cancelReadOnlyPermission(id string, frameID json.RawMessage, err error) (bool, error) {
	if err == nil || pa.Code(err) != pa.ReadOnly || !c.isRestartReadOnly() {
		return false, nil
	}
	c.mu.Lock()
	_, stillPending := c.perms.pending[id]
	delete(c.perms.pending, id)
	c.mu.Unlock()
	if !stillPending {
		return true, nil
	}
	return true, c.write(c.life.ctx, frame{ID: frameID, Result: raw(map[string]any{"outcome": map[string]string{"outcome": "cancelled"}})})
}

func (c *Client) handleSendMessage(f frame) error {
	var p struct {
		SessionID string `json:"sessionId"`
		ID        string `json:"messageId"`
		Text      string `json:"text"`
	}
	if len(f.ID) == 0 || json.Unmarshal(f.Params, &p) != nil || p.SessionID != c.SessionID() || p.ID == "" {
		return refusal(pa.Invalid, "send_message")
	}
	e := c.event("message-" + p.ID)
	e.Message = withoutControlTag(p.Text)
	if err := c.sink(c.life.ctx, e); err != nil {
		if c.isRestartReadOnly() && pa.Code(err) == pa.ReadOnly {
			return c.write(c.life.ctx, frame{ID: f.ID, Error: &rpcError{Code: -32603, Message: string(pa.Code(err))}})
		}
		return err
	}
	return c.write(c.life.ctx, frame{ID: f.ID, Result: raw(map[string]bool{"sent": true})})
}
