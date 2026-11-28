package projectassistantacp

import (
	"encoding/json"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/capacity"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// Native steps follow Codync's updates.rs and tool_entry.rs at 9b471897:
// consecutive text/thought chunks share a segment; each tool keeps its own
// title, status and latest nonempty output/diffs.
type nativeToolTrace struct {
	Title             string
	Status            string
	Output            string
	Diffs             []pa.PermissionDiff
	ApprovalCommand   string
	ApprovalShortened bool
}

// The supplied codex-acp 2.6 adapter streams command output through these
// existing ACP v1 metadata fields (its ToolCallRenderer.outputChunk).
type nativeTerminalOutput struct {
	Data       string `json:"data"`
	TerminalID string `json:"terminal_id"`
}

type nativePlanEntry struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

type nativeTraceUpdate struct {
	Entries       []nativePlanEntry `json:"entries"`
	SessionUpdate string            `json:"sessionUpdate"`
	ToolCallID    string            `json:"toolCallId"`
	Title         string            `json:"title"`
	Kind          string            `json:"kind"`
	RawInput      json.RawMessage   `json:"rawInput"`
	Status        string            `json:"status"`
	Content       json.RawMessage   `json:"content"`
	Meta          struct {
		Delta  *nativeTerminalOutput `json:"terminal_output_delta"`
		Output *nativeTerminalOutput `json:"terminal_output"`
	} `json:"_meta"`
}

func (c *Client) traceUpdate(u nativeTraceUpdate) error {
	category := u.SessionUpdate
	e := c.event(c.eventID())
	c.mu.Lock()
	var trace pa.Trace
	switch category {
	case "agent_message_chunk", "agent_thought_chunk":
		var block struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(u.Content, &block) != nil || block.Type != "text" || block.Text == "" {
			c.mu.Unlock()
			return nil
		}
		if c.traceSegment.Category != category || c.traceSegment.ID == "" {
			c.traceSegment = pa.Trace{ID: "segment-" + e.ID, TurnID: e.TurnID, Category: category}
		}
		trace = c.traceSegment
		trace.Text = block.Text
	case "plan":
		c.traceSegment = pa.Trace{}
		entries := u.Entries[:0]
		allComplete := true
		for _, entry := range u.Entries {
			entry.Content = strings.TrimSpace(entry.Content)
			switch entry.Status {
			case "completed", "in_progress", "pending":
			default:
				continue
			}
			if entry.Content == "" {
				continue
			}
			entries = append(entries, entry)
			allComplete = allComplete && entry.Status == "completed"
		}
		if len(entries) == 0 {
			c.mu.Unlock()
			return nil
		}
		// Plan updates replace the step in place. Adjacent narration starts a
		// separate segment so it cannot move across the plan in the transcript.
		text, err := json.Marshal(entries)
		if err != nil {
			c.mu.Unlock()
			return err
		}
		trace = pa.Trace{ID: "plan", TurnID: e.TurnID, Category: category, Text: string(text), Complete: allComplete}
	case "tool_call", "tool_call_update":
		if category == "tool_call" {
			c.traceSegment = pa.Trace{}
		}
		chunk := u.Meta.Delta
		if chunk == nil {
			chunk = u.Meta.Output
		}
		if chunk != nil && chunk.TerminalID != "" {
			if u.ToolCallID != "" && u.ToolCallID != chunk.TerminalID {
				c.mu.Unlock()
				return refusal(pa.Invalid, "tool_terminal_id")
			}
			u.ToolCallID = chunk.TerminalID
		}
		if u.ToolCallID == "" {
			u.ToolCallID = "event-" + e.ID
		}
		if c.traceTools == nil {
			c.traceTools = make(map[string]nativeToolTrace)
		}
		t := c.traceTools[u.ToolCallID]
		if c.agent == pa.Codex && category == "tool_call" {
			t.ApprovalCommand, t.ApprovalShortened = "", false
			var input struct {
				Command string `json:"command"`
			}
			if u.Kind == "execute" && json.Unmarshal(u.RawInput, &input) == nil && strings.TrimSpace(input.Command) != "" {
				review := pa.PermissionAction{Detail: input.Command}
				shorten(&review, capacity.MaximumBotPermissionActionBytes)
				t.ApprovalCommand, t.ApprovalShortened = review.Detail, review.Shortened
			}
		}
		if u.Title != "" {
			t.Title = u.Title
		}
		if u.Status != "" {
			t.Status = u.Status
		}
		var blocks []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Path    string `json:"path"`
			OldText string `json:"oldText"`
			NewText string `json:"newText"`
			Content struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if len(u.Content) > 0 && string(u.Content) != "null" && json.Unmarshal(u.Content, &blocks) != nil {
			c.mu.Unlock()
			return refusal(pa.Invalid, "tool_content")
		}
		var output []string
		var diffs []pa.PermissionDiff
		for _, b := range blocks {
			switch {
			case b.Type == "diff":
				diffs = append(diffs, pa.PermissionDiff{Path: b.Path, OldText: b.OldText, NewText: b.NewText})
			case b.Type == "text" && b.Text != "":
				output = append(output, b.Text)
			case b.Type == "content" && b.Content.Type == "text" && b.Content.Text != "":
				output = append(output, b.Content.Text)
			}
		}
		if len(output) > 0 {
			t.Output = strings.Join(output, "\n")
		}
		if len(diffs) > 0 {
			t.Diffs = diffs
		}
		if chunk != nil {
			t.Output += chunk.Data
		}
		c.traceTools[u.ToolCallID] = t
		parts := []string{t.Title}
		if t.Status != "" {
			parts = append(parts, t.Status)
		}
		if t.Output != "" {
			parts = append(parts, t.Output)
		}
		for _, diff := range t.Diffs {
			parts = append(parts, diff.Path+"\n---\n"+diff.OldText+"\n+++\n"+diff.NewText)
		}
		trace = pa.Trace{ID: "tool-" + u.ToolCallID, TurnID: e.TurnID, Category: "tool_call", Text: strings.TrimSpace(strings.Join(parts, "\n")), Complete: t.Status == "completed" || t.Status == "failed"}
	default:
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	e.Trace = &trace
	return c.sink(c.ctx, e)
}
