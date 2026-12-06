package antigravityprocess

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/sainteye/clawdline/internal/adapters/acprpc"
	"github.com/sainteye/clawdline/internal/adapters/antigravityacp"
)

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.callAccepted(ctx, method, params, nil, nil)
}

func (c *Client) callAccepted(ctx context.Context, method string, params any, before func() error, written func()) (json.RawMessage, error) {
	return c.exchange(ctx, method, params, before, written, c.opts.CallTimeout)
}

// responseTimeout is zero for model turns: processing and waiting for the
// person are not stalled control RPCs. Caller and process cancellation still
// terminate the turn; every actual pipe write keeps its own timeout.
func (c *Client) exchange(ctx context.Context, method string, params any, before func() error, written func(), responseTimeout time.Duration) (json.RawMessage, error) {
	if ctx == nil {
		return nil, failure("invalid_context", NotWritten)
	}
	select {
	case <-c.done:
		return nil, failure("closed", NotWritten)
	default:
	}
	if ctx.Err() != nil {
		return nil, failure("cancelled", NotWritten)
	}
	c.sequence++
	id := strconv.FormatUint(c.sequence, 10)
	defer func() {
		c.stateMu.Lock()
		if c.pendingResponseID == id {
			c.pendingResponseID = ""
		}
		if method == "session/prompt" && c.activePrompt == id {
			c.activePrompt = ""
		}
		c.stateMu.Unlock()
	}()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": method, "params": params})
	if len(b) > c.opts.MaxFrameBytes {
		return nil, failure("frame_too_large", NotWritten)
	}
	var callCtx context.Context
	var cancel context.CancelFunc
	if responseTimeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, responseTimeout)
	} else {
		callCtx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	var attempted atomic.Bool
	type reply struct {
		raw json.RawMessage
		err error
	}
	finished := make(chan reply)
	go func() {
		var r reply
		c.writeMu.Lock()
		if callCtx.Err() != nil {
			c.writeMu.Unlock()
			finished <- reply{err: failure("cancelled", NotWritten)}
			return
		}
		if before != nil {
			if err := before(); err != nil {
				c.writeMu.Unlock()
				finished <- reply{err: acprpc.WrapBeforeWrite(err)}
				return
			}
		}
		attempted.Store(true)
		metadata := false
		c.stateMu.Lock()
		c.pendingResponseID = id
		if method == "session/prompt" {
			c.activePrompt = id
			metadata = c.usage != nil
		}
		c.stateMu.Unlock()
		c.requestStarted(id, method, metadata)
		writeErr := c.writeUnlocked(b)
		c.writeMu.Unlock()
		if writeErr != nil {
			r.err = failure("write_failed", Uncertain)
		} else {
			if written != nil {
				written()
			}
			select {
			case frame := <-c.responses:
				r.raw, r.err = response(frame, id)
				if r.err == nil || isRPCError(r.err) {
					c.observe("in", "applied", frame, 0)
				}
				c.requestSettled(id, r.raw, r.err)
			case <-c.done:
				c.stateMu.Lock()
				e := *c.terminal
				c.stateMu.Unlock()
				e.Delivery = Uncertain
				r.err = &e
			case <-callCtx.Done():
				r.err = failure("cancelled", Uncertain)
			}
		}
		finished <- r
	}()
	select {
	case r := <-finished:
		if e, ok := r.err.(*Error); ok && e.Code != "rpc_error" {
			c.shutdown(e)
		}
		return r.raw, r.err
	case <-callCtx.Done():
		c.shutdown(failure("cancelled", Uncertain))
		<-finished // pipe close + group kill unblocks a stalled write
		delivery := NotWritten
		if attempted.Load() {
			delivery = Uncertain
		}
		return nil, failure("cancelled", delivery)
	}
}

func (c *Client) write(b []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.writeUnlocked(b)
}

func (c *Client) writeUnlocked(b []byte) error {
	// Only a blocked write consumes this budget, never model or human time.
	timer := time.AfterFunc(c.opts.CallTimeout, func() { c.shutdown(failure("write_failed", Uncertain)) })
	defer timer.Stop()
	c.observe("out", "write_started", b, 0)
	n, err := acprpc.WriteLine(c.in, b)
	stage := "written"
	if err != nil {
		stage = "write_failed"
	}
	c.observe("out", stage, b, n)
	return err
}

func (c *Client) readLoop() {
	defer close(c.readDone)
	reader := newFrameReader(c.out, c.opts.MaxFrameBytes)
	var readErr error
	for {
		raw, err := reader.next()
		if err != nil {
			readErr = err
			break
		}
		frame := append(json.RawMessage(nil), raw...)
		c.observe("in", "received", frame, 0)
		m, err := object(frame)
		if err != nil || !equalString(m["jsonrpc"], "2.0") {
			c.shutdown(failure("invalid_frame", Uncertain))
			return
		}
		if method, exists := m["method"]; exists {
			if _, ok := m["result"]; ok {
				c.shutdown(failure("invalid_frame", Uncertain))
				return
			}
			if _, ok := m["error"]; ok {
				c.shutdown(failure("invalid_frame", Uncertain))
				return
			}
			if id, request := m["id"]; request {
				if !validID(id) {
					c.shutdown(failure("invalid_id", Uncertain))
					return
				}
				var reply map[string]any
				if equalString(method, "session/request_permission") {
					if c.permission(frame) {
						c.observe("in", "applied", frame, 0)
						continue
					}
					reply = map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}}
				} else {
					reply = map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": -32601, "message": "Unsupported client request"}}
				}
				b, _ := json.Marshal(reply)
				if len(b) > c.opts.MaxFrameBytes {
					c.shutdown(failure("frame_too_large", Uncertain))
					return
				}
				err := c.write(b)
				if err != nil {
					c.shutdown(failure("write_failed", Uncertain))
					return
				}
			} else if err := c.notification(method, m["params"], frame); err != nil {
				c.shutdown(err)
				return
			}
			c.observe("in", "applied", frame, 0)
			continue
		}
		if skipped, err := c.routeGrokResponse(frame, m); err != nil {
			c.shutdown(err)
			return
		} else if skipped {
			continue
		}
		// Retire the matching transport registration before the caller wakes:
		// a following orphan must not wait for the next caller on responses.
		c.stateMu.Lock()
		if string(bytes.TrimSpace(m["id"])) == c.pendingResponseID {
			c.pendingResponseID = ""
		}
		c.stateMu.Unlock()
		// The reply is the metadata boundary. Clear it here in wire order,
		// before handing the response to the waiting caller.
		c.observeConfig(m["result"])
		c.stateMu.Lock()
		if c.usage != nil {
			c.usage.active = false
		}
		apply, expected := c.configResult, c.configResultID
		c.stateMu.Unlock()
		if apply != nil {
			if result, err := response(frame, expected); err == nil {
				if err := apply(result); err != nil {
					c.shutdown(failure("invalid_config_result", Acknowledged))
					return
				}
			}
		}
		select {
		case c.responses <- frame:
		case <-c.done:
			return
		}
	}
	code := "eof"
	if readErr != io.EOF {
		code = "read_failed"
		if readErr == errFrameTooLong {
			code = "frame_too_large"
		}
	}
	c.shutdown(failure(code, Uncertain))
}

func (c *Client) permission(frame json.RawMessage) bool {
	if c.opts.OnPermission == nil {
		return false
	}
	offer, err := antigravityacp.DecodePermission(frame, rand.Text(), c.SessionID())
	if err != nil {
		return false
	}
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	p := &PermissionRequest{Offer: offer, Revision: rand.Text(), ctx: ctx, client: c, done: make(chan struct{})}
	c.stateMu.Lock()
	c.activePermission = p
	c.stateMu.Unlock()
	c.permissionPhase(true)
	defer func() {
		c.stateMu.Lock()
		if c.activePermission == p {
			c.activePermission = nil
		}
		c.stateMu.Unlock()
		c.permissionPhase(false)
	}()
	if err := c.opts.OnPermission(ctx, p); err != nil {
		_ = p.Cancel(ctx, nil)
		return true
	}
	select {
	case <-p.done:
	case <-ctx.Done():
		c.shutdown(failure("cancelled", Uncertain))
	}
	return true
}

func response(frame []byte, expectedID string) (json.RawMessage, error) {
	r, rpcErr, err := acprpc.ParseStrictResponse(frame, expectedID)
	if err != nil {
		if errors.Is(err, acprpc.ErrUnexpectedID) {
			return nil, failure("unexpected_id", Uncertain)
		}
		return nil, failure("invalid_response", Uncertain)
	}
	if rpcErr != nil {
		return nil, &Error{Code: "rpc_error", RPCCode: int64(rpcErr.Code), Delivery: Acknowledged}
	}
	return r, nil
}

// object rejects duplicate direct keys, including escaped aliases. Nested
// security objects are parsed independently; normalized payloads belong to owner.
func object(raw []byte) (map[string]json.RawMessage, error) {
	m, err := acprpc.ParseStrictObject(raw)
	if err != nil {
		return nil, failure("invalid_frame", Uncertain)
	}
	return m, nil
}

func equalString(raw []byte, want string) bool { return acprpc.EqualString(raw, want) }
func validID(raw []byte) bool                  { return acprpc.ValidID(raw) }
