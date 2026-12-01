package projectassistant

import "strings"

// ComputerEdit is the person's change to one Bot's computer control grant.
// A nil field leaves that setting as it is, so an older console or a Bot's own
// edit path never resets it. Only a verified person's edit carries one.
type ComputerEdit struct {
	Enabled     *bool     `json:"computer_enabled,omitempty"`
	AllowedApps *[]string `json:"computer_allowed_apps,omitempty"`
}

// Changes reports whether the edit names any computer setting.
func (e *ComputerEdit) Changes() bool {
	return e != nil && (e.Enabled != nil || e.AllowedApps != nil)
}

// NormalizeComputerApps trims each app identifier, drops empty ones and
// duplicates, and keeps the first occurrence's order. The caller enforces the
// bridge's allowlist bound on the result.
func NormalizeComputerApps(apps []string) []string {
	out := make([]string, 0, len(apps))
	seen := make(map[string]bool, len(apps))
	for _, a := range apps {
		a = strings.TrimSpace(a)
		if a == "" || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	return out
}

func applyComputerEdit(bot Bot, e *ComputerEdit) Bot {
	if e == nil {
		return bot
	}
	if e.Enabled != nil {
		bot.ComputerEnabled = *e.Enabled
	}
	if e.AllowedApps != nil {
		apps := NormalizeComputerApps(*e.AllowedApps)
		if len(apps) == 0 {
			apps = nil
		}
		bot.ComputerAllowedApps = apps
	}
	return bot
}
