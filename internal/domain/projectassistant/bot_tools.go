package projectassistant

import "slices"

// Bot tools are optional capabilities the person turns on for one Bot. A Bot
// offers none until the person enables one in its settings; turning a tool off
// hides its entry and its agent tools but keeps the tool's data.
const ToolDiscovery = "discovery"

// BotTools is every tool id a Bot may enable, in the order settings list them.
var BotTools = []string{ToolDiscovery}

// KnownBotTool reports whether id names a tool this daemon offers.
func KnownBotTool(id string) bool { return slices.Contains(BotTools, id) }

// ToolEnabled reports whether the person enabled the tool for this Bot.
func (b Bot) ToolEnabled(id string) bool { return slices.Contains(b.Tools, id) }

// NormalizeTools refuses an unknown id and returns the enabled ids once each,
// in registry order, so equal selections are stored identically.
func NormalizeTools(ids []string) ([]string, error) {
	for _, id := range ids {
		if !KnownBotTool(id) {
			return nil, fail(Invalid, "tools")
		}
	}
	out := []string{}
	for _, id := range BotTools {
		if slices.Contains(ids, id) {
			out = append(out, id)
		}
	}
	return out, nil
}
