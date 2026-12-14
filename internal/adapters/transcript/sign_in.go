package transcript

import (
	"bytes"
	"strings"

	"github.com/sainteye/clawdline/internal/domain/session"
)

// The sign-in rules read only the assistant's own error records, never prose:
// a conversation about a 401, or a tool that printed one, is not a sign-in
// failure. Each sentence below is one the installed CLI carries (Claude Code
// 2.1.345, codex-cli 0.166.0 and Antigravity CLI 1.5.29 binaries, and Claude Code transcripts on a
// development machine). A Cloudflare 403 also says "Please run /login", but
// signing in does not fix it, so it is deliberately left out.

func claudeSignInText(text string) bool {
	t := strings.TrimSpace(text)
	login := strings.Contains(t, "/login")
	switch {
	case strings.HasPrefix(t, "Not logged in") && login,
		strings.HasPrefix(t, "Invalid API key") && login,
		strings.Contains(t, "Please run /login") && strings.Contains(t, "API Error: 401"):
		return true
	case strings.HasPrefix(t, "Failed to authenticate"):
		for _, s := range []string{"API Error: 401", "OAuth session expired", "OAuth token revoked", "cannot be renewed", "OAuth access token has expired"} {
			if strings.Contains(t, s) {
				return true
			}
		}
	}
	return false
}

func codexSignInText(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, "Your access token could not be refreshed") ||
		strings.Contains(t, "re-run `codex login`") ||
		strings.Contains(t, "has no refresh token; sign in again")
}

// antigravitySignInText is Antigravity CLI 1.5.29's (agy) own sign-in
// failures, read from a model step's error field.
func antigravitySignInText(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	for _, s := range []string{"authentication expired; please sign in again", "oauth session expired or revoked",
		"not signed in; run", "authentication required. please visit the url to log in"} {
		if strings.Contains(t, s) {
			return true
		}
	}
	return false
}

// claudeTurnStatus walks back from the end of the record to the newest main
// assistant record. A person's message sent after the failure does not clear
// it: Claude has not answered yet, and a second failure is the same one.
func claudeTurnStatus(data []byte) session.ProviderBlock {
	end := len(data)
	for end > 0 {
		start := bytes.LastIndexByte(data[:end], '\n') + 1
		line := data[start:end]
		end = start - 1
		if !bytes.Contains(line, []byte(`"assistant"`)) {
			continue
		}
		rec, ok := decodeObject(line)
		if !ok || rec.clean("type") != "assistant" {
			continue
		}
		if side, _ := rec.boolean("isSidechain"); side {
			continue
		}
		apiError, _ := rec.boolean("isApiErrorMessage")
		message, _ := rec.object("message")
		if !apiError && message.clean("model") != "<synthetic>" {
			return ""
		}
		parts, _ := message.objects("content")
		for _, part := range parts {
			if text, ok := part.str("text"); ok && claudeSignInText(text) {
				return session.ProviderBlockSignInRequired
			}
		}
		return ""
	}
	return ""
}
