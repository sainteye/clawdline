package projectassistantacp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"

	app "github.com/sainteye/clawdline/internal/app/projectassistant"
	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

var _ app.NativeContextReader = (*Client)(nil)

// NativeContext returns only this live native session's own readings. Reports
// received before session/new answers remain unqualified until its ID matches.
func (c *Client) NativeContext() app.NativeContextState {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := app.NativeContextState{Fence: c.fence, NativeSessionID: c.session.id}
	if c.session.id == "" || c.session.failure != nil || c.session.cancelled {
		return state
	}
	state.Model = c.session.observedModel
	if c.session.nativeContext.NativeSessionID != c.session.id {
		return state
	}
	state.CommandsKnown = c.session.nativeContext.CommandsKnown
	state.CompactAdvertised = c.session.nativeContext.CompactAdvertised
	state.UsageKnown = c.session.nativeContext.UsageKnown
	state.UsedTokens = c.session.nativeContext.UsedTokens
	state.WindowTokens = c.session.nativeContext.WindowTokens
	if c.session.observed.count > 0 {
		state.CompactedTurnID, state.Compactions = c.session.observed.turnID, c.session.observed.count
		state.CompactedBefore, state.CompactedAfter = c.session.observed.before, c.session.observed.after
	}
	// A completed compaction with no reading after it: the last reading is
	// the compaction call's own (Codex sends it first), not the context left.
	if c.session.observed.awaitUsage {
		state.UsageKnown, state.UsedTokens, state.WindowTokens = false, 0, 0
	}
	return state
}

func modelLabel(catalog pa.ConfigurationCatalog) string {
	if catalog.Model == "" {
		return ""
	}
	visible := func(label string) bool {
		return strings.TrimSpace(label) != "" && utf8.RuneCountInString(label) <= pa.MaxNameRunes &&
			!strings.ContainsFunc(label, unicode.IsControl)
	}
	for _, option := range catalog.Options {
		if option.Category != "model" {
			continue
		}
		for _, choice := range option.Choices {
			if choice.Value == catalog.Model && visible(choice.Name) {
				return strings.TrimSpace(choice.Name)
			}
		}
	}
	if visible(catalog.Model) {
		return strings.TrimSpace(catalog.Model)
	}
	return ""
}

func (c *Client) updateObservedModel(sessionID string, params json.RawMessage) error {
	var update struct {
		Configuration json.RawMessage `json:"update"`
	}
	var model string
	if json.Unmarshal(params, &update) == nil {
		if catalog, err := parseConfiguration(update.Configuration, c.agent); err == nil {
			model = modelLabel(catalog)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if sessionID == "" || (c.session.id != "" && sessionID != c.session.id) {
		return refusal(pa.StaleGeneration, "native_session")
	}
	if c.session.id == sessionID && c.session.failure == nil && !c.session.cancelled {
		c.session.observedModel = model
	}
	return nil
}

func (c *Client) updateNativeContext(sessionID, kind string, commands, used, size json.RawMessage) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sessionID == "" || (c.session.id != "" && c.session.id != sessionID) {
		return refusal(pa.StaleGeneration, "native_session")
	}
	// One Client opens one session. Before its reply, never combine metadata
	// from two identities or let optional reports establish the session ID.
	if c.session.id == "" && c.session.nativeContext.NativeSessionID != "" && c.session.nativeContext.NativeSessionID != sessionID {
		return refusal(pa.StaleGeneration, "native_session")
	}
	if c.session.failure != nil || c.session.cancelled {
		return nil
	}
	if c.session.nativeContext.NativeSessionID != sessionID {
		c.session.nativeContext = app.NativeContextState{NativeSessionID: sessionID}
	}
	switch kind {
	case "available_commands_update":
		var offered []struct {
			Name string `json:"name"`
		}
		known := len(commands) > 0 && !bytes.Equal(bytes.TrimSpace(commands), []byte("null")) && json.Unmarshal(commands, &offered) == nil
		compact := false
		for _, command := range offered {
			if command.Name == "" {
				known = false
			}
			compact = compact || command.Name == "compact"
		}
		c.session.nativeContext.CommandsKnown = known
		c.session.nativeContext.CompactAdvertised = known && compact
	case "usage_update":
		var usedTokens, windowTokens *int64
		known := json.Unmarshal(used, &usedTokens) == nil && json.Unmarshal(size, &windowTokens) == nil && usedTokens != nil && windowTokens != nil && *usedTokens >= 0 && *windowTokens > 0
		if known {
			c.observeUsageLocked(c.session.nativeContext.UsageKnown, c.session.nativeContext.UsedTokens, *usedTokens)
		}
		c.session.nativeContext.UsageKnown = known
		c.session.nativeContext.UsedTokens, c.session.nativeContext.WindowTokens = 0, 0
		if known {
			c.session.nativeContext.UsedTokens, c.session.nativeContext.WindowTokens = *usedTokens, *windowTokens
		}
	}
	return nil
}

// Grok's /context uses this read-only extension. Take a snapshot after model
// selection and another after the reply, since the window or occupancy can change.
func (c *Client) refreshGrokContext(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, c.l.WriteTimeout)
	defer cancel()
	sid := c.SessionID()
	pending, err := c.begin(ctx, "_x.ai/session/info", map[string]string{"sessionId": sid})
	if err != nil {
		return
	}
	var answer response
	select {
	case answer = <-pending.entry.Ch:
	case <-ctx.Done():
		// Missing optional metadata leaves the prompt and other RPCs alone.
		c.mu.Lock()
		c.removePending(pending.entry.ID)
		c.mu.Unlock()
	}
	var reply struct {
		Error  json.RawMessage `json:"error"`
		Result struct {
			SessionID string `json:"sessionId"`
			Context   struct {
				Used  *int64 `json:"used"`
				Total *int64 `json:"total"`
			} `json:"context"`
		} `json:"result"`
	}
	valid := answer.Err == nil && json.Unmarshal(answer.Value, &reply) == nil &&
		(len(reply.Error) == 0 || string(reply.Error) == "null") && reply.Result.SessionID == sid
	used, total := reply.Result.Context.Used, reply.Result.Context.Total
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session.id != sid || c.session.failure != nil || c.session.cancelled {
		return
	}
	if c.session.nativeContext.NativeSessionID != sid {
		c.session.nativeContext = app.NativeContextState{NativeSessionID: sid}
	}
	c.session.nativeContext.UsageKnown = valid && used != nil && total != nil && *used >= 0 && *total > 0
	c.session.nativeContext.UsedTokens, c.session.nativeContext.WindowTokens = 0, 0
	if c.session.nativeContext.UsageKnown {
		c.session.nativeContext.UsedTokens, c.session.nativeContext.WindowTokens = *used, *total
	}
}

// Grok's session/update reports the same occupancy as its session info, but
// omits the window size. Pair it with the window of this session's snapshot.
func (c *Client) applyGrokUsageLocked(sid string, meta json.RawMessage) {
	if c.session.nativeContext.NativeSessionID != sid || !c.session.nativeContext.UsageKnown || c.session.failure != nil || c.session.cancelled {
		return
	}
	var update struct {
		Used   *int64 `json:"totalTokens"`
		Replay bool   `json:"isReplay"`
	}
	if json.Unmarshal(meta, &update) == nil && update.Used != nil && *update.Used >= 0 && !update.Replay {
		c.session.nativeContext.UsedTokens = *update.Used
	}
}

// UnconfirmedProcesses names the Agent processes that keep this session's
// cleanup unconfirmed, for the log line of a release without confirmation.
func (c *Client) UnconfirmedProcesses() []int { return c.p.UnconfirmedProcesses() }

func (s *isolatedNativeSession) UnconfirmedProcesses() []int {
	return app.UnconfirmedProcessesOf(s.ProviderSession)
}
