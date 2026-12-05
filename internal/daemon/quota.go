package daemon

import (
	"context"

	"github.com/sainteye/clawdline/internal/adapters/claudeusage"
	"github.com/sainteye/clawdline/internal/adapters/limits"
	"github.com/sainteye/clawdline/internal/adapters/transcript"
)

// NewQuotaReader constructs the shared plan-window reader wired with Claude
// Code's direct account probe so internal/transport/http does not import
// internal/adapters/claudeusage.
func NewQuotaReader(home string) *limits.Reader {
	return limits.NewReader(home, nil).WithClaudeCode(
		func(ctx context.Context) ([]claudeusage.Window, claudeusage.Outcome) {
			return claudeusage.Ask(ctx, transcript.ClaudeExecutable(home))
		})
}
