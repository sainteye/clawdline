package projectassistantacp

import (
	"encoding/json"
	"strings"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

func (c *Client) handleSessionUpdate(params json.RawMessage) error {
	var p struct {
		SessionID string          `json:"sessionId"`
		Meta      json.RawMessage `json:"_meta"`
		Update    struct {
			nativeTraceUpdate
			MessageID    string          `json:"messageId"`
			Commands     json.RawMessage `json:"availableCommands"`
			Used         json.RawMessage `json:"used"`
			Size         json.RawMessage `json:"size"`
			CompactionID string          `json:"compactionId"`
		} `json:"update"`
	}
	if json.Unmarshal(params, &p) != nil {
		return refusal(pa.Invalid, "update")
	}
	// Antigravity can send its opening usage before session/new binds the ID.
	// NativeContext only exposes the sample once the response confirms that ID.
	if p.Update.SessionUpdate == "usage_update" {
		return c.updateNativeContext(p.SessionID, p.Update.SessionUpdate, nil, p.Update.Used, p.Update.Size)
	}
	if (c.agent == pa.Grok || c.agent == pa.Gemini) && c.SessionID() == "" {
		return nil
	}
	if p.Update.SessionUpdate == "available_commands_update" {
		return c.updateNativeContext(p.SessionID, p.Update.SessionUpdate, p.Update.Commands, nil, nil)
	}
	if p.Update.SessionUpdate == "compaction_update" {
		return c.updateNativeCompaction(p.SessionID, p.Update.CompactionID, p.Update.Status)
	}
	if p.Update.SessionUpdate == "config_option_update" {
		return c.updateObservedModel(p.SessionID, params)
	}
	if p.SessionID != c.SessionID() {
		return refusal(pa.StaleGeneration, "native_session")
	}
	c.mu.Lock()
	active := c.turn.id != ""
	if active && c.agent == pa.Grok {
		c.applyGrokUsageLocked(p.SessionID, p.Meta)
	}
	c.mu.Unlock()
	if !active {
		return nil
	}
	if p.Update.SessionUpdate == "tool_call" {
		c.mu.Lock()
		c.turn.segmentClosed, c.turn.toolSinceText, c.turn.toolObserved = true, true, true
		c.mu.Unlock()
		return c.traceUpdate(p.Update.nativeTraceUpdate)
	}
	if p.Update.SessionUpdate == "tool_call_update" {
		c.mu.Lock()
		c.turn.toolObserved = true
		c.mu.Unlock()
		return c.traceUpdate(p.Update.nativeTraceUpdate)
	}
	if p.Update.SessionUpdate != "agent_message_chunk" {
		if p.Update.SessionUpdate == "agent_thought_chunk" || p.Update.SessionUpdate == "plan" {
			c.mu.Lock()
			c.turn.segmentClosed = true
			c.mu.Unlock()
		}
		return c.traceUpdate(p.Update.nativeTraceUpdate)
	}
	var content struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(p.Update.Content, &content); err != nil {
		return refusal(pa.Invalid, "update")
	}
	if content.Type == "text" {
		c.mu.Lock()
		if p.Update.MessageID != "" && c.turn.messageID != "" && p.Update.MessageID != c.turn.messageID {
			c.turn.segmentClosed = true
			c.turn.traceSegment = pa.Trace{}
		}
		if p.Update.MessageID != "" {
			c.turn.messageID = p.Update.MessageID
		}
		if c.turn.segmentClosed {
			c.turn.traceSegment = pa.Trace{}
			c.turn.closeSegment()
			if strings.TrimSpace(c.turn.partial) != "" {
				c.turn.partial += "\n\n"
			}
			c.turn.segmentStart = len(c.turn.partial)
		}
		if c.turn.toolSinceText {
			c.turn.answerStart, c.turn.toolSinceText = c.turn.segmentStart, false
		}
		c.turn.partial += content.Text
		c.mu.Unlock()
		return c.traceUpdate(p.Update.nativeTraceUpdate)
	}
	return nil
}
