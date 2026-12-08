package projectassistantacp

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/sainteye/clawdline/internal/adapters/antigravity"
	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var _ app.HookSteeringSession = (*Client)(nil)

func geminiSteerHelper() string {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) {
		return ""
	}
	if canonical, err := filepath.EvalSymlinks(exe); err == nil && filepath.IsAbs(canonical) {
		return canonical
	}
	return exe
}

func (c *Client) enableHookSteering() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.caps.steering || c.steer.server == nil {
		return
	}
	c.caps.steering = true
	c.caps.imageSteering = false
	c.caps.hookSteering = true
}

func (c *Client) UsesHookSteering() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps.hookSteering
}

func (c *Client) SetSteerPuller(fn func(context.Context) ([]app.PromptRequest, error)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.steer.puller = fn
}

func (c *Client) closeSteerHook() {
	c.mu.Lock()
	srv := c.steer.server
	hooksPath := c.steer.hooksPath
	c.steer.server = nil
	c.steer.hooksPath = ""
	c.steer.puller = nil
	c.caps.hookSteering = false
	c.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
	if hooksPath != "" {
		_ = os.Remove(hooksPath)
	}
}

func (c *Client) handleHookSteer(ctx context.Context, req antigravity.SteerHookRequest) ([]string, error) {
	c.mu.Lock()
	enabled := c.caps.hookSteering
	sid := c.session.id
	turnID := c.turn.id
	puller := c.steer.puller
	peerCheck := c.steer.peer
	ownerPID := c.p.PID()
	c.mu.Unlock()
	if !enabled || sid == "" || req.ConversationID != sid || turnID == "" || puller == nil || ownerPID <= 0 {
		return nil, nil
	}
	if peerCheck == nil {
		peerCheck = antigravity.PeerBelongsToProcess
	}
	if !peerCheck(ctx, req.PeerPID, ownerPID) {
		return nil, nil
	}
	c.mu.Lock()
	steerErr := c.canSteerLocked(turnID)
	c.mu.Unlock()
	if steerErr != nil {
		return nil, nil
	}
	items, err := puller(ctx)
	if err != nil || len(items) == 0 {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if len(item.Images) > 0 {
			continue
		}
		text, err := formatHookSteerText(item)
		if err != nil || strings.TrimSpace(text) == "" {
			continue
		}
		out = append(out, text)
	}
	if len(out) > 0 {
		c.mu.Lock()
		if c.turn.id == turnID {
			c.turn.segmentClosed = true
		}
		c.mu.Unlock()
	}
	return out, nil
}

func formatHookSteerText(q app.PromptRequest) (string, error) {
	text, err := promptInputText(q)
	if err != nil {
		return "", err
	}
	if q.Quote != nil {
		if err := pa.ValidateUserMessage(q.Quote.Text); err != nil {
			return "", err
		}
		if q.Quote.MessageID == "" {
			return "", refusal(pa.Invalid, "quote_id")
		}
		text = "Referenced message (" + q.Quote.MessageID + "):\n" + q.Quote.Text + "\n\n" + text
	}
	return withReplyLanguage(text, q.ReplyLanguage), nil
}
