package antigravityprocess

import (
	"context"
	"encoding/json"
)

// notification applies one provider notification in wire order. A returned
// error stops the process. A method this client does not apply is only
// recorded by the caller.
func (c *Client) notification(method, rawParams, frame json.RawMessage) *Error {
	if !equalString(method, "session/update") {
		if tasks, ok := c.grokBackgroundTasks(method, rawParams); ok && c.opts.OnBackgroundTasks != nil {
			c.opts.OnBackgroundTasks(tasks)
		}
		return nil
	}
	params, _ := object(rawParams)
	if equalString(params["sessionId"], c.SessionID()) {
		update, _ := object(params["update"])
		if equalString(update["sessionUpdate"], "config_option_update") {
			c.observeConfig(params["update"])
		}
	}
	captured, err := c.captureUsage(frame)
	if err != nil {
		return failure("update_rejected", Uncertain)
	}
	if captured || c.opts.OnUpdate == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.opts.CallTimeout)
	defer cancel()
	if c.opts.OnUpdate(ctx, frame) != nil {
		return failure("update_rejected", Uncertain)
	}
	return nil
}
