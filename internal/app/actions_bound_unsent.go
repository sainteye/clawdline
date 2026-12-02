package app

import "github.com/sainteye/clawdline/internal/adapters/terminal"

// beforeWriteUnsent marks a non-Refusal pre-write error as terminal.Unsent
// without discarding the native error's own methods (such as BusyBeforeWrite).
type beforeWriteUnsent struct{ err error }

func (e beforeWriteUnsent) Error() string { return e.err.Error() }

func (e beforeWriteUnsent) Unwrap() []error {
	return []error{e.err, terminal.Unsent{Why: e.err.Error()}}
}
