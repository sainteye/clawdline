package projectassistant

import (
	"time"

	"github.com/sainteye/clawdline/internal/productcopy"
)

// EngineLimit is the latest terminal quota or rate refusal for a Bot.
type EngineLimit struct {
	Code         ErrorCode  `json:"code"`
	Agent        Agent      `json:"agent"`
	LoginProfile *string    `json:"login_profile,omitempty"`
	ResetAt      *time.Time `json:"reset_at,omitempty"`
}

func EngineLimitProfile(profile string) *string {
	copy := profile
	return &copy
}

func IsEngineLimit(code ErrorCode) bool {
	return code == EngineQuotaExhausted || code == EngineRateLimited
}

func (l *EngineLimit) Active(now time.Time) bool {
	return l != nil && (l.ResetAt == nil || now.Before(*l.ResetAt))
}

// MatchesIdentity reports whether l belongs to the given (agent, profile)
// identity on a Bot whose primary settings are (botAgent, botProfile).
// Records saved before LoginProfile was stored (nil) fall back to botProfile
// when they match botAgent, and to the default profile ("") otherwise.
func (l *EngineLimit) MatchesIdentity(agent Agent, profile string, botAgent Agent, botProfile string) bool {
	if l == nil || l.Agent != agent {
		return false
	}
	if l.LoginProfile != nil {
		return *l.LoginProfile == profile
	}
	if l.Agent == botAgent {
		return botProfile == profile
	}
	return profile == ""
}

func sameRecordedProfile(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func EngineLimitEqual(a, b *EngineLimit) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Code != b.Code || a.Agent != b.Agent || !sameRecordedProfile(a.LoginProfile, b.LoginProfile) {
		return false
	}
	if a.ResetAt == nil || b.ResetAt == nil {
		return a.ResetAt == b.ResetAt
	}
	return a.ResetAt.Equal(*b.ResetAt)
}

func (l EngineLimit) NewPeriod(previous *EngineLimit, now time.Time) bool {
	if previous == nil || previous.Agent != l.Agent || previous.Code != l.Code || !sameRecordedProfile(previous.LoginProfile, l.LoginProfile) {
		return true
	}
	return previous.ResetAt != nil && !now.Before(*previous.ResetAt) && (l.ResetAt == nil || l.ResetAt.After(*previous.ResetAt))
}

func (l EngineLimit) AgentName() string {
	switch l.Agent {
	case ClaudeCode:
		return "Claude Code"
	case Codex:
		return "Codex"
	case Gemini:
		return "Antigravity"
	case Grok:
		return "Grok"
	default:
		return string(l.Agent)
	}
}

func (limit EngineLimit) Description(language string) string {
	key := "bot.limit.quota"
	if limit.Code == EngineRateLimited {
		key = "bot.limit.rate"
	}
	text := productcopy.Format(language, key, map[string]string{"engine": limit.AgentName()})
	if limit.ResetAt != nil {
		text += " " + productcopy.Format(language, "bot.limit.reset", map[string]string{"time": limit.ResetAt.Local().Format("2006-01-02 15:04 MST")})
	}
	return text
}

func (limit EngineLimit) RequestReply(language string, didNotRun bool) string {
	key := "bot.limit.partial"
	if didNotRun {
		key = "bot.limit.no_execution"
	}
	return limit.Description(language) + " " + productcopy.Format(language, key, nil)
}
