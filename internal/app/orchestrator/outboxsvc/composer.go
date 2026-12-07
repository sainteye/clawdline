package outboxsvc

import "context"

type ComposerState int

const (
	// ComposerNone is a screen with no composer on it at all — a dialog, a
	// session still starting. Whether anything may be typed there is
	// ComposerReady's and Choosing's question, not this one's.
	ComposerNone ComposerState = iota
	// ComposerEmpty is an input line with nothing in it, or with nothing but
	// the CLI's own hint about what could be typed.
	ComposerEmpty
	// ComposerQueued is an empty input line with messages behind it that the
	// session has not read yet.
	ComposerQueued
	// ComposerDraft is an input line with something in it that nobody has sent.
	ComposerDraft
)

type Prepare func(ctx context.Context, press func([]byte) error, look func() (string, bool)) error
