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
	active := c.turnID != ""
	if active && c.agent == pa.Grok {
		c.applyGrokUsageLocked(p.SessionID, p.Meta)
	}
	c.mu.Unlock()
	if !active {
		return nil
	}
	if p.Update.SessionUpdate == "tool_call" {
		c.mu.Lock()
		c.segmentClosed, c.toolSinceText = true, true
		c.mu.Unlock()
		return c.traceUpdate(p.Update.nativeTraceUpdate)
	}
	if p.Update.SessionUpdate != "agent_message_chunk" {
		if p.Update.SessionUpdate == "agent_thought_chunk" || p.Update.SessionUpdate == "plan" {
			c.mu.Lock()
			c.segmentClosed = true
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
		if p.Update.MessageID != "" && c.messageID != "" && p.Update.MessageID != c.messageID {
			c.segmentClosed = true
			c.traceSegment = pa.Trace{}
		}
		if p.Update.MessageID != "" {
			c.messageID = p.Update.MessageID
		}
		if c.segmentClosed {
			c.traceSegment = pa.Trace{}
			c.closeSegment()
			if strings.TrimSpace(c.partial) != "" {
				c.partial += "\n\n"
			}
			c.segmentStart = len(c.partial)
		}
		if c.toolSinceText {
			c.answerStart, c.toolSinceText = c.segmentStart, false
		}
		c.partial += content.Text
		c.mu.Unlock()
		return c.traceUpdate(p.Update.nativeTraceUpdate)
	}
	return nil
}
