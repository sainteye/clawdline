package projectassistantacp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/acprpc"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (c *Client) fail(err error) {
	err = acprpc.StripBeforeWrite(err)
	c.life.stop.Do(func() {
		c.mu.Lock()
		c.session.failure = err
		c.perms.sealed = true
		c.perms.pending = make(map[string]nativePermission)
		c.queue.Close()
		c.mu.Unlock()
		c.life.cancel()
		c.pending.FailAll(err)
	})
}

func (c *Client) write(ctx context.Context, f frame) error {
	return c.writeWhen(ctx, f, nil)
}

func (c *Client) writeWhen(ctx context.Context, f frame, before func() error) error {
	b, err := acprpc.MarshalLine(f)
	if err != nil {
		return acprpc.WrapBeforeWrite(err)
	}
	err = c.p.writeWhen(ctx, b, before)
	if err != nil && !acprpc.IsBeforeWrite(err) {
		c.fail(err)
	}
	return err
}

func raw(v any) json.RawMessage { return acprpc.MarshalRaw(v) }

func (c *Client) begin(ctx context.Context, method string, params any) (*pendingRPC, error) {
	return c.beginChecked(ctx, method, params, nil)
}

func (c *Client) beginChecked(ctx context.Context, method string, params any, before func() error) (*pendingRPC, error) {
	c.mu.Lock()
	if c.session.failure != nil {
		err := c.session.failure
		c.mu.Unlock()
		return nil, acprpc.WrapBeforeWrite(err)
	}
	// Control replies bypass the event sink, as Codync's reader resolves RPC
	// waiters directly. Prompt completion and load replay retain a barrier so
	// prior messages cannot race final text or become a new turn's history.
	entry, err := c.pending.Register(pendingMeta{
		ordered:  method == "session/prompt" || method == "session/load",
		steering: method == "_session/steering",
	})
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if method == "session/prompt" {
		c.turn.promptID = entry.ID
	}
	c.mu.Unlock()
	if err := c.writeWhen(ctx, frame{ID: json.RawMessage(entry.ID), Method: method, Params: raw(params)}, before); err != nil {
		c.mu.Lock()
		c.removePending(entry.ID)
		if method == "session/prompt" && c.turn.promptID == entry.ID {
			c.turn.promptID = ""
		}
		c.mu.Unlock()
		return nil, err
	}
	return &pendingRPC{c: c, entry: entry}, nil
}

// removePending holds c.mu. Native response correlation does not consume an
// owned HTTP tool handler slot.
func (c *Client) removePending(id string) { c.pending.Remove(id) }

type pendingRPC struct {
	c     *Client
	entry acprpc.PendingEntry[pendingMeta]
}

// The caller owns the prompt lifetime. A control RPC has one shorter
// deadline covering both its write and its response.
func (p *pendingRPC) waitResult(ctx context.Context) (json.RawMessage, error) {
	resp, outcome := p.c.pending.Wait(ctx, p.entry)
	switch outcome {
	case acprpc.WaitResolved:
		return resp.Value, resp.Err
	case acprpc.WaitContextDone:
		p.c.mu.Lock()
		waiting := p.entry.ID == p.c.turn.promptID && len(p.c.perms.pending) > 0
		p.c.removePending(p.entry.ID)
		p.c.mu.Unlock()
		var cancelErr error
		if waiting {
			// The prompt context can no longer write. Use one bounded cleanup
			// attempt to release the agent's permission RPC before closing it.
			cleanup, cancel := context.WithTimeout(context.Background(), p.c.l.WriteTimeout)
			cancelErr = p.c.cancelPrompt(cleanup, p.entry.ID)
			cancel()
		}
		// Keep the effect unknown while retaining the runtime's distinction
		// between an expired turn deadline and an explicit cancellation. Strip
		// any before-write marker from cancelErr so neither this written RPC nor
		// sibling in-flight requests treat the transport failure as unexecuted.
		err := errors.Join(refusal(pa.ExecutionEffectUnknown, "rpc_timeout"), ctx.Err(), acprpc.StripBeforeWrite(cancelErr))
		p.c.fail(err)
		return nil, err
	default:
		// A terminal reply already received before EOF/Close wins over the
		// later transport failure inside PendingTable.Wait. No request is ever
		// sent again here.
		return nil, p.c.err()
	}
}

func (c *Client) err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session.failure != nil {
		return c.session.failure
	}
	return refusal(pa.ExecutionEffectUnknown, "acp_closed")
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, c.l.RPCTimeout)
	defer cancel()
	p, err := c.begin(ctx, method, params)
	if err != nil {
		return nil, err
	}
	return p.waitResult(ctx)
}

func (c *Client) read() {
	// Codync reads complete ACP lines and deliberately has no incoming count
	// ceiling: session/load may replay history before its response. Host-owned
	// RPC slots, native permissions, write deadlines and cleanup still apply.
	reader := acprpc.NewLineReader(c.p.stdout)
	for {
		f, readErr := reader.ReadFrame()
		if readErr != nil {
			field := "acp_read"
			switch {
			case errors.Is(readErr, io.EOF):
				field = "acp_eof"
			case errors.Is(readErr, acprpc.ErrInvalidFrame):
				field = "acp_frame"
			}
			c.enqueue(incoming{err: refusal(pa.ExecutionEffectUnknown, field)})
			return
		}
		if f.Method != "" {
			if !c.enqueue(incoming{f: f}) {
				return
			}
			continue
		}
		if len(f.ID) == 0 {
			c.enqueue(incoming{err: refusal(pa.ExecutionEffectUnknown, "response_id")})
			return
		}
		meta, _ := c.pending.PeekMeta(string(f.ID))
		if meta.ordered {
			if !c.enqueue(incoming{f: f}) {
				return
			}
		} else {
			c.resolve(f)
		}
	}
}

func (c *Client) enqueue(item incoming) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session.failure != nil {
		return false
	}
	if item.f.Method == "session/request_permission" {
		c.perms.inbox++
	}
	return c.queue.Enqueue(item)
}

func (c *Client) resolve(f frame) {
	id := string(f.ID)
	c.mu.Lock()
	if id == c.turn.promptID {
		c.perms.sealed = true
		c.perms.pending = make(map[string]nativePermission)
	}
	c.pending.ResolveFunc(id, func(meta pendingMeta) response {
		x := response{Value: f.Result}
		if f.Error != nil {
			x.Err = providerFailure(f.Error)
			if c.agent == pa.Grok && f.Error.Code == -32003 {
				x.Err = &app.ProviderFailure{Reason: app.ProviderRateLimited, RPCCode: f.Error.Code, Cause: refusal(pa.Unsupported, "rpc_-32003")}
			}
			if meta.steering && c.caps.adapterVersion == CodexAdapterVersion && codexSteerImageRefusal(f.Error) {
				x.Err = errSteerImagesUnsupported
			}
		}
		return x
	})
	c.mu.Unlock()
}

func (c *Client) consume() {
	defer close(c.life.workerDone)
	for {
		item, ok := c.queue.Dequeue()
		if !ok {
			return
		}
		// Recheck terminal failure under Client.mu after dequeue so a frame
		// dequeued concurrently with fail() is never dispatched or answered.
		c.mu.Lock()
		failed := c.session.failure != nil
		c.mu.Unlock()
		if failed {
			return
		}
		if item.err != nil {
			c.fail(item.err)
			return
		}
		f := item.f
		if f.Method == "" {
			c.resolve(f)
			continue
		}
		err := c.handle(f)
		if f.Method == "session/request_permission" {
			c.mu.Lock()
			c.perms.inbox--
			c.mu.Unlock()
		}
		if err != nil {
			if len(f.ID) > 0 {
				_ = c.write(c.life.ctx, frame{ID: f.ID, Error: &rpcError{Code: -32603, Message: string(pa.Code(err))}})
			}
			c.fail(err)
			return
		}
	}
}

func (c *Client) eventID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.session.sequence++
	return strconv.FormatUint(c.session.sequence, 10)
}

func (c *Client) event(id string) app.ProtocolEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return app.ProtocolEvent{ID: id, Fence: c.fence, TurnID: c.turn.id}
}

func (c *Client) handle(f frame) error {
	switch f.Method {
	case "session/update":
		return c.handleSessionUpdate(f.Params)
	case "session/request_permission":
		return c.handlePermission(f)
	case "clawdline/send_message":
		return c.handleSendMessage(f)
	default:
		// No host filesystem, terminal, browser or arbitrary MCP execution is
		// granted by the client. Native tool enforcement is a separate admission.
		if len(f.ID) > 0 {
			return c.write(c.life.ctx, frame{ID: f.ID, Error: &rpcError{Code: -32601, Message: "method unavailable"}})
		}
		return nil
	}
}

func withLifecycleCancel(ctx, life context.Context) (context.Context, func()) {
	if life == nil {
		return ctx, func() {}
	}
	derived, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(life, cancel)
	return derived, func() {
		stop()
		cancel()
	}
}

func (c *Client) Answer(ctx context.Context, nativeID, optionID string) error {
	ctx, cancel := context.WithTimeout(ctx, c.l.RPCTimeout)
	defer cancel()
	c.perms.answerMu.Lock()
	defer c.perms.answerMu.Unlock()
	c.mu.Lock()
	p, ok := c.perms.pending[nativeID]
	option, exists := p.options[optionID]
	if !ok || !exists || c.perms.sealed || c.session.failure != nil || p.turnID != c.turn.id {
		c.mu.Unlock()
		return refusal(pa.NotFound, "native_permission")
	}
	deadline := c.turn.promptDeadline
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		c.mu.Unlock()
		return refusal(pa.Expired, "native_permission")
	}
	// As in Codync, an always option hands the agent the rule it defines.
	if option.Kind != pa.AllowOnce && option.Kind != pa.RejectOnce && option.Kind != pa.AllowAlways && option.Kind != pa.RejectAlways {
		c.mu.Unlock()
		return refusal(pa.Invalid, "native_permission")
	}
	delete(c.perms.pending, nativeID)
	c.mu.Unlock()
	if !deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	writeCtx, stopLife := withLifecycleCancel(ctx, c.life.ctx)
	defer stopLife()
	return c.write(writeCtx, frame{ID: p.id, Result: raw(map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": optionID}})})
}

func (c *Client) Cancel(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.l.CleanupTimeout)
	defer cancel()
	return c.cancelPrompt(ctx, "")
}

func (c *Client) cancelPrompt(ctx context.Context, waitingPromptID string) error {
	c.perms.answerMu.Lock()
	defer c.perms.answerMu.Unlock()
	c.mu.Lock()
	// A prompt reply seals permission offers. An explicit cancellation can still retire the context.
	if c.session.failure != nil || c.session.cancelled ||
		(waitingPromptID != "" && (c.perms.sealed || c.turn.promptID != waitingPromptID || len(c.perms.pending) == 0)) {
		err := c.session.failure
		c.mu.Unlock()
		return err
	}
	c.perms.sealed, c.session.cancelled = true, true
	permissions := c.perms.pending
	c.perms.pending = make(map[string]nativePermission)
	sid := c.session.id
	c.mu.Unlock()
	writeCtx, stopLife := withLifecycleCancel(ctx, c.life.ctx)
	defer stopLife()
	for _, p := range permissions {
		if err := c.write(writeCtx, frame{ID: p.id, Result: raw(map[string]any{"outcome": map[string]string{"outcome": "cancelled"}})}); err != nil {
			return err
		}
	}
	return c.write(writeCtx, frame{Method: "session/cancel", Params: raw(map[string]string{"sessionId": sid})})
}

func (c *Client) Close(ctx context.Context) error {
	cleanup, cancel := context.WithTimeout(ctx, c.l.CleanupTimeout)
	defer cancel()
	// Cancel client lifecycle before locking answerMu so a blocked Answer or
	// Cancel write is interrupted immediately instead of stalling Close.
	c.fail(refusal(pa.ExecutionEffectUnknown, "closed"))
	c.perms.answerMu.Lock()
	defer c.perms.answerMu.Unlock()
	c.closeSteerHook()
	err := c.mcp.revoke(cleanup)
	err = errors.Join(err, c.p.Close(cleanup))
	if !waitOwnedDone(cleanup, c.life.workerDone) {
		err = errors.Join(err, refusal(pa.ExecutionEffectUnknown, "incoming_cleanup"))
	}
	if err == nil && c.caps.extensionFiles != "" {
		if os.RemoveAll(c.caps.extensionFiles) != nil {
			return refusal(pa.ExecutionEffectUnknown, "skill_cleanup")
		}
		c.caps.extensionFiles = ""
	}
	return err
}
